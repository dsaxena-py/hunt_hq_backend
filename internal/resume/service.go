package resume

import (
	"context"
	"errors"
	"fmt"
	"github.com/dsaxena-py/hunt_hq_backend/internal/match"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/files"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume/pick"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/dsaxena-py/hunt_hq_backend/internal/usage"
)

var (
	ErrNoAI           = errors.New("resume checks need ANTHROPIC_API_KEY on the server")
	ErrNoResume       = errors.New("upload your resume on the profile page first")
	ErrResumeNotReady = errors.New("your resume is still being read, try again in a moment")
	ErrResumeFailed   = errors.New("your resume couldn't be read; upload it again on the profile page")
	ErrBusy           = errors.New("this job is already being checked")
)

// Service reads resumes and checks them against jobs. With a nil AI,
// resumes are stored but not read, and checks are unavailable.
type Service struct {
	DB    *gorm.DB
	AI    AI
	Files *files.Store // S3 bucket for resume files; nil keeps them in the database

	mu      sync.Mutex
	running map[string]bool
}

func (s *Service) Enabled() bool { return s.AI != nil }

func (s *Service) claim(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running == nil {
		s.running = map[string]bool{}
	}
	if s.running[key] {
		return false
	}
	s.running[key] = true
	return true
}

func (s *Service) release(key string) {
	s.mu.Lock()
	delete(s.running, key)
	s.mu.Unlock()
}

// StartParse reads one of the user's resumes in the background. version is
// the resume's upload time; if a newer file is uploaded meanwhile, this
// result is dropped.
func (s *Service) StartParse(userID, resumeID uint, version time.Time) {
	if s.AI == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := s.Parse(ctx, userID, resumeID, version); err != nil {
			log.Printf("resume parse (user %d, resume %d): %v", userID, resumeID, err)
		}
	}()
}

// ResumePending reads resumes that were never read (uploaded before Claude
// was configured) or whose read was cut off by a restart.
func (s *Service) ResumePending(ctx context.Context) error {
	if s.AI == nil {
		return nil
	}
	var rs []models.Resume
	err := s.DB.WithContext(ctx).Select("id", "user_id", "created_at").
		Where("parse_status IS NULL OR parse_status IN ?", []string{"", models.ResumeParsing}).Find(&rs).Error
	if err != nil {
		return err
	}
	for _, r := range rs {
		if err := s.DB.WithContext(ctx).Model(&models.Resume{}).Where("id = ?", r.ID).
			Update("parse_status", models.ResumeParsing).Error; err != nil {
			return err
		}
		s.StartParse(r.UserID, r.ID, r.CreatedAt)
	}
	return nil
}

// Parse reads one resume now; for the default resume it also fills in
// empty profile fields from it.
func (s *Service) Parse(ctx context.Context, userID, resumeID uint, version time.Time) error {
	ctx = usage.For(ctx, userID, usage.ResumeParse)
	db := s.DB.WithContext(ctx)
	var r models.Resume
	if err := db.Where("user_id = ? AND id = ? AND created_at = ?", userID, resumeID, version).First(&r).Error; err != nil {
		return err
	}
	var p *Parsed
	data, err := Load(ctx, s.Files, &r)
	if err != nil {
		err = fmt.Errorf("couldn't open the uploaded file, try uploading it again (%w)", err)
	} else {
		p, err = s.AI.Parse(ctx, data, r.FileName)
	}
	update := map[string]any{"parse_status": models.ResumeParsed, "parse_error": ""}
	if err != nil {
		update = map[string]any{"parse_status": models.ResumeFailed, "parse_error": friendly(err)}
	} else {
		update["parsed"] = datatypes.NewJSONType(clean(p.Doc))
	}
	res := db.Model(&models.Resume{}).Where("id = ? AND created_at = ?", resumeID, version).Updates(update)
	if res.Error != nil {
		return res.Error
	}
	if err != nil || res.RowsAffected == 0 {
		return err
	}
	if r.IsDefault {
		if err := s.prefill(ctx, userID, p.Facts); err != nil {
			return err
		}
	}
	// Score the user's jobs against the new resume.
	return match.RescoreUser(ctx, s.DB, userID)
}

// prefill copies resume facts into profile fields that are still empty.
func (s *Service) prefill(ctx context.Context, userID uint, f models.ResumeFacts) error {
	db := s.DB.WithContext(ctx)
	p := models.Profile{UserID: userID}
	if err := db.FirstOrCreate(&p, models.Profile{UserID: userID}).Error; err != nil {
		return err
	}
	set := func(dst *string, v string) {
		if strings.TrimSpace(*dst) == "" && len(strings.TrimSpace(v)) <= 200 {
			*dst = strings.TrimSpace(v)
		}
	}
	set(&p.FirstName, f.FirstName)
	set(&p.LastName, f.LastName)
	set(&p.Phone, f.Phone)
	set(&p.City, f.City)
	set(&p.State, f.State)
	set(&p.Country, f.Country)
	set(&p.CurrentTitle, f.CurrentTitle)
	set(&p.CurrentCompany, f.CurrentCompany)
	for _, l := range []struct {
		dst *string
		v   string
	}{{&p.LinkedInURL, f.LinkedInURL}, {&p.GitHubURL, f.GitHubURL}, {&p.PortfolioURL, f.PortfolioURL}} {
		if v := strings.TrimSpace(l.v); v != "" && !strings.Contains(v, "://") {
			l.v = "https://" + v
		}
		set(l.dst, l.v)
	}
	if p.YearsExperience == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(f.YearsExperience)); err == nil && n >= 0 && n <= 70 {
			p.YearsExperience = &n
		}
	}
	if len(p.TargetTitles) == 0 && p.CurrentTitle != "" {
		p.TargetTitles = []string{p.CurrentTitle}
	}
	return db.Save(&p).Error
}

// StartReview checks the user's resume against a job in the background and
// returns the review in its "analyzing" state. Earlier choices are cleared.
func (s *Service) StartReview(ctx context.Context, userID, jobID uint) (*models.ResumeReview, error) {
	if s.AI == nil {
		return nil, ErrNoAI
	}
	db := s.DB.WithContext(ctx)
	var job models.Job
	if err := db.Where("user_id = ?", userID).First(&job, jobID).Error; err != nil {
		return nil, err
	}
	r, err := pick.ForJob(ctx, s.DB, userID, jobID)
	if err != nil {
		if errors.Is(err, pick.ErrNone) {
			return nil, ErrNoResume
		}
		return nil, err
	}
	switch r.ParseStatus {
	case models.ResumeParsed:
	case models.ResumeFailed:
		return nil, ErrResumeFailed
	default:
		return nil, ErrResumeNotReady
	}
	key := fmt.Sprintf("review:%d:%d", userID, jobID)
	if !s.claim(key) {
		return nil, ErrBusy
	}
	rev := models.ResumeReview{UserID: userID, JobID: jobID, Status: models.ReviewAnalyzing, ResumeVersion: r.CreatedAt}
	err = db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "job_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"updated_at", "status", "error", "resume_version", "analysis", "selection"}),
	}).Create(&rev).Error
	if err != nil {
		s.release(key)
		return nil, err
	}
	doc := r.Parsed.Data()
	go func() {
		defer s.release(key)
		ctx, cancel := context.WithTimeout(usage.For(context.Background(), userID, usage.ResumeReview), 10*time.Minute)
		defer cancel()
		a, err := s.AI.Review(ctx, ReviewInput{Doc: doc, Title: job.Title, Company: job.Company, JobText: jobText(job)})
		update := map[string]any{"status": models.ReviewReady, "error": ""}
		if err != nil {
			log.Printf("resume review (user %d, job %d): %v", userID, jobID, err)
			update = map[string]any{"status": models.ReviewFailed, "error": friendly(err)}
		} else {
			Sanitize(a, doc)
			update["analysis"] = datatypes.NewJSONType(*a)
		}
		if err := s.DB.WithContext(ctx).Model(&models.ResumeReview{}).Where("id = ?", rev.ID).Updates(update).Error; err != nil {
			log.Printf("resume review %d: save: %v", rev.ID, err)
		}
	}()
	return &rev, nil
}

// Reviewing reports whether a check is running for this job.
func (s *Service) Reviewing(userID, jobID uint) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[fmt.Sprintf("review:%d:%d", userID, jobID)]
}

func jobText(j models.Job) string {
	var b strings.Builder
	b.WriteString(j.Description)
	for k, v := range j.Highlights {
		if items, ok := v.([]any); ok && len(items) > 0 {
			fmt.Fprintf(&b, "\n\n%s:\n", k)
			for _, it := range items {
				fmt.Fprintf(&b, "- %v\n", it)
			}
		}
	}
	return b.String()
}

func friendly(err error) string {
	msg := err.Error()
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return msg
}
