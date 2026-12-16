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

	mu      sync.Mutex
	running bool
}

// Store saves jobs, merging any that match an existing job. It returns how
// many new jobs were created.
func (s *Service) Store(ctx context.Context, jobs []sources.Job, searchQueryID *uint) (int, error) {
	created := 0
	for _, sj := range jobs {
		if sj.Title == "" || sj.Company == "" {
			continue
		}
		ok, err := s.storeOne(ctx, sj, searchQueryID)
		if err != nil {
			return created, err
		}
		if ok {
			created++
		}
	}
	return created, nil
}

func (s *Service) storeOne(ctx context.Context, sj sources.Job, searchQueryID *uint) (bool, error) {
	key := DedupeKey(sj.Company, sj.Title, sj.Location)
	opts := toModelOptions(sj.ApplyOptions)

	var existing models.Job
	err := s.DB.WithContext(ctx).Where("dedupe_key = ?", key).First(&existing).Error
	switch {
	case err == nil:
		merged, changed := mergeOptions(existing.ApplyOptions, opts)
		if existing.Description == "" && sj.Description != "" {
			existing.Description = sj.Description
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

// StartRun records a new fetch run and runs it in the background.
// It returns ErrRunInProgress if one is already running.
func (s *Service) StartRun(trigger string) (*models.FetchRun, error) {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil, ErrRunInProgress
	}
	s.running = true
	s.mu.Unlock()

	run := &models.FetchRun{StartedAt: time.Now(), Trigger: trigger}
	if err := s.DB.Create(run).Error; err != nil {
		s.setRunning(false)
		return nil, err
	}
	go func() {
		defer s.setRunning(false)
		// Generous limit: JSearch can take several seconds per page.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		s.execute(ctx, run)
	}()
	return run, nil
}

func (s *Service) setRunning(v bool) {
	s.mu.Lock()
	s.running = v
	s.mu.Unlock()
}

func (s *Service) execute(ctx context.Context, run *models.FetchRun) {
	var errs []string
	fail := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		log.Printf("fetch run %d: %s", run.ID, msg)
		errs = append(errs, msg)
	}

	var queries []models.SearchQuery
	if err := s.DB.WithContext(ctx).Where("enabled = ?", true).Find(&queries).Error; err != nil {
		fail("load search queries: %v", err)
	}
	for _, q := range queries {
		if s.JSearch == nil || s.JSearch.APIKey == "" {
			fail("skipped %d JSearch queries: JSEARCH_API_KEY is not set", len(queries))
			break
		}
		res, err := s.JSearch.Search(ctx, jsearch.SearchParams{
			Query:           q.Query,
			Country:         q.Country,
			DatePosted:      q.DatePosted,
			RemoteOnly:      q.RemoteOnly,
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
		n, err := s.Store(ctx, res.Jobs, &id)
		run.Created += n
		if err != nil {
			fail("store jsearch %q: %v", q.Query, err)
		}
	}

	var companies []models.WorkdayCompany
	if err := s.DB.WithContext(ctx).Where("enabled = ?", true).Find(&companies).Error; err != nil {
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
		n, err := s.Store(ctx, jobs, nil)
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
	log.Printf("fetch run %d finished: %d found, %d new, %d errors", run.ID, run.Found, run.Created, len(errs))
}
