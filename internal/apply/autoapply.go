package apply

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ats"
	"github.com/dsaxena-py/hunt_hq_backend/internal/docx"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume"
	"github.com/dsaxena-py/hunt_hq_backend/internal/usage"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var (
	ErrNotSupported     = errors.New("auto apply works with Greenhouse, Lever and Ashby forms; apply to this one yourself")
	ErrNoTailored       = errors.New("you haven't finalized a tailored resume for this job yet")
	ErrAlreadySubmitted = errors.New("you already applied to this job")
	ErrNotStarted       = errors.New("this application isn't waiting to be sent")
	ErrBadChoice        = errors.New("choose the uploaded or the tailored resume")
)

// IncompleteError means the profile is missing details auto apply needs.
type IncompleteError struct{ Completion Completion }

func (e IncompleteError) Error() string {
	labels := make([]string, 0, len(e.Completion.Missing))
	for _, m := range e.Completion.Missing {
		labels = append(labels, m.Label)
	}
	return "finish your profile before auto applying; missing: " + strings.Join(labels, ", ")
}

// Supported reports whether the extension can fill this job's form.
func Supported(atsName string) bool {
	return atsName == ats.Greenhouse || atsName == ats.Lever || atsName == ats.Ashby
}

// Completion loads the user's profile completion.
func (s *Service) Completion(ctx context.Context, userID uint) (Completion, error) {
	db := s.DB.WithContext(ctx)
	var p models.Profile
	if err := db.Where("user_id = ?", userID).Limit(1).Find(&p).Error; err != nil {
		return Completion{}, err
	}
	var n int64
	if err := db.Model(&models.Resume{}).Where("user_id = ?", userID).Count(&n).Error; err != nil {
		return Completion{}, err
	}
	return ProfileCompletion(p, n > 0), nil
}

// RequireComplete returns an IncompleteError unless the profile is complete.
func (s *Service) RequireComplete(ctx context.Context, userID uint) error {
	c, err := s.Completion(ctx, userID)
	if err != nil {
		return err
	}
	if !c.Complete() {
		return IncompleteError{c}
	}
	return nil
}

// HasTailored reports whether the user finalized a tailored resume for the job.
func (s *Service) HasTailored(ctx context.Context, userID, jobID uint) bool {
	var r models.Resume
	if err := s.DB.WithContext(ctx).Omit("data").Where("user_id = ?", userID).First(&r).Error; err != nil {
		return false
	}
	return s.tailoredResume(ctx, models.Job{ID: jobID, UserID: userID}, &r) != nil
}

// AutoApply is the user's go-ahead to apply to one job through the browser
// extension with the chosen resume. A ready application is approved right
// away; one still to be prepared is approved once it's ready. If answers
// need the user, the application waits for their review.
func (s *Service) AutoApply(ctx context.Context, userID, jobID uint, choice string) (*models.Application, error) {
	if choice != models.ResumeUploaded && choice != models.ResumeTailored {
		return nil, ErrBadChoice
	}
	if err := s.RequireComplete(ctx, userID); err != nil {
		return nil, err
	}
	db := s.DB.WithContext(ctx)
	var job models.Job
	if err := db.Where("user_id = ?", userID).First(&job, jobID).Error; err != nil {
		return nil, err
	}
	if job.ApplyRoute != "auto" || !Supported(job.ApplyATS) {
		return nil, ErrNotSupported
	}
	if choice == models.ResumeTailored && !s.HasTailored(ctx, userID, jobID) {
		return nil, ErrNoTailored
	}

	var app models.Application
	err := db.Where("user_id = ? AND job_id = ?", userID, jobID).First(&app).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && app.Status == models.AppFailed):
		// Prepare it first; prepareAll approves it when it's ready.
		if _, err := s.Start(userID, []uint{jobID}); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	case app.Status == models.AppSubmitted:
		return nil, ErrAlreadySubmitted
	}

	updates := map[string]any{"resume_choice": choice, "auto_submit": true, "submit_note": ""}
	if err := db.Model(&models.Application{}).Where("user_id = ? AND job_id = ?", userID, jobID).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := s.approveIfReady(ctx, userID, jobID,
		models.AppReady, models.AppNeedsYou, models.AppSubmitting, models.AppApproved); err != nil {
		return nil, err
	}
	if err := db.Preload("Job").Where("user_id = ? AND job_id = ?", userID, jobID).First(&app).Error; err != nil {
		return nil, err
	}
	return &app, nil
}

// approveIfReady approves an auto-submit application in one of the given
// statuses, which puts it in the extension's queue.
func (s *Service) approveIfReady(ctx context.Context, userID, jobID uint, from ...string) error {
	tx := s.DB.WithContext(ctx).Model(&models.Application{}).
		Where("user_id = ? AND job_id = ? AND auto_submit AND status IN ?", userID, jobID, from).
		Updates(map[string]any{"status": models.AppApproved, "approved_at": time.Now(), "submit_note": ""})
	if tx.Error != nil || tx.RowsAffected == 0 {
		return tx.Error
	}
	return s.DB.WithContext(ctx).Model(&models.Job{}).Where("user_id = ? AND id = ? AND status = ?", userID, jobID, "new").
		Update("status", "ready").Error
}

// Queue returns approved applications for the extension to send, oldest
// approval first.
func (s *Service) Queue(ctx context.Context, userID uint) ([]models.Application, error) {
	var apps []models.Application
	err := s.DB.WithContext(ctx).Preload("Job", func(db *gorm.DB) *gorm.DB { return db.Select("id", "title", "company") }).
		Where("user_id = ? AND status = ? AND ats IN ?", userID, models.AppApproved, []string{ats.Greenhouse, ats.Lever, ats.Ashby}).
		Order("approved_at, id").Limit(20).Find(&apps).Error
	return apps, err
}

// Claim marks an approved application as being sent by the extension.
func (s *Service) Claim(ctx context.Context, userID, appID uint) (*models.Application, error) {
	db := s.DB.WithContext(ctx)
	res := db.Model(&models.Application{}).
		Where("id = ? AND user_id = ? AND status IN ?", appID, userID, []string{models.AppApproved, models.AppSubmitting, models.AppNeedsYou}).
		Updates(map[string]any{"status": models.AppSubmitting, "submit_note": ""})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrNotStarted
	}
	var app models.Application
	if err := db.Preload("Job", func(db *gorm.DB) *gorm.DB { return db.Select("id", "title", "company") }).
		First(&app, appID).Error; err != nil {
		return nil, err
	}
	return &app, nil
}

// Report records how sending went. Submitted applications mark the job
// as applied.
func (s *Service) Report(ctx context.Context, userID, appID uint, status, note string) error {
	if status != models.AppSubmitted && status != models.AppNeedsYou {
		return fmt.Errorf("status must be submitted or needs_you")
	}
	if utf8.RuneCountInString(note) > 500 {
		note = string([]rune(note)[:500])
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var app models.Application
		if err := tx.Where("user_id = ?", userID).First(&app, appID).Error; err != nil {
			return err
		}
		if app.Status == models.AppSubmitted {
			return nil // already done; a late report changes nothing
		}
		if app.Status != models.AppSubmitting && app.Status != models.AppNeedsYou {
			return ErrNotStarted
		}
		updates := map[string]any{"status": status, "submit_note": strings.TrimSpace(note)}
		if status == models.AppSubmitted {
			updates["submitted_at"] = time.Now()
		}
		if err := tx.Model(&app).Updates(updates).Error; err != nil {
			return err
		}
		if status == models.AppSubmitted {
			return tx.Model(&models.Job{}).Where("user_id = ? AND id = ?", userID, app.JobID).
				Updates(map[string]any{"status": models.JobStatusApplied, "applied_at": gorm.Expr("COALESCE(applied_at, now())")}).Error
		}
		return nil
	})
}

// ResumeFile is the resume the extension attaches for an application.
func (s *Service) ResumeFile(ctx context.Context, app *models.Application) (data []byte, name, contentType string, err error) {
	var r models.Resume
	if err := s.DB.WithContext(ctx).Where("user_id = ?", app.UserID).First(&r).Error; err != nil {
		return nil, "", "", err
	}
	if app.ResumeChoice == models.ResumeTailored {
		if pdf := s.tailoredResume(ctx, models.Job{ID: app.JobID, UserID: app.UserID}, &r); pdf != nil {
			return pdf, fileBase(r.Parsed.Data().Name, r.FileName) + ".pdf", "application/pdf", nil
		}
	}
	data, err = resume.Load(ctx, s.Files, &r)
	if err != nil {
		return nil, "", "", err
	}
	return data, r.FileName, r.ContentType, nil
}

// fileBase is "First Last - Resume", or the uploaded file's name.
func fileBase(name, fallback string) string {
	if name = strings.TrimSpace(name); name != "" {
		return name + " - Resume"
	}
	return strings.TrimSuffix(fallback, ".pdf")
}

// CoverLetterFile renders the application's cover letter as a PDF.
func (s *Service) CoverLetterFile(ctx context.Context, app *models.Application) ([]byte, string, error) {
	if strings.TrimSpace(app.CoverLetter) == "" {
		return nil, "", errors.New("this application has no cover letter")
	}
	a, _, err := s.loadApplicant(ctx, app.UserID)
	if err != nil {
		return nil, "", err
	}
	contact := strings.Join(nonEmpty(a.Email, a.Profile.Phone, a.Location()), "  |  ")
	pdf, err := resume.LetterPDF(a.FullName(), contact, app.CoverLetter)
	return pdf, a.FullName() + " - Cover letter.pdf", err
}

func nonEmpty(vals ...string) []string {
	out := []string{}
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}

// PageField is a question the extension found on the application form.
type PageField struct {
	Key      string   `json:"key"`   // how the extension finds the field again
	Label    string   `json:"label"` // the question as shown
	Type     string   `json:"type"`  // text, textarea, select, multi_select, date, number, file, checkbox
	Options  []string `json:"options"`
	Required bool     `json:"required"`
}

// FieldValue is the answer for one page field.
type FieldValue struct {
	Key      string `json:"key"`
	Value    string `json:"value"` // for files: "resume" or "cover_letter"
	Source   string `json:"source"`
	NeedsYou bool   `json:"needs_you"`
	Note     string `json:"note,omitempty"`
}

const (
	maxPageFields  = 120
	maxLabelLength = 500
	maxOptions     = 300
)

// Resolve answers the fields the extension found on the form. Answers
// prepared earlier are reused (matched by field id or question); the rest
// come from the profile, then Claude. Self-identification questions are
// only answered from the profile, and consent checkboxes are left to the
// user. New answers are saved on the application so the user can see them.
func (s *Service) Resolve(ctx context.Context, app *models.Application, fields []PageField) ([]FieldValue, error) {
	if len(fields) > maxPageFields {
		return nil, fmt.Errorf("at most %d fields", maxPageFields)
	}
	applicant, res, err := s.loadApplicant(ctx, app.UserID)
	if err != nil {
		return nil, err
	}

	stored := []models.Answer(app.Answers)
	byID := map[string]int{}
	byLabel := map[string]int{}
	for i, a := range stored {
		byID[strings.ToLower(a.ID)] = i
		byLabel[normLabel(a.Label)] = i
	}

	answers := make([]models.Answer, len(fields))
	for i, f := range fields {
		f.Label = truncateRunes(strings.TrimSpace(f.Label), maxLabelLength)
		if len(f.Options) > maxOptions {
			f.Options = f.Options[:maxOptions]
		}
		q := models.Answer{ID: f.Key, Label: f.Label, Required: f.Required, Options: f.Options, Sensitive: IsSensitive(f.Label)}
		switch f.Type {
		case "textarea":
			q.Type = models.FieldTextarea
		case "select", "checkbox":
			q.Type = models.FieldSelect
		case "multi_select":
			q.Type = models.FieldMultiSelect
		case "file":
			q.Type = models.FieldFile
		default:
			q.Type = models.FieldText
		}
		// Reuse what was prepared (and maybe edited by the user) for this question.
		j, ok := byID[strings.ToLower(f.Key)]
		if !ok {
			j, ok = byLabel[normLabel(f.Label)]
		}
		if ok && stored[j].Value != "" && q.Type != models.FieldFile {
			v := stored[j].Value
			if len(q.Options) > 0 && !ValidOption(q, v) {
				v = matchOption(q.Options, v)
			}
			if v != "" {
				q.Value, q.Source = v, stored[j].Source
			}
		}
		answers[i] = q
	}

	// Files: the resume and the cover letter; anything else is the user's.
	for i := range answers {
		q := &answers[i]
		if q.Type != models.FieldFile {
			continue
		}
		l := strings.ToLower(q.Label + " " + q.ID)
		switch {
		case IsCoverLetter(*q) && app.CoverLetter != "":
			q.Value, q.Source = "cover_letter", models.AnswerAI
		case strings.Contains(l, "resume") || strings.Contains(l, "cv"):
			q.Value, q.Source = "resume", models.AnswerProfile
		}
	}

	FillFromProfile(answers, applicant)

	// Checkboxes that agree to something are the user's call.
	consent := func(q models.Answer) bool {
		l := strings.ToLower(q.Label)
		return len(q.Options) <= 1 && (strings.Contains(l, "agree") || strings.Contains(l, "consent") ||
			strings.Contains(l, "acknowledge") || strings.Contains(l, "certify") || strings.Contains(l, "privacy"))
	}

	var open []models.Answer
	for _, q := range answers {
		if q.Value == "" && !q.Sensitive && q.Type != models.FieldFile && !consent(q) {
			open = append(open, q)
		}
	}
	if len(open) > 0 && s.Writer != nil {
		var job models.Job
		if err := s.DB.WithContext(ctx).First(&job, app.JobID).Error; err != nil {
			return nil, err
		}
		in, err := s.writeInput(ctx, applicant, res, job, job.Description, open)
		if err != nil {
			return nil, err
		}
		in.Company = job.Company
		// A letter only if this page has a place for one and none was written yet.
		in.WantCoverLetter = app.CoverLetter == "" && hasCoverLetterField(answers)
		out, err := s.Writer.Write(usage.For(ctx, app.UserID, usage.Application), in)
		if err != nil {
			return nil, err
		}
		applyWritten(answers, out.Answers)
		if app.CoverLetter == "" && strings.TrimSpace(out.CoverLetter) != "" {
			app.CoverLetter = strings.TrimSpace(out.CoverLetter)
		}
	}

	values := make([]FieldValue, len(answers))
	for i, q := range answers {
		v := FieldValue{Key: q.ID, Value: q.Value, Source: q.Source, Note: q.Note}
		switch {
		case q.Value != "" && q.NeedsReview:
			v.NeedsYou = true // Claude wasn't sure; filled in but left for the user to check
		case q.Value == "" && q.Required:
			v.NeedsYou = true
			switch {
			case q.Sensitive:
				v.Note = "Only you can answer this; add your answer under Self-identification in your profile."
			case consent(q):
				v.Note = "Read this and tick it yourself."
			case q.Type == models.FieldFile:
				v.Note = "Attach this file yourself."
			case v.Note == "":
				v.Note = "Needs your answer."
			}
		}
		values[i] = v
	}

	// Keep the new answers with the application.
	for _, q := range answers {
		if q.Value == "" || q.Type == models.FieldFile {
			continue
		}
		if _, ok := byID[strings.ToLower(q.ID)]; ok {
			continue
		}
		if _, ok := byLabel[normLabel(q.Label)]; ok {
			continue
		}
		stored = append(stored, q)
	}
	err = s.DB.WithContext(ctx).Model(&models.Application{}).Where("id = ?", app.ID).
		Updates(map[string]any{"answers": datatypes.JSONSlice[models.Answer](stored), "cover_letter": app.CoverLetter}).Error
	return values, err
}

func normLabel(s string) string {
	s = strings.ToLower(strings.TrimRight(strings.TrimSpace(s), "*✱ :"))
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// writeInput builds what Claude sees for an application: the resume (the
// tailored one when there is one), the job and the open questions.
func (s *Service) writeInput(ctx context.Context, a Applicant, r *models.Resume, j models.Job, jobDesc string, open []models.Answer) (WriteInput, error) {
	in := WriteInput{Applicant: a, JobTitle: j.Title, Company: j.Company, JobText: jobDesc, Questions: open}
	if pdf := s.tailoredResume(ctx, j, r); pdf != nil {
		in.ResumePDF = pdf
	} else {
		data, err := resume.Load(ctx, s.Files, r)
		if err != nil {
			return in, err
		}
		if strings.HasSuffix(strings.ToLower(r.FileName), ".docx") {
			text, err := docx.Text(data)
			if err != nil {
				return in, err
			}
			in.ResumeText = text
		} else if bytes.HasPrefix(data, []byte("%PDF")) {
			in.ResumePDF = data
		}
	}
	return in, nil
}
