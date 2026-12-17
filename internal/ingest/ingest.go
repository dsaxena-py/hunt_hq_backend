// Package ingest stores fetched jobs, merging duplicates, and runs fetches
// across all configured sources.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/jsearch"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/workday"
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
	// AfterScheduledFetch runs after each user's daily fetch (used to
	// prepare applications for the new jobs).
	AfterScheduledFetch func(ctx context.Context, userID uint)

	mu      sync.Mutex
	running map[uint]bool // users with a fetch in progress
}

// Store saves jobs, merging any that match an existing job. It returns how
// many new jobs were created.
func (s *Service) Store(ctx context.Context, userID uint, jobs []sources.Job, searchQueryID *uint) (int, error) {
	return s.store(ctx, userID, jobs, searchQueryID, nil)
}

// store saves the jobs that pass keep (all of them when keep is nil).
func (s *Service) store(ctx context.Context, userID uint, jobs []sources.Job, searchQueryID *uint, keep func(sources.Job, string) bool) (int, error) {
	created := 0
	for _, sj := range jobs {
		if sj.Title == "" || sj.Company == "" {
			continue
		}
		site := WorkSite(sj)
		if keep != nil && !keep(sj, site) {
			continue
		}
		ok, err := s.storeOne(ctx, userID, sj, site, searchQueryID)
		if err != nil {
			return created, err
		}
		if ok {
			created++
		}
	}
	return created, nil
}

func (s *Service) storeOne(ctx context.Context, userID uint, sj sources.Job, site string, searchQueryID *uint) (bool, error) {
	key := DedupeKey(sj.Company, sj.Title, sj.Location)
	opts := toModelOptions(sj.ApplyOptions)

	var existing models.Job
	err := s.DB.WithContext(ctx).Where("user_id = ? AND dedupe_key = ?", userID, key).First(&existing).Error
	switch {
	case err == nil:
		merged, changed := mergeOptions(existing.ApplyOptions, opts)
		if existing.Description == "" && sj.Description != "" {
			existing.Description = sj.Description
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
		if !changed {
			return false, nil
		}
		existing.ApplyOptions = merged
		// Re-route only jobs the user hasn't acted on.
		if existing.Status == models.JobStatusNew {
			existing.ApplyLink, existing.ApplyATS, existing.ApplyRoute = Route(existing.Company, merged)
		}
		return false, s.DB.WithContext(ctx).Save(&existing).Error
	case errors.Is(err, gorm.ErrRecordNotFound):
	default:
		return false, err
	}

	link, atsName, route := Route(sj.Company, opts)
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
		ApplyRoute:     route,
		ApplyOptions:   opts,
		Highlights:     datatypes.JSONMap(sj.Highlights),
		Status:         models.JobStatusNew,
		SearchQueryID:  searchQueryID,
	}
	if err := s.DB.WithContext(ctx).Create(&j).Error; err != nil {
		return false, err
	}
	return true, nil
}

// StartRun records a new fetch run for a user and runs it in the background.
// It returns ErrRunInProgress if one is already running for that user.
func (s *Service) StartRun(userID uint, trigger string) (*models.FetchRun, error) {
	run, err := s.begin(userID, trigger)
	if err != nil {
		return nil, err
	}
	go func() {
		// Generous limit: JSearch can take several seconds per page.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		s.execute(ctx, run)
	}()
	return run, nil
}

// RunScheduled fetches jobs for every user with an enabled search or Workday
// company and a free trial that hasn't ended, one user at a time.
func (s *Service) RunScheduled(ctx context.Context) {
	var userIDs []uint
	err := s.DB.WithContext(ctx).Raw(`
		SELECT u.id FROM users u
		WHERE COALESCE(u.trial_ends_at, u.created_at + make_interval(days => ?)) > now()
		  AND u.id IN (
			SELECT user_id FROM search_queries WHERE enabled
			UNION
			SELECT user_id FROM workday_companies WHERE enabled)
		ORDER BY u.id`, models.TrialDays).Scan(&userIDs).Error
	if err != nil {
		log.Printf("scheduled fetch: list users: %v", err)
		return
	}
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

func (s *Service) execute(ctx context.Context, run *models.FetchRun) {
	defer s.done(run.UserID)
	var errs []string
	fail := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		log.Printf("fetch run %d (user %d): %s", run.ID, run.UserID, msg)
		errs = append(errs, msg)
	}

	var queries []models.SearchQuery
	if err := s.DB.WithContext(ctx).Where("user_id = ? AND enabled = ?", run.UserID, true).Find(&queries).Error; err != nil {
		fail("load search queries: %v", err)
	}
	for _, q := range queries {
		if s.JSearch == nil || s.JSearch.APIKey == "" {
			fail("skipped %d JSearch queries: JSEARCH_API_KEY is not set", len(queries))
			break
		}
		res, err := s.JSearch.Search(ctx, jsearch.SearchParams{
			Query:           SearchText(q),
			Country:         q.Country,
			DatePosted:      q.DatePosted,
			RemoteOnly:      q.WorkSite == models.WorkSiteRemote,
			EmploymentTypes: q.EmploymentTypes,
			JobRequirements: q.JobRequirements,
			NumPages:        q.NumPages,
		})
		if err != nil {
			fail("jsearch %q: %v", q.Query, err)
			continue
		}
		run.Found += len(res.Jobs)
		id := q.ID
		kept := 0
		n, err := s.store(ctx, run.UserID, res.Jobs, &id, func(j sources.Job, site string) bool {
			ok := Matches(q, j, site)
			if ok {
				kept++
			}
			return ok
		})
		run.Created += n
		run.Filtered += countValid(res.Jobs) - kept
		if err != nil {
			fail("store jsearch %q: %v", q.Query, err)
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

	now := time.Now()
	run.FinishedAt = &now
	run.Errors = strings.Join(errs, "\n")
	if err := s.DB.Save(run).Error; err != nil {
		log.Printf("fetch run %d: save result: %v", run.ID, err)
	}
	log.Printf("fetch run %d (user %d) finished: %d found, %d new, %d errors", run.ID, run.UserID, run.Found, run.Created, len(errs))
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
