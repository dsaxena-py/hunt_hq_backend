// Package ingest stores fetched jobs, merging duplicates, and runs fetches
// across all configured sources.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"github.com/dsaxena-py/hunt_hq_backend/internal/capexempt"
	"github.com/dsaxena-py/hunt_hq_backend/internal/ghost"
	"github.com/dsaxena-py/hunt_hq_backend/internal/companies"
	"github.com/dsaxena-py/hunt_hq_backend/internal/india"
	"github.com/dsaxena-py/hunt_hq_backend/internal/match"
	"log"
	"sync"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ats"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/jsearch"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/workday"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// ErrRunInProgress is returned when a fetch is already running.
var ErrRunInProgress = errors.New("a fetch is already running")

type Service struct {
	DB                *gorm.DB
	JSearch           *jsearch.Client
	Workday           *workday.Client
	WorkdayMaxAgeDays int
	// JobMaxAgeDays: see DeleteOld. 0 turns it off.
	JobMaxAgeDays int
	// AfterScheduledFetch runs after each user's scheduled run and after a
	// new search is matched (used to prepare applications for new jobs).
	AfterScheduledFetch func(ctx context.Context, userID uint)

	// Budget caps JSearch requests; Loc is the time zone days are counted
	// in, and RunsLeft how many scheduled runs remain today (to share the
	// day's budget). NextRun is when the next scheduled run starts.
	Budget   Budget
	Loc      *time.Location
	RunsLeft func(now time.Time) int
	NextRun  func() time.Time

	mu      sync.Mutex
	running map[uint]bool // users with a fetch in progress
	runLock sync.Mutex    // one scheduled run at a time
}

// Store saves jobs, merging any that match an existing job. It returns how
// many new jobs were created.
func (s *Service) Store(ctx context.Context, userID uint, jobs []sources.Job, searchQueryID *uint) (int, error) {
	created, err := s.store(ctx, userID, jobs, Origin{SearchQueryID: searchQueryID}, nil)
	return len(created), err
}

// Origin is where stored jobs were found.
type Origin struct {
	SearchQueryID *uint
	// WatchID is set for jobs from a watched company's own board: their
	// links are the employer's, so they can be auto-applied.
	WatchID *uint
}

// StoreFromWatch saves jobs found on a watched company's board and returns
// the ones that are new.
func (s *Service) StoreFromWatch(ctx context.Context, userID, watchID uint, jobs []sources.Job) ([]models.Job, error) {
	return s.store(ctx, userID, jobs, Origin{WatchID: &watchID}, nil)
}

// store saves the jobs that pass keep (all of them when keep is nil) and
// returns the new ones.
func (s *Service) store(ctx context.Context, userID uint, jobs []sources.Job, origin Origin, keep func(sources.Job, string) bool) ([]models.Job, error) {
	var created []models.Job
	var prof *match.Profile
	profLoaded := false
	profiles := match.NewProfiles(s.DB, userID)
	for _, sj := range jobs {
		if sj.Title == "" || sj.Company == "" {
			continue
		}
		site := WorkSite(sj)
		if keep != nil && !keep(sj, site) {
			continue
		}
		if !profLoaded {
			// The search's resume, to score new jobs against; loaded once per call.
			p, err := profiles.For(ctx, origin.SearchQueryID)
			if err != nil {
				return created, err
			}
			prof, profLoaded = p, true
		}
		j, err := s.storeOne(ctx, userID, sj, site, origin, prof)
		if err != nil {
			return created, err
		}
		if j != nil {
			created = append(created, *j)
		}
	}
	return created, nil
}

func (s *Service) storeOne(ctx context.Context, userID uint, sj sources.Job, site string, origin Origin, prof *match.Profile) (*models.Job, error) {
	key := DedupeKey(sj.Company, sj.Title, sj.Location)
	opts := toModelOptions(sj.ApplyOptions)
	route := func(company string, opts []models.ApplyOption) (string, string, string) {
		if origin.WatchID != nil && len(opts) > 0 && ats.CanAutoApply(opts[0].ATS) {
			return opts[0].Link, opts[0].ATS, models.ApplyRouteAuto
		}
		return Route(company, opts)
	}

	var existing models.Job
	err := s.DB.WithContext(ctx).Where("user_id = ? AND dedupe_key = ?", userID, key).First(&existing).Error
	switch {
	case err == nil:
		merged, changed := mergeOptions(existing.ApplyOptions, opts)
		if existing.Description == "" && sj.Description != "" {
			existing.Description = sj.Description
			existing.VisaPosting, existing.VisaQuote = visa.Scan(sj.Description)
			existing.NoticeDays = india.NoticeDays(sj.Description)
			capexempt.Set(&existing)
			ghost.Set(&existing)
			if prof != nil {
				match.Fill(&existing, prof)
			}
			changed = true
		}
		if existing.WorkSite == "" && site != "" {
			existing.WorkSite = site
			changed = true
		}
		if existing.SalaryMin == nil && sj.SalaryMin != nil {
			existing.SalaryMin, existing.SalaryMax, existing.SalaryPeriod = sj.SalaryMin, sj.SalaryMax, sj.SalaryPeriod
			changed = true
		}
		if existing.WatchID == nil && origin.WatchID != nil {
			existing.WatchID = origin.WatchID
			changed = true
		}
		if !changed {
			return nil, nil
		}
		existing.ApplyOptions = merged
		// Re-route only jobs the user hasn't acted on.
		if existing.Status == models.JobStatusNew {
			existing.ApplyLink, existing.ApplyATS, existing.ApplyRoute = route(existing.Company, merged)
		}
		return nil, s.DB.WithContext(ctx).Save(&existing).Error
	case errors.Is(err, gorm.ErrRecordNotFound):
	default:
		return nil, err
	}

	// Don't bring back what DeleteOld removed, or store jobs it would remove.
	if s.JobMaxAgeDays > 0 {
		if sj.PostedAt != nil && sj.PostedAt.Before(s.oldCutoff()) {
			return nil, nil
		}
		var expired int64
		if err := s.DB.WithContext(ctx).Model(&models.ExpiredJob{}).
			Where("user_id = ? AND dedupe_key = ?", userID, key).Count(&expired).Error; err != nil {
			return nil, err
		}
		if expired > 0 {
			return nil, nil
		}
	}

	link, atsName, rt := route(sj.Company, opts)
	visaSignal, visaQuote := visa.Scan(sj.Description)
	j := models.Job{
		UserID:         userID,
		DedupeKey:      key,
		Source:         sj.Source,
		ExternalID:     sj.ExternalID,
		Publisher:      sj.Publisher,
		Title:          sj.Title,
		Company:        sj.Company,
		CompanyWebsite: sj.CompanyWebsite,
		CompanyLogo:    sj.CompanyLogo,
		Description:    sj.Description,
		EmploymentType: sj.EmploymentType,
		Location:       sj.Location,
		City:           sj.City,
		State:          sj.State,
		Country:        sj.Country,
		IsRemote:       sj.IsRemote,
		WorkSite:       site,
		SalaryMin:      sj.SalaryMin,
		SalaryMax:      sj.SalaryMax,
		SalaryPeriod:   sj.SalaryPeriod,
		PostedAt:       sj.PostedAt,
		ApplyLink:      link,
		ApplyATS:       atsName,
		ApplyRoute:     rt,
		ApplyOptions:   opts,
		Highlights:     datatypes.JSONMap(sj.Highlights),
		Status:         models.JobStatusNew,
		SearchQueryID:  origin.SearchQueryID,
		WatchID:        origin.WatchID,
		CompanyKey:     visa.Key(sj.Company),
		VisaPosting:    visaSignal,
		VisaQuote:      visaQuote,
		Staffing:       companies.IsStaffing(sj.Company),
		NoticeDays:     india.NoticeDays(sj.Description),
	}
	capexempt.Set(&j)
	ghost.Set(&j)
	match.Fill(&j, prof)
	if err := s.DB.WithContext(ctx).Create(&j).Error; err != nil {
		return nil, err
	}
	return &j, nil
}

// BackfillVisa sets the company key and visa signal on jobs stored before
// they existed.
func BackfillVisa(ctx context.Context, db *gorm.DB) error {
	var jobs []models.Job
	return db.WithContext(ctx).Select("id", "company", "description").
		Where("company_key = ''").
		FindInBatches(&jobs, 200, func(tx *gorm.DB, _ int) error {
			for _, j := range jobs {
				sig, quote := visa.Scan(j.Description)
				err := tx.Model(&models.Job{}).Where("id = ?", j.ID).Updates(map[string]any{
					"company_key": visa.Key(j.Company), "visa_posting": sig, "visa_quote": quote,
				}).Error
				if err != nil {
					return err
				}
			}
			return nil
		}).Error
}

// RunScheduled is one scheduled run: it deletes old jobs and postings,
// refreshes the shared pool from JSearch within the budget, then fills each
// active user's board from the pool and their Workday companies. A run that
// starts while another is going is skipped.
func (s *Service) RunScheduled(ctx context.Context) {
	if !s.runLock.TryLock() {
		log.Printf("scheduled fetch: the previous run is still going; skipping this one")
		return
	}
	defer s.runLock.Unlock()
	if n, err := s.DeleteOld(ctx); err != nil {
		log.Printf("scheduled fetch: delete old jobs: %v", err)
	} else if n > 0 {
		log.Printf("scheduled fetch: deleted %d jobs posted over %d days ago", n, s.JobMaxAgeDays)
	}
	if n, err := s.DeleteOldPostings(ctx); err != nil {
		log.Printf("scheduled fetch: delete old postings: %v", err)
	} else if n > 0 {
		log.Printf("scheduled fetch: deleted %d pool postings posted over %d days ago", n, s.JobMaxAgeDays)
	}
	userIDs, err := s.activeUsers(ctx)
	if err != nil {
		log.Printf("scheduled fetch: list users: %v", err)
		return
	}
	s.refreshPool(ctx, userIDs)
	for _, id := range userIDs {
		run, err := s.begin(id, "schedule")
		if err != nil {
			log.Printf("scheduled fetch for user %d: %v", id, err)
			continue
		}
		s.execute(ctx, run)
		if s.AfterScheduledFetch != nil {
			s.AfterScheduledFetch(ctx, id)
		}
	}
}

func (s *Service) begin(userID uint, trigger string) (*models.FetchRun, error) {
	s.mu.Lock()
	if s.running == nil {
		s.running = map[uint]bool{}
	}
	if s.running[userID] {
		s.mu.Unlock()
		return nil, ErrRunInProgress
	}
	s.running[userID] = true
	s.mu.Unlock()

	run := &models.FetchRun{UserID: userID, StartedAt: time.Now(), Trigger: trigger}
	if err := s.DB.Create(run).Error; err != nil {
		s.done(userID)
		return nil, err
	}
	return run, nil
}

func (s *Service) done(userID uint) {
	s.mu.Lock()
	delete(s.running, userID)
	s.mu.Unlock()
}

// execute fills one user's board: pool postings that changed since their
// last finished run and match their searches, then their Workday companies.
func (s *Service) execute(ctx context.Context, run *models.FetchRun) {
	defer s.done(run.UserID)
	var errs []string
	fail := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		log.Printf("fetch run %d (user %d): %s", run.ID, run.UserID, msg)
		errs = append(errs, msg)
	}

	var since time.Time
	var last models.FetchRun
	if err := s.DB.WithContext(ctx).Where("user_id = ? AND id <> ? AND finished_at IS NOT NULL AND errors = ''", run.UserID, run.ID).
		Order("started_at DESC").Limit(1).Find(&last).Error; err != nil {
		fail("load last run: %v", err)
	} else if last.ID != 0 {
		since = last.StartedAt.Add(-5 * time.Minute)
	}
	queries, _, err := s.userSearches(ctx, run.UserID)
	if err != nil {
		fail("load search queries: %v", err)
	}
	for _, q := range queries {
		found, created, filtered, err := s.matchSearch(ctx, run.UserID, q, since)
		run.Found += found
		run.Created += created
		run.Filtered += filtered
		if err != nil {
			fail("match %q: %v", q.Role, err)
		}
	}

	var companies []models.WorkdayCompany
	if err := s.DB.WithContext(ctx).Where("user_id = ? AND enabled = ?", run.UserID, true).Find(&companies).Error; err != nil {
		fail("load workday companies: %v", err)
	}
	for _, c := range companies {
		jobs, err := s.Workday.Fetch(ctx, workday.FetchParams{
			Company:    c.Name,
			CareersURL: c.CareersURL,
			SearchText: c.SearchText,
			MaxAgeDays: s.WorkdayMaxAgeDays,
		})
		if err != nil {
			fail("workday %s: %v", c.Name, err)
		}
		run.Found += len(jobs)
		n, err := s.Store(ctx, run.UserID, jobs, nil)
		run.Created += n
		if err != nil {
			fail("store workday %s: %v", c.Name, err)
		}
	}
	s.finish(run, errs)
}

func countValid(jobs []sources.Job) int {
	n := 0
	for _, j := range jobs {
		if j.Title != "" && j.Company != "" {
			n++
		}
	}
	return n
}
