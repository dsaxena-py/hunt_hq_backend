package ingest

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/jsearch"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Budget caps JSearch requests. Scheduled runs share Daily minus Reserve
// across the day's remaining runs; Reserve is kept for brand-new searches,
// which get one request straight away. Monthly stops everything.
type Budget struct {
	Daily   int `json:"daily"`
	Monthly int `json:"monthly"`
	Reserve int `json:"reserve"`
	// MaxPages is the most pages one search fetches in a run.
	MaxPages int `json:"max_pages"`
}

const (
	pageSize = 10 // jobs per JSearch page
	// A search fetches its next page only when at least this share of a
	// full page was new.
	morePagesShare = 0.6
	baseInterval   = 4 * time.Hour
	maxInterval    = 24 * time.Hour
)

// ErrBudget is returned when the JSearch budget is used up.
var ErrBudget = errors.New("JSearch request budget used up")

func (s *Service) loc() *time.Location {
	if s.Loc != nil {
		return s.Loc
	}
	return time.UTC
}

// usage returns requests spent today, of which reserve, and this month.
func (s *Service) usage(ctx context.Context) (today, reserve, month int, err error) {
	now := time.Now().In(s.loc())
	var u models.JSearchUsage
	if err = s.DB.WithContext(ctx).Where("day = ?", now.Format("2006-01-02")).Limit(1).Find(&u).Error; err != nil {
		return
	}
	err = s.DB.WithContext(ctx).Model(&models.JSearchUsage{}).Where("day LIKE ?", now.Format("2006-01")+"-%").
		Select("COALESCE(SUM(requests), 0)").Scan(&month).Error
	return u.Requests, u.Reserve, month, err
}

// spend records one JSearch request.
func (s *Service) spend(ctx context.Context, fromReserve bool) error {
	r := 0
	if fromReserve {
		r = 1
	}
	return s.DB.WithContext(context.WithoutCancel(ctx)).Exec(`
		INSERT INTO jsearch_usages (day, requests, reserve, updated_at) VALUES (?, 1, ?, now())
		ON CONFLICT (day) DO UPDATE SET requests = jsearch_usages.requests + 1,
			reserve = jsearch_usages.reserve + EXCLUDED.reserve, updated_at = now()`,
		time.Now().In(s.loc()).Format("2006-01-02"), r).Error
}

// runBudget is how many requests this scheduled run may spend.
func (s *Service) runBudget(ctx context.Context) (int, error) {
	today, reserve, month, err := s.usage(ctx)
	if err != nil {
		return 0, err
	}
	runs := 1
	if s.RunsLeft != nil {
		runs = max(1, s.RunsLeft(time.Now()))
	}
	// The reserve is set aside (or what it already spent, if more).
	left := s.Budget.Daily - max(s.Budget.Reserve, reserve) - (today - reserve)
	n := left / runs
	if left > 0 && n == 0 {
		n = 1
	}
	if s.Budget.Monthly > 0 {
		n = min(n, s.Budget.Monthly-month)
	}
	return max(0, n), nil
}

// queryFor finds or creates the pool query for a saved search.
func (s *Service) queryFor(ctx context.Context, k PoolKey) (*models.PoolQuery, error) {
	pq := models.PoolQuery{Key: k.String(), Role: k.Role, Country: k.Country, Place: k.Place, PlaceLabel: k.PlaceLabel,
		Remote: k.Remote, Requirements: k.Requirements}
	err := s.DB.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoNothing: true}).Create(&pq).Error
	if err != nil {
		return nil, err
	}
	if err := s.DB.WithContext(ctx).Where("key = ?", pq.Key).First(&pq).Error; err != nil {
		return nil, err
	}
	return &pq, nil
}

// due reports whether a pool query should run now. Searches that keep
// finding nothing run less often: every 4, 8, 16 then 24 hours.
func due(q models.PoolQuery, now time.Time) bool {
	if q.LastRunAt == nil {
		return true
	}
	every := baseInterval << min(q.EmptyRuns, 3)
	if every > maxInterval {
		every = maxInterval
	}
	return now.Sub(*q.LastRunAt) >= every-30*time.Minute
}

// fetchQuery runs one pool query, page by page while pages are mostly new
// and the budget lasts. It returns requests spent and new postings.
func (s *Service) fetchQuery(ctx context.Context, q *models.PoolQuery, budget int, fromReserve bool) (spent, created int, err error) {
	if s.JSearch == nil || s.JSearch.APIKey == "" {
		return 0, 0, jsearch.ErrNoAPIKey
	}
	// Ask only for what's new since the last run, with some overlap.
	datePosted := "today"
	switch {
	case q.LastRunAt == nil:
		datePosted = "week"
	case time.Since(*q.LastRunAt) > 20*time.Hour:
		datePosted = "3days"
	}
	maxPages := max(1, s.Budget.MaxPages)
	cursor := ""
	for page := 1; page <= maxPages && spent < budget; page++ {
		res, ferr := s.JSearch.Search(ctx, jsearch.SearchParams{
			Query:   PoolKey{Role: q.Role, PlaceLabel: q.PlaceLabel, Remote: q.Remote}.Text(),
			Country: q.Country, DatePosted: datePosted, RemoteOnly: q.Remote, NumPages: 1, Cursor: cursor,
			JobRequirements: q.Requirements,
		})
		if serr := s.spend(ctx, fromReserve); serr != nil {
			log.Printf("pool: record JSearch request: %v", serr)
		}
		spent++
		if ferr != nil {
			err = ferr
			break
		}
		n, serr := s.storePostings(ctx, q.ID, res.Jobs)
		created += n
		if serr != nil {
			err = serr
			break
		}
		if res.NextCursor == "" || len(res.Jobs) < pageSize || float64(n) < morePagesShare*pageSize {
			break
		}
		cursor = res.NextCursor
	}
	now := time.Now()
	upd := map[string]any{"last_run_at": now, "last_new": created, "requests": gorm.Expr("requests + ?", spent), "last_error": ""}
	if created == 0 {
		upd["empty_runs"] = gorm.Expr("empty_runs + 1")
	} else {
		upd["empty_runs"] = 0
	}
	if err != nil {
		upd["last_error"] = truncate(err.Error(), 500)
	}
	if uerr := s.DB.WithContext(context.WithoutCancel(ctx)).Model(&models.PoolQuery{}).Where("id = ?", q.ID).Updates(upd).Error; uerr != nil {
		log.Printf("pool: update query %d: %v", q.ID, uerr)
	}
	q.LastRunAt = &now
	return spent, created, err
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// storePostings adds jobs to the pool (merging duplicates), records that the
// query found them, and returns how many were new.
func (s *Service) storePostings(ctx context.Context, queryID uint, jobs []sources.Job) (int, error) {
	created := 0
	cutoff := s.oldCutoff()
	for _, sj := range jobs {
		if sj.Title == "" || sj.Company == "" {
			continue
		}
		if s.JobMaxAgeDays > 0 && sj.PostedAt != nil && sj.PostedAt.Before(cutoff) {
			continue
		}
		p, isNew, err := s.upsertPosting(ctx, sj)
		if err != nil {
			return created, err
		}
		if isNew {
			created++
		}
		if queryID != 0 {
			err := s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).
				Create(&models.PostingHit{PostingID: p.ID, QueryID: queryID}).Error
			if err != nil {
				return created, err
			}
		}
	}
	return created, nil
}

func (s *Service) upsertPosting(ctx context.Context, sj sources.Job) (*models.Posting, bool, error) {
	key := DedupeKey(sj.Company, sj.Title, sj.Location)
	opts := toModelOptions(sj.ApplyOptions)
	db := s.DB.WithContext(ctx)
	var p models.Posting
	err := db.Where("dedupe_key = ?", key).Limit(1).Find(&p).Error
	if err != nil {
		return nil, false, err
	}
	now := time.Now()
	if p.ID != 0 {
		merged, changed := mergeOptions(p.ApplyOptions, opts)
		upd := map[string]any{}
		if changed {
			upd["apply_options"] = datatypes.JSONSlice[models.ApplyOption](merged)
		}
		if p.Description == "" && sj.Description != "" {
			upd["description"] = sj.Description
		}
		if p.SalaryMin == nil && p.SalaryMax == nil && (sj.SalaryMin != nil || sj.SalaryMax != nil) {
			upd["salary_min"], upd["salary_max"], upd["salary_period"] = sj.SalaryMin, sj.SalaryMax, sj.SalaryPeriod
		}
		if len(upd) > 0 {
			upd["changed_at"] = now
			if err := db.Model(&p).Updates(upd).Error; err != nil {
				return nil, false, err
			}
		}
		return &p, false, nil
	}
	p = models.Posting{
		ChangedAt: now, DedupeKey: key, TitleNorm: NormalizeRole(sj.Title),
		Source: sj.Source, ExternalID: sj.ExternalID, Publisher: sj.Publisher,
		Title: sj.Title, Company: sj.Company, CompanyWebsite: sj.CompanyWebsite, CompanyLogo: sj.CompanyLogo,
		Description: sj.Description, EmploymentType: sj.EmploymentType,
		Location: sj.Location, City: sj.City, State: sj.State, Country: strings.ToUpper(sj.Country),
		IsRemote: sj.IsRemote, WorkSite: WorkSite(sj),
		SalaryMin: sj.SalaryMin, SalaryMax: sj.SalaryMax, SalaryPeriod: sj.SalaryPeriod,
		PostedAt: sj.PostedAt, ApplyOptions: opts, Highlights: datatypes.JSONMap(sj.Highlights),
	}
	res := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "dedupe_key"}}, DoNothing: true}).Create(&p)
	if res.Error != nil {
		return nil, false, res.Error
	}
	if res.RowsAffected == 0 { // stored meanwhile by a concurrent fetch
		if err := db.Where("dedupe_key = ?", key).First(&p).Error; err != nil {
			return nil, false, err
		}
		return &p, false, nil
	}
	return &p, true, nil
}

// toSourceJob turns a posting back into a fetched job for a user's board.
func toSourceJob(p models.Posting) sources.Job {
	j := sources.Job{
		Source: p.Source, ExternalID: p.ExternalID, Publisher: p.Publisher, Title: p.Title, Company: p.Company,
		CompanyWebsite: p.CompanyWebsite, CompanyLogo: p.CompanyLogo, Description: p.Description,
		EmploymentType: p.EmploymentType, Location: p.Location, City: p.City, State: p.State, Country: p.Country,
		IsRemote: p.IsRemote, SalaryMin: p.SalaryMin, SalaryMax: p.SalaryMax, SalaryPeriod: p.SalaryPeriod,
		PostedAt: p.PostedAt, Highlights: p.Highlights,
	}
	for _, o := range p.ApplyOptions {
		j.ApplyOptions = append(j.ApplyOptions, sources.ApplyOption{Publisher: o.Publisher, Link: o.Link, IsDirect: o.IsDirect})
	}
	return j
}

// postedWithin is how far back a search's date_posted setting looks.
func postedWithin(datePosted string) time.Duration {
	switch datePosted {
	case "today":
		return 24 * time.Hour
	case "3days":
		return 3 * 24 * time.Hour
	case "week":
		return 7 * 24 * time.Hour
	}
	return 0 // month, all: as old as the pool keeps
}

// typeMatches checks a posting's employment type against a search's list
// (e.g. FULLTIME,INTERN). Postings that don't say are kept.
func typeMatches(list, employmentType string) bool {
	if list == "" || employmentType == "" {
		return true
	}
	t := strings.ToUpper(strings.NewReplacer("-", "", " ", "", "_", "").Replace(employmentType))
	for _, w := range strings.Split(list, ",") {
		if w != "" && strings.Contains(t, w) {
			return true
		}
	}
	return false
}

// matchSearch copies pool postings that match a saved search, changed since
// the given time, onto the user's board. It returns postings considered,
// jobs created and how many the filters dropped.
func (s *Service) matchSearch(ctx context.Context, userID uint, q models.SearchQuery, since time.Time) (found, created, filtered int, err error) {
	k := KeyFor(q)
	var pq models.PoolQuery
	if err := s.DB.WithContext(ctx).Where("key = ?", k.String()).Limit(1).Find(&pq).Error; err != nil {
		return 0, 0, 0, err
	}
	words := strings.Fields(NormalizeRole(q.Role))
	db := s.DB.WithContext(ctx).Model(&models.Posting{}).Where("changed_at >= ?", since)
	if s.JobMaxAgeDays > 0 {
		db = db.Where("COALESCE(posted_at, created_at) >= ?", s.oldCutoff())
	}
	if d := postedWithin(q.DatePosted); d > 0 {
		db = db.Where("COALESCE(posted_at, created_at) >= ?", time.Now().Add(-d))
	}
	// Found by this search, or a title with every word of the role in the
	// same country.
	titleCond := s.DB.Where("upper(country) = ?", strings.ToUpper(k.Country))
	for _, w := range words {
		titleCond = titleCond.Where("(' ' || title_norm || ' ') LIKE ?", "% "+w+" %")
	}
	if pq.ID != 0 {
		db = db.Where(s.DB.Where("EXISTS (SELECT 1 FROM posting_hits h WHERE h.posting_id = postings.id AND h.query_id = ?)", pq.ID).Or(titleCond))
	} else {
		db = db.Where(titleCond)
	}
	var postings []models.Posting
	if err := db.Order("id").Limit(2000).Find(&postings).Error; err != nil {
		return 0, 0, 0, err
	}
	hits := map[uint]bool{}
	if pq.ID != 0 && len(postings) > 0 {
		ids := make([]uint, len(postings))
		for i, p := range postings {
			ids[i] = p.ID
		}
		var hitIDs []uint
		if err := s.DB.WithContext(ctx).Model(&models.PostingHit{}).Where("query_id = ? AND posting_id IN ?", pq.ID, ids).
			Pluck("posting_id", &hitIDs).Error; err != nil {
			return 0, 0, 0, err
		}
		for _, id := range hitIDs {
			hits[id] = true
		}
	}
	var jobs []sources.Job
	for _, p := range postings {
		if !hits[p.ID] {
			// Found by another search: check the place too.
			if k.Remote && p.WorkSite != models.WorkSiteRemote {
				continue
			}
			if !k.Remote && !InPlace(k.Country, k.Place, p) {
				continue
			}
		}
		jobs = append(jobs, toSourceJob(p))
	}
	id := q.ID
	kept := 0
	newJobs, err := s.store(ctx, userID, jobs, Origin{SearchQueryID: &id}, func(j sources.Job, site string) bool {
		ok := Matches(q, j, site) && typeMatches(q.EmploymentTypes, j.EmploymentType)
		if ok {
			kept++
		}
		return ok
	})
	return len(jobs), len(newJobs), len(jobs) - kept, err
}

// activeUsers are users with an enabled search or Workday company. Every
// plan, Free included, gets its searches matched from the pool.
func (s *Service) activeUsers(ctx context.Context) ([]uint, error) {
	var ids []uint
	err := s.DB.WithContext(ctx).Raw(`
		SELECT u.id FROM users u
		WHERE u.id IN (
			SELECT user_id FROM search_queries WHERE enabled
			UNION
			SELECT user_id FROM workday_companies WHERE enabled)
		ORDER BY u.id`).Scan(&ids).Error
	return ids, err
}

// withinPlan keeps each user's first enabled searches, as many as their plan
// allows; the rest wait (for example after moving to a smaller plan).
func withinPlan(searches []models.SearchQuery, ps map[uint]plans.Plan) []models.SearchQuery {
	sort.SliceStable(searches, func(i, j int) bool {
		if searches[i].UserID != searches[j].UserID {
			return searches[i].UserID < searches[j].UserID
		}
		return searches[i].ID < searches[j].ID
	})
	kept := searches[:0:0]
	n := map[uint]int{}
	for _, q := range searches {
		p, ok := ps[q.UserID]
		if !ok || n[q.UserID] >= p.Limits.Searches {
			continue
		}
		n[q.UserID]++
		kept = append(kept, q)
	}
	return kept
}

// userSearches are the user's enabled searches that their plan covers.
func (s *Service) userSearches(ctx context.Context, userID uint) ([]models.SearchQuery, plans.Plan, error) {
	var qs []models.SearchQuery
	if err := s.DB.WithContext(ctx).Where("user_id = ? AND enabled", userID).Order("id").Find(&qs).Error; err != nil {
		return nil, plans.Plan{}, err
	}
	ps, err := plans.ForUsers(ctx, s.DB, []uint{userID})
	if err != nil {
		return nil, plans.Plan{}, err
	}
	return withinPlan(qs, ps), ps[userID], nil
}

// refreshPool works out the distinct searches of active users, then fetches
// the due ones, most-shared first, within this run's budget.
func (s *Service) refreshPool(ctx context.Context, users []uint) {
	var searches []models.SearchQuery
	var ps map[uint]plans.Plan
	if len(users) > 0 {
		if err := s.DB.WithContext(ctx).Where("enabled AND user_id IN ?", users).Find(&searches).Error; err != nil {
			log.Printf("pool: load searches: %v", err)
			return
		}
		var err error
		if ps, err = plans.ForUsers(ctx, s.DB, users); err != nil {
			log.Printf("pool: load plans: %v", err)
			return
		}
		searches = withinPlan(searches, ps)
	}
	counts := map[string]map[uint]bool{}
	keys := map[string]PoolKey{}
	// Searches someone on a paid plan or the trial has go first.
	priority := map[string]bool{}
	for _, q := range searches {
		k := KeyFor(q)
		if k.Role == "" {
			continue
		}
		if counts[k.String()] == nil {
			counts[k.String()] = map[uint]bool{}
		}
		counts[k.String()][q.UserID] = true
		keys[k.String()] = k
		if ps[q.UserID].Tier != plans.Free {
			priority[k.String()] = true
		}
	}
	db := s.DB.WithContext(ctx)
	if err := db.Model(&models.PoolQuery{}).Where("users <> 0").Update("users", 0).Error; err != nil {
		log.Printf("pool: reset counts: %v", err)
	}
	var queries []models.PoolQuery
	for key, k := range keys {
		pq, err := s.queryFor(ctx, k)
		if err != nil {
			log.Printf("pool: query %q: %v", key, err)
			continue
		}
		pq.Users = len(counts[key])
		if err := db.Model(pq).Update("users", pq.Users).Error; err != nil {
			log.Printf("pool: query %q: %v", key, err)
		}
		queries = append(queries, *pq)
	}
	// Forget searches nobody has had for a month.
	db.Where("users = 0 AND updated_at < ?", time.Now().AddDate(0, -1, 0)).Delete(&models.PoolQuery{})

	now := time.Now()
	sort.Slice(queries, func(i, j int) bool {
		a, b := queries[i], queries[j]
		if priority[a.Key] != priority[b.Key] {
			return priority[a.Key]
		}
		if (a.LastRunAt == nil) != (b.LastRunAt == nil) {
			return a.LastRunAt == nil
		}
		if a.Users != b.Users {
			return a.Users > b.Users
		}
		return a.LastNew > b.LastNew
	})
	budget, err := s.runBudget(ctx)
	if err != nil {
		log.Printf("pool: budget: %v", err)
		return
	}
	ran, spentAll, createdAll, skipped := 0, 0, 0, 0
	for i := range queries {
		q := &queries[i]
		if !due(*q, now) {
			continue
		}
		if spentAll >= budget {
			skipped++
			continue
		}
		spent, created, err := s.fetchQuery(ctx, q, budget-spentAll, false)
		spentAll += spent
		createdAll += created
		ran++
		if err != nil {
			log.Printf("pool: %q: %v", q.Key, err)
			if errors.Is(err, jsearch.ErrNoAPIKey) {
				break
			}
		}
	}
	log.Printf("pool: %d searches (%d due ran, %d waiting for budget), %d JSearch requests of %d, %d new postings",
		len(queries), ran, skipped, spentAll, budget, createdAll)
}

// DeleteOldPostings deletes pool postings older than JobMaxAgeDays.
func (s *Service) DeleteOldPostings(ctx context.Context) (int64, error) {
	if s.JobMaxAgeDays <= 0 {
		return 0, nil
	}
	res := s.DB.WithContext(ctx).Where("COALESCE(posted_at, created_at) < ?", s.oldCutoff()).Delete(&models.Posting{})
	return res.RowsAffected, res.Error
}

// MatchNow fills a user's board from the pool for one saved search, right
// after it's saved. A search nobody has run before gets one JSearch request
// from the daily reserve first, if any is left: up to newSearchPages
// pages, so a new board starts with more than one page of jobs.
func (s *Service) MatchNow(userID, searchID uint) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var q models.SearchQuery
	if err := s.DB.WithContext(ctx).Where("user_id = ? AND enabled", userID).First(&q, searchID).Error; err != nil {
		return
	}
	qs, plan, err := s.userSearches(ctx, userID)
	if err != nil || !slices.ContainsFunc(qs, func(x models.SearchQuery) bool { return x.ID == q.ID }) {
		return // beyond what the plan covers
	}
	run, err := s.begin(userID, "search")
	if err != nil {
		return // a run is going; it will cover this search
	}
	defer s.done(userID)
	var errs []string
	if pq, err := s.queryFor(ctx, KeyFor(q)); err != nil {
		errs = append(errs, err.Error())
	} else if left := s.reserveLeft(ctx); pq.LastRunAt == nil && plan.Tier != plans.Free && left > 0 {
		if _, _, err := s.fetchQuery(ctx, pq, min(left, newSearchPages), true); err != nil {
			errs = append(errs, fmt.Sprintf("jsearch %q: %v", pq.Key, err))
		}
	}
	found, created, filtered, err := s.matchSearch(ctx, userID, q, time.Time{})
	if err != nil {
		errs = append(errs, err.Error())
	}
	run.Found, run.Created, run.Filtered = found, created, filtered
	s.finish(run, errs)
	if created > 0 && s.AfterScheduledFetch != nil {
		s.AfterScheduledFetch(ctx, userID)
	}
}

// newSearchPages is the most JSearch pages a brand-new search gets from the
// reserve when it is saved.
const newSearchPages = 3

// reserveLeft is how many reserve requests can still be spent today.
func (s *Service) reserveLeft(ctx context.Context) int {
	today, reserve, month, err := s.usage(ctx)
	if err != nil {
		return 0
	}
	left := min(s.Budget.Reserve-reserve, s.Budget.Daily-today)
	if s.Budget.Monthly > 0 {
		left = min(left, s.Budget.Monthly-month)
	}
	return max(left, 0)
}

func (s *Service) finish(run *models.FetchRun, errs []string) {
	now := time.Now()
	run.FinishedAt = &now
	run.Errors = strings.Join(errs, "\n")
	if err := s.DB.Save(run).Error; err != nil {
		log.Printf("fetch run %d: save result: %v", run.ID, err)
	}
	log.Printf("fetch run %d (user %d, %s) finished: %d found, %d new, %d errors",
		run.ID, run.UserID, run.Trigger, run.Found, run.Created, len(errs))
}

// CloseStaleRuns marks runs left unfinished by a restart as failed.
func CloseStaleRuns(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).Model(&models.FetchRun{}).Where("finished_at IS NULL").
		Updates(map[string]any{"finished_at": time.Now(), "errors": "stopped by a server restart; the next run picks up"}).Error
}
