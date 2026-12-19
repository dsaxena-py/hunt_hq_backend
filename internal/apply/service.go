package apply

import (
	"context"
	"errors"
	"fmt"
	"github.com/dsaxena-py/hunt_hq_backend/internal/companies"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ats"
	"github.com/dsaxena-py/hunt_hq_backend/internal/files"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume/pick"
	"github.com/dsaxena-py/hunt_hq_backend/internal/usage"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrBusy means applications are already being prepared for this user.
var ErrBusy = errors.New("applications are already being prepared")

// LimitError: the user's plan allows no more applications right now.
type LimitError struct{ Msg string }

func (e LimitError) Error() string { return e.Msg }

// allowed cuts jobs down to what the user's plan allows. It returns a
// LimitError when that's none.
func (s *Service) allowed(ctx context.Context, userID uint, jobs []models.Job) ([]models.Job, error) {
	if s.Allowance == nil || len(jobs) == 0 {
		return jobs, nil
	}
	left, why, err := s.Allowance(ctx, userID)
	if err != nil {
		return nil, err
	}
	if left <= 0 {
		return nil, LimitError{why}
	}
	return jobs[:min(len(jobs), left)], nil
}

// Service prepares applications: reads each form's questions, fills what the
// profile covers, and has Claude write the rest. Nothing is ever submitted
// here; the user approves each application first.
type Service struct {
	DB                *gorm.DB
	Files             *files.Store // S3 bucket with resume files; nil: they're in the database
	HTTP              *http.Client
	GreenhouseBaseURL string
	Writer            Writer // nil: no cover letters or AI answers
	MaxPerRun         int    // limit per batch (cost control)
	// MaxPerDay caps applications prepared automatically (PrepareNew) per
	// user in 24 hours, however many runs there are. 0: no daily cap.
	MaxPerDay int
	// Allowance says how many more applications the user's plan lets them
	// prepare now, and if none, why (internal/plans). nil: no plan limit.
	Allowance func(ctx context.Context, userID uint) (left int, why string, err error)
	// UseBatches sends the morning run (PrepareNew) through the Message
	// Batches API when Writer supports it: half price, results usually
	// within an hour (CheckBatches collects them).
	UseBatches bool

	mu      sync.Mutex
	running map[uint]bool
}

func (s *Service) httpClient() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// Running reports whether a batch is in progress for the user.
func (s *Service) Running(userID uint) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[userID]
}

func (s *Service) lock(userID uint) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running == nil {
		s.running = map[uint]bool{}
	}
	if s.running[userID] {
		return false
	}
	s.running[userID] = true
	return true
}

func (s *Service) unlock(userID uint) {
	s.mu.Lock()
	delete(s.running, userID)
	s.mu.Unlock()
}

// Candidates returns auto-route jobs the user hasn't prepared, skipped or
// applied to, newest first. Empty jobIDs means every such job.
func (s *Service) Candidates(ctx context.Context, userID uint, jobIDs []uint) ([]models.Job, error) {
	q := s.DB.WithContext(ctx).
		Where("user_id = ? AND apply_route = ? AND status IN ?", userID, "auto", []string{"new", "ready"}).
		Where("NOT EXISTS (SELECT 1 FROM applications a WHERE a.job_id = jobs.id AND a.user_id = jobs.user_id AND a.status NOT IN ?)", []string{models.AppFailed})
	if len(jobIDs) > 0 {
		q = q.Where("id IN ?", jobIDs)
	} else {
		// Hidden companies' jobs aren't prepared unless asked for by id.
		q = companies.Visible(q, userID)
	}
	limit := s.MaxPerRun
	if limit <= 0 {
		limit = 25
	}
	var jobs []models.Job
	err := q.Order("posted_at DESC NULLS LAST, id DESC").Limit(limit).Find(&jobs).Error
	return jobs, err
}

// Start prepares the given jobs (or every candidate) in the background and
// returns how many were queued.
func (s *Service) Start(userID uint, jobIDs []uint) (int, error) {
	jobs, err := s.Candidates(context.Background(), userID, jobIDs)
	if err != nil {
		return 0, err
	}
	if len(jobs) == 0 {
		return 0, nil
	}
	if jobs, err = s.allowed(context.Background(), userID, jobs); err != nil {
		return 0, err
	}
	if !s.lock(userID) {
		return 0, ErrBusy
	}
	// Mark them as preparing now so the list shows them straight away.
	for _, j := range jobs {
		s.placeholder(context.Background(), userID, j)
	}
	go func() {
		defer s.unlock(userID)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		s.prepareAll(ctx, userID, jobs)
	}()
	return len(jobs), nil
}

// PrepareNew is run after the daily fetch: it prepares new auto-route jobs.
func (s *Service) PrepareNew(ctx context.Context, userID uint) {
	jobs, err := s.Candidates(ctx, userID, nil)
	if err != nil {
		log.Printf("prepare for user %d: %v", userID, err)
		return
	}
	if s.MaxPerDay > 0 && len(jobs) > 0 {
		var recent int64
		if err := s.DB.WithContext(ctx).Model(&models.Application{}).
			Where("user_id = ? AND created_at > ?", userID, time.Now().Add(-24*time.Hour)).Count(&recent).Error; err != nil {
			log.Printf("prepare for user %d: %v", userID, err)
			return
		}
		left := max(0, s.MaxPerDay-int(recent))
		jobs = jobs[:min(len(jobs), left)]
	}
	if jobs, err = s.allowed(ctx, userID, jobs); err != nil {
		var lim LimitError
		if !errors.As(err, &lim) {
			log.Printf("prepare for user %d: %v", userID, err)
		}
		return
	}
	if len(jobs) == 0 || !s.lock(userID) {
		return
	}
	defer s.unlock(userID)
	for _, j := range jobs {
		s.placeholder(ctx, userID, j)
	}
	if bw, ok := s.Writer.(BatchWriter); ok && s.UseBatches {
		s.prepareBatched(ctx, bw, userID, jobs)
		return
	}
	s.prepareAll(ctx, userID, jobs)
}

func (s *Service) placeholder(ctx context.Context, userID uint, j models.Job) {
	app := models.Application{UserID: userID, JobID: j.ID, Status: models.AppPreparing, ATS: j.ApplyATS, ApplyLink: j.ApplyLink}
	err := s.DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "job_id"}},
		DoUpdates: clause.Assignments(map[string]any{"status": models.AppPreparing, "error": "", "updated_at": time.Now()}),
	}).Create(&app).Error
	if err != nil {
		log.Printf("prepare: placeholder for job %d: %v", j.ID, err)
	}
}

func (s *Service) prepareAll(ctx context.Context, userID uint, jobs []models.Job) {
	applicant, err := s.loadApplicant(ctx, userID)
	if err != nil {
		for _, j := range jobs {
			s.fail(ctx, userID, j.ID, err)
		}
		return
	}
	for _, j := range jobs {
		if ctx.Err() != nil {
			s.fail(ctx, userID, j.ID, ctx.Err())
			continue
		}
		app, err := s.prepare(ctx, applicant, j)
		if err != nil {
			log.Printf("prepare job %d for user %d: %v", j.ID, userID, err)
			s.fail(ctx, userID, j.ID, err)
			continue
		}
		s.complete(ctx, app)
	}
}

// complete saves a prepared application and approves it if the user
// already asked to auto apply.
func (s *Service) complete(ctx context.Context, app *models.Application) {
	if err := s.save(ctx, app); err != nil {
		log.Printf("prepare: save job %d: %v", app.JobID, err)
		s.fail(ctx, app.UserID, app.JobID, err)
		return
	}
	if err := s.approveIfReady(ctx, app.UserID, app.JobID, models.AppReady); err != nil {
		log.Printf("prepare: approve job %d: %v", app.JobID, err)
	}
}

func (s *Service) loadApplicant(ctx context.Context, userID uint) (Applicant, error) {
	var u models.User
	if err := s.DB.WithContext(ctx).First(&u, userID).Error; err != nil {
		return Applicant{}, err
	}
	var p models.Profile
	if err := s.DB.WithContext(ctx).Where("user_id = ?", userID).Limit(1).Find(&p).Error; err != nil {
		return Applicant{}, err
	}
	if strings.TrimSpace(p.FirstName) == "" || strings.TrimSpace(p.LastName) == "" {
		return Applicant{}, errors.New("add your first and last name to your profile first")
	}
	if _, err := pick.Default(ctx, s.DB, userID); err != nil {
		return Applicant{}, err
	}
	return Applicant{Email: u.Email, Profile: p, HasResume: true}, nil
}

// jobResume is the resume used for a job (its search's, else the default),
// with its file data.
func (s *Service) jobResume(ctx context.Context, userID, jobID uint) (*models.Resume, error) {
	r, err := pick.ForJob(ctx, s.DB, userID, jobID)
	if err != nil {
		return nil, err
	}
	return pick.WithData(ctx, s.DB, r)
}

// prepare builds the application for a job, with Claude's answers.
func (s *Service) prepare(ctx context.Context, a Applicant, j models.Job) (*models.Application, error) {
	ctx = usage.For(ctx, j.UserID, usage.Application)
	app, in, err := s.draft(ctx, a, j)
	if err != nil {
		return nil, err
	}
	var out *WriteOutput
	if in != nil {
		if out, err = s.Writer.Write(ctx, *in); err != nil {
			return nil, err
		}
	}
	s.finish(app, out)
	return app, nil
}

// draft reads the form and fills in what the profile answers. It returns
// what Claude should write, or nil when nothing is left for Claude: every
// question answered and no place on the form for a cover letter.
func (s *Service) draft(ctx context.Context, a Applicant, j models.Job) (*models.Application, *WriteInput, error) {
	resume, err := s.jobResume(ctx, j.UserID, j.ID)
	if err != nil {
		return nil, nil, err
	}
	app := &models.Application{
		UserID: j.UserID, JobID: j.ID, ATS: j.ApplyATS, ApplyLink: j.ApplyLink,
	}
	jobDesc := j.Description
	switch j.ApplyATS {
	case ats.Greenhouse:
		slug, id, ok := GreenhouseRef(j.ApplyLink)
		if !ok {
			return nil, nil, fmt.Errorf("can't read the Greenhouse job id from %s", j.ApplyLink)
		}
		form, err := FetchGreenhouse(ctx, s.httpClient(), s.GreenhouseBaseURL, slug, id)
		if err != nil {
			return nil, nil, err
		}
		app.Answers = form.Answers
		app.QuestionsComplete = true
		if jobDesc == "" {
			jobDesc = form.Description
		}
	case ats.Lever, ats.Ashby:
		app.Answers = StandardForm(j.ApplyATS)
	default:
		return nil, nil, fmt.Errorf("%s applications can't be prepared automatically", j.ApplyATS)
	}

	FillFromProfile(app.Answers, a)
	// Then the user's own saved answers, before anything is left to Claude.
	bank, err := LoadBank(ctx, s.DB, j.UserID)
	if err != nil {
		return nil, nil, err
	}
	countUses(ctx, s.DB, bank.Fill(app.Answers))

	// Everything still empty and not sensitive goes to Claude.
	var open []models.Answer
	for _, q := range app.Answers {
		if q.Value == "" && !q.Sensitive && q.Type != models.FieldFile {
			open = append(open, q)
		}
	}
	tailored := s.tailoredResume(ctx, j, resume)
	if tailored != nil {
		for i := range app.Answers {
			if q := &app.Answers[i]; q.Type == models.FieldFile && q.Value == "(your uploaded resume)" {
				q.Value = "(your resume tailored for this job: download it on the job page)"
			}
		}
	}
	// Lever and Ashby forms are only fully known on the page, where the
	// extension may find a cover letter field, so they always get a letter.
	wantLetter := !app.QuestionsComplete || hasCoverLetterField(app.Answers)
	if s.Writer == nil || (len(open) == 0 && !wantLetter) {
		return app, nil, nil
	}
	in, err := s.writeInput(ctx, a, resume, j, jobDesc, open)
	if err != nil {
		return nil, nil, err
	}
	in.WantCoverLetter = wantLetter
	return app, &in, nil
}

func hasCoverLetterField(answers []models.Answer) bool {
	for _, q := range answers {
		if IsCoverLetter(q) {
			return true
		}
	}
	return false
}

// finish adds Claude's answers (out may be nil) and works out what still
// needs the user.
func (s *Service) finish(app *models.Application, out *WriteOutput) {
	if out != nil {
		app.CoverLetter = strings.TrimSpace(out.CoverLetter)
		applyWritten(app.Answers, out.Answers)
	}
	for i := range app.Answers {
		q := &app.Answers[i]
		if IsCoverLetter(*q) && q.Value == "" && app.CoverLetter != "" {
			q.Value = "(cover letter below)"
			q.Source = models.AnswerAI
		}
		switch {
		case q.Sensitive && q.Required && q.Value == "":
			q.NeedsReview = true
			q.Note = "Personal question; add your answer under Self-identification in your profile."
		case q.Required && q.Value == "" && q.Note == "":
			q.NeedsReview = true
			if s.Writer == nil {
				q.Note = "Needs an answer (set ANTHROPIC_API_KEY to have Claude draft these)."
			} else {
				q.Note = "Needs an answer."
			}
		}
	}
	now := time.Now()
	app.PreparedAt = &now
	app.Status = Status(app.Answers)
}

// applyWritten copies Claude's answers onto the open questions. Answers that
// don't fit the question (unknown id, invalid option) are dropped.
func applyWritten(answers []models.Answer, written []WrittenAnswer) {
	byID := map[string]WrittenAnswer{}
	for _, w := range written {
		byID[w.ID] = w
	}
	for i := range answers {
		q := &answers[i]
		w, ok := byID[q.ID]
		if !ok || q.Value != "" || q.Sensitive || q.Type == models.FieldFile {
			continue
		}
		v := strings.TrimSpace(w.Value)
		if v != "" && !ValidOption(*q, v) {
			v = ""
			w.Confident = false
			if w.Note == "" {
				w.Note = "Pick one of the options."
			}
		}
		q.Value = v
		if v != "" {
			q.Source = models.AnswerAI
		}
		if !w.Confident || v == "" {
			q.NeedsReview = q.Required || v != ""
			q.Note = strings.TrimSpace(w.Note)
			if q.Note == "" && q.NeedsReview {
				q.Note = "Check this answer."
			}
		}
	}
}

func (s *Service) save(ctx context.Context, app *models.Application) error {
	// A struct condition, so a missing row is created with these keys.
	return s.DB.WithContext(ctx).
		Where(models.Application{UserID: app.UserID, JobID: app.JobID}).
		Assign(map[string]any{
			"status": app.Status, "ats": app.ATS, "apply_link": app.ApplyLink,
			"answers": app.Answers, "cover_letter": app.CoverLetter,
			"questions_complete": app.QuestionsComplete, "error": "",
			"prepared_at": app.PreparedAt, "approved_at": nil, "batch_id": "",
		}).
		FirstOrCreate(&models.Application{}).Error
}

func (s *Service) fail(ctx context.Context, userID, jobID uint, cause error) {
	err := s.DB.WithContext(context.WithoutCancel(ctx)).Model(&models.Application{}).
		Where("user_id = ? AND job_id = ?", userID, jobID).
		Updates(map[string]any{"status": models.AppFailed, "error": cause.Error()}).Error
	if err != nil {
		log.Printf("prepare: mark job %d failed: %v", jobID, err)
	}
}

// tailoredResume returns the PDF of the resume the user tailored for this
// job, or nil if they haven't accepted any changes for it.
func (s *Service) tailoredResume(ctx context.Context, j models.Job, r *models.Resume) []byte {
	var rev models.ResumeReview
	err := s.DB.WithContext(ctx).Where("user_id = ? AND job_id = ? AND status = ? AND resume_version = ?",
		j.UserID, j.ID, models.ReviewReady, r.CreatedAt).First(&rev).Error
	if err != nil {
		return nil
	}
	sel := rev.Selection.Data()
	if len(sel.AddSkills) == 0 && len(sel.RemoveSkills) == 0 && len(sel.BulletIDs) == 0 && !sel.UseSummary {
		return nil
	}
	pdf, err := resume.PDF(resume.Tailor(r.Parsed.Data(), rev.Analysis.Data(), sel))
	if err != nil {
		log.Printf("tailored resume for job %d: %v", j.ID, err)
		return nil
	}
	return pdf
}
