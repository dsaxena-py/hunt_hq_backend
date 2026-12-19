// Package ghost judges whether a job is still a real, open opening: whether
// the company's own board still lists it, how old it is, whether it was
// re-posted, whether the posting says it's for future openings, and how
// often the employer answers. It also forecasts how long the opening is
// likely to stay up, from the openings we saw close on public boards.
// Nothing here calls Claude.
package ghost

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ats"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Fetcher reads a whole public board (boards.Client).
type Fetcher interface {
	Fetch(ctx context.Context, atsName, slug, company string) ([]sources.Job, error)
}

// How long a board check is trusted, and how long to wait after a failed one.
const (
	checkFresh = 6 * time.Hour
	checkRetry = time.Hour
	// listedFresh: a posting seen this recently counts as still listed.
	listedFresh = 3 * 24 * time.Hour
	// Forecasts need this many closed openings on the board, or on all boards.
	minCompanyClosed = 5
	minAllClosed     = 20
	// keepClosed is how long closed openings are kept for forecasts.
	keepClosed = 365 * 24 * time.Hour
)

type Service struct {
	DB     *gorm.DB
	Boards Fetcher
	Now    func() time.Time

	mu       sync.Mutex
	checking map[string]bool
	all      *models.Forecast // cached median over every board
	allAt    time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Ref is the board posting a job's apply link points to. Only links whose
// board belongs to the employer count (auto apply routing checks that), so
// a missing posting really means the employer took it down.
func Ref(j models.Job) (atsName, slug, id string, ok bool) {
	if j.ApplyRoute != models.ApplyRouteAuto && !ats.CanAutoApply(j.Source) {
		return "", "", "", false
	}
	atsName = ats.Detect(j.ApplyLink)
	if !ats.CanAutoApply(atsName) {
		return "", "", "", false
	}
	slug, id = ats.BoardSlug(j.ApplyLink), ats.PostingID(j.ApplyLink)
	return atsName, slug, id, slug != "" && id != ""
}

// Record saves what a full read of a board found: postings seen now are
// open, open ones that are gone have closed. A failed or empty read changes
// no posting (an empty answer is too often a glitch to close everything).
func (s *Service) Record(ctx context.Context, atsName, slug string, jobs []sources.Job, fetchErr error) error {
	db := s.DB.WithContext(ctx)
	// Postgres keeps microseconds: compare with the stored value.
	now := s.now().UTC().Truncate(time.Microsecond)
	ok := fetchErr == nil && len(jobs) > 0
	if ok {
		rows := make([]models.BoardOpening, 0, len(jobs))
		seen := map[string]bool{}
		for _, j := range jobs {
			id := strings.ToLower(strings.TrimSpace(j.ExternalID))
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			rows = append(rows, models.BoardOpening{
				ATS: atsName, Slug: slug, ExternalID: id, Title: truncate(j.Title, 300),
				PostedAt: j.PostedAt, FirstSeen: now, LastSeen: now,
			})
		}
		err := db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "ats"}, {Name: "slug"}, {Name: "external_id"}},
			DoUpdates: clause.Set{
				{Column: clause.Column{Name: "last_seen"}, Value: now},
				{Column: clause.Column{Name: "title"}, Value: gorm.Expr("EXCLUDED.title")},
				{Column: clause.Column{Name: "closed_at"}, Value: nil},
				{Column: clause.Column{Name: "posted_at"}, Value: gorm.Expr("COALESCE(board_openings.posted_at, EXCLUDED.posted_at)")},
			},
		}).CreateInBatches(rows, 500).Error
		if err != nil {
			return err
		}
		if err := db.Model(&models.BoardOpening{}).
			Where("ats = ? AND slug = ? AND closed_at IS NULL AND last_seen < ?", atsName, slug, now).
			Update("closed_at", now).Error; err != nil {
			return err
		}
	}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "ats"}, {Name: "slug"}},
		DoUpdates: clause.AssignmentColumns([]string{"checked_at", "ok"}),
	}).Create(&models.BoardCheck{ATS: atsName, Slug: slug, CheckedAt: now, OK: ok}).Error
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func (s *Service) claim(k string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checking == nil {
		s.checking = map[string]bool{}
	}
	if s.checking[k] {
		return false
	}
	s.checking[k] = true
	return true
}

func (s *Service) release(k string) {
	s.mu.Lock()
	delete(s.checking, k)
	s.mu.Unlock()
}

// Refresh reads the job's board again when our last read is old, so the
// job page can say whether it's still listed. Boards are public; nothing
// about the user is sent.
func (s *Service) Refresh(ctx context.Context, j models.Job) error {
	atsName, slug, _, ok := Ref(j)
	if !ok || s.Boards == nil {
		return nil
	}
	var chk models.BoardCheck
	err := s.DB.WithContext(ctx).Where("ats = ? AND slug = ?", atsName, slug).Take(&chk).Error
	switch {
	case err == nil:
		wait := checkFresh
		if !chk.OK {
			wait = checkRetry
		}
		if s.now().Sub(chk.CheckedAt) < wait {
			return nil
		}
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return err
	}
	k := atsName + "/" + slug
	if !s.claim(k) {
		return nil
	}
	defer s.release(k)
	fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	jobs, ferr := s.Boards.Fetch(fctx, atsName, slug, j.Company)
	if ferr != nil {
		log.Printf("ghost: read %s: %v", k, ferr)
	}
	return s.Record(ctx, atsName, slug, jobs, ferr)
}

// Prune deletes openings closed (or last seen) more than a year ago.
func (s *Service) Prune(ctx context.Context) error {
	cut := s.now().Add(-keepClosed)
	return s.DB.WithContext(ctx).Where("last_seen < ?", cut).Delete(&models.BoardOpening{}).Error
}

// Evergreen phrases: the posting is for a talent pool or future openings,
// not a role being filled now. Footers inviting people to a "talent
// community" are common on real postings, so those count only in the title.
var (
	evergreenText  = regexp.MustCompile(`(?i)\b(evergreen (role|requisition|req|posting|position|opening|job)|for future (openings|opportunities|roles|positions|needs|vacancies)|(always|continuously|constantly) (accepting|looking for|seeking|hiring)|no (current|immediate) (openings?|vacanc(y|ies)|positions?)|(may|might) not be (immediately )?(available|open)|not (an?|currently an?) (active|open|current) (opening|vacancy|position|role)|(build|building|grow|growing) (a|our) (pipeline|pool) of (candidates|talent)|pipeline (role|requisition|posting)|future (hiring|talent) needs)\b`)
	evergreenTitle = regexp.MustCompile(`(?i)\b(talent (pool|community|network|pipeline)|general application|future opportunities|future openings|expression of interest|evergreen)\b`)
)

// Evergreen returns the title or sentence that marks a posting as a talent
// pool or future-openings listing, or "".
func Evergreen(title, description string) string {
	if evergreenTitle.MatchString(title) {
		return strings.TrimSpace(title)
	}
	if loc := evergreenText.FindStringIndex(description); loc != nil {
		return visa.Sentence(description, loc[0], loc[1])
	}
	return ""
}

// Set fills in the job's EvergreenQuote from its text.
func Set(j *models.Job) { j.EvergreenQuote = Evergreen(j.Title, j.Description) }

// Backfill sets EvergreenQuote on stored jobs (for jobs stored before it existed).
func Backfill(ctx context.Context, db *gorm.DB) {
	var jobs []models.Job
	err := db.WithContext(ctx).Select("id", "title", "description").
		Where(`evergreen_quote = '' AND (title ~* '(talent|general application|future|interest|evergreen)' OR description ~* '(evergreen|future|always|continuously|constantly|no current|no immediate|not be|pipeline|not an|not a )')`).
		FindInBatches(&jobs, 200, func(tx *gorm.DB, _ int) error {
			for _, j := range jobs {
				q := Evergreen(j.Title, j.Description)
				if q == "" {
					continue
				}
				if err := tx.Model(&models.Job{}).Where("id = ?", j.ID).Update("evergreen_quote", q).Error; err != nil {
					return err
				}
			}
			return nil
		}).Error
	if err != nil {
		log.Printf("evergreen backfill: %v", err)
	}
}

// facts is what Attach looks up for a set of jobs.
type facts struct {
	openings  map[[3]string]models.BoardOpening
	firstSeen map[string]time.Time // pool postings by dedupe key
	company   map[[2]string]*models.Forecast
	all       *models.Forecast
}

// Attach sets Freshness on each job from what we already know (no network).
// Set Replies first (replies.Attach): a rarely answering employer counts.
func (s *Service) Attach(ctx context.Context, jobs []models.Job) error {
	if len(jobs) == 0 {
		return nil
	}
	db := s.DB.WithContext(ctx)
	f := facts{
		openings:  map[[3]string]models.BoardOpening{},
		firstSeen: map[string]time.Time{}, company: map[[2]string]*models.Forecast{},
	}
	var refs [][]any
	var boards [][]any
	seenBoard := map[[2]string]bool{}
	var keys []string
	for _, j := range jobs {
		if a, sl, id, ok := Ref(j); ok {
			refs = append(refs, []any{a, sl, id})
			if b := [2]string{a, sl}; !seenBoard[b] {
				seenBoard[b] = true
				boards = append(boards, []any{a, sl})
			}
		}
		if j.DedupeKey != "" {
			keys = append(keys, j.DedupeKey)
		}
	}
	if len(refs) > 0 {
		var rows []models.BoardOpening
		if err := db.Where("(ats, slug, external_id) IN ?", refs).Find(&rows).Error; err != nil {
			return err
		}
		for _, o := range rows {
			f.openings[[3]string{o.ATS, o.Slug, o.ExternalID}] = o
		}
		var meds []struct {
			ATS, Slug string
			N         int
			Median    float64
		}
		if err := db.Raw(`SELECT ats, slug, COUNT(*) AS n,
				percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM closed_at - COALESCE(posted_at, first_seen)) / 86400) AS median
			FROM board_openings
			WHERE closed_at IS NOT NULL AND closed_at > COALESCE(posted_at, first_seen) AND (ats, slug) IN ?
			GROUP BY ats, slug HAVING COUNT(*) >= ?`, boards, minCompanyClosed).Scan(&meds).Error; err != nil {
			return err
		}
		for _, m := range meds {
			f.company[[2]string{m.ATS, m.Slug}] = &models.Forecast{MedianDays: int(math.Round(m.Median)), Closed: m.N, Scope: "company"}
		}
	}
	if len(keys) > 0 {
		var ps []struct {
			DedupeKey string
			CreatedAt time.Time
		}
		if err := db.Model(&models.Posting{}).Select("dedupe_key", "created_at").Where("dedupe_key IN ?", keys).Scan(&ps).Error; err != nil {
			return err
		}
		for _, p := range ps {
			f.firstSeen[p.DedupeKey] = p.CreatedAt
		}
	}
	all, err := s.allForecast(ctx)
	if err != nil {
		return err
	}
	f.all = all
	now := s.now()
	for i := range jobs {
		fr := assess(jobs[i], now, f)
		jobs[i].Freshness = &fr
	}
	return nil
}

// allForecast is the median life of every opening we saw close, cached for an hour.
func (s *Service) allForecast(ctx context.Context) (*models.Forecast, error) {
	s.mu.Lock()
	if !s.allAt.IsZero() && s.now().Sub(s.allAt) < time.Hour {
		f := s.all
		s.mu.Unlock()
		return f, nil
	}
	s.mu.Unlock()
	var m struct {
		N      int
		Median *float64
	}
	if err := s.DB.WithContext(ctx).Raw(`SELECT COUNT(*) AS n,
			percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM closed_at - COALESCE(posted_at, first_seen)) / 86400) AS median
		FROM board_openings WHERE closed_at IS NOT NULL AND closed_at > COALESCE(posted_at, first_seen)`).Scan(&m).Error; err != nil {
		return nil, err
	}
	var f *models.Forecast
	if m.N >= minAllClosed && m.Median != nil {
		f = &models.Forecast{MedianDays: int(math.Round(*m.Median)), Closed: m.N, Scope: "all"}
	}
	s.mu.Lock()
	s.all, s.allAt = f, s.now()
	s.mu.Unlock()
	return f, nil
}

// Scores at which a job counts as caution or a likely ghost.
const (
	cautionScore = 2
	ghostScore   = 4
)

func days(d time.Duration) int {
	if d < 0 {
		return 0
	}
	return int(d.Hours() / 24)
}

func ago(n int) string {
	switch n {
	case 0:
		return "today"
	case 1:
		return "yesterday"
	}
	return fmt.Sprintf("%d days ago", n)
}

func assess(j models.Job, now time.Time, f facts) models.Freshness {
	out := models.Freshness{Level: models.FreshOK, Signals: []models.FreshSignal{}}
	score := 0
	add := func(code, text string, good bool, weight int) {
		out.Signals = append(out.Signals, models.FreshSignal{Code: code, Text: text, Good: good})
		score += weight
	}

	posted := j.PostedAt
	closed := false
	atsName, slug, id, onBoard := Ref(j)
	if onBoard {
		if o, ok := f.openings[[3]string{atsName, slug, id}]; ok {
			if posted == nil {
				posted = o.PostedAt
			}
			switch {
			case o.ClosedAt != nil:
				closed = true
				no := false
				out.Listed, out.CheckedAt = &no, o.ClosedAt
				add("closed", fmt.Sprintf("Taken down from %s's careers page %s.", j.Company, ago(days(now.Sub(*o.ClosedAt)))), false, 0)
			case now.Sub(o.LastSeen) <= listedFresh:
				yes, seen := true, o.LastSeen
				out.Listed, out.CheckedAt = &yes, &seen
				add("listed", fmt.Sprintf("Still listed on %s's careers page.", j.Company), true, 0)
			}
		}
	}

	if posted != nil {
		n := days(now.Sub(*posted))
		out.DaysOpen = &n
		switch {
		case n >= 60:
			add("old", fmt.Sprintf("Posted %s.", ago(n)), false, 3)
		case n >= 30:
			add("old", fmt.Sprintf("Posted %s.", ago(n)), false, 2)
		case n <= 7:
			add("new", fmt.Sprintf("Posted %s.", ago(n)), true, 0)
		}
		if first, ok := f.firstSeen[j.DedupeKey]; ok {
			if gap := days(posted.Sub(first)); gap >= 21 {
				add("reposted", fmt.Sprintf("We first saw this listing %d days before its current posting date, so it may have been re-posted.", gap), false, 2)
			}
		}
	}

	if j.EvergreenQuote != "" {
		add("evergreen", fmt.Sprintf("The posting reads like a talent pool or future-openings listing: “%s”", j.EvergreenQuote), false, 3)
	}

	if r := j.Replies; r != nil && r.Enough && r.Applications > 0 {
		rate := float64(r.Replies) / float64(r.Applications)
		text := fmt.Sprintf("Hunt HQ users heard back on %d of %d applications to %s.", r.Replies, r.Applications, j.Company)
		switch {
		case rate < 0.15:
			add("replies", text, false, 1)
		case rate >= 0.5:
			add("replies", text, true, 0)
		}
	}

	switch {
	case closed:
		out.Level = models.FreshClosed
	case score >= ghostScore:
		out.Level = models.FreshGhost
	case score >= cautionScore:
		out.Level = models.FreshCaution
	}

	if !closed && out.DaysOpen != nil {
		fc := f.all
		if onBoard {
			if c := f.company[[2]string{atsName, slug}]; c != nil {
				fc = c
			}
		}
		if fc != nil && fc.MedianDays > 0 {
			c := *fc
			left := max(0, c.MedianDays-*out.DaysOpen)
			c.DaysLeft = &left
			c.Soon = *out.DaysOpen*4 >= c.MedianDays*3
			out.Forecast = &c
		}
	}
	return out
}
