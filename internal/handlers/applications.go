package handlers

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/apply"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type ApplicationHandler struct {
	DB    *gorm.DB
	Apply *apply.Service
}

var appStatuses = map[string]bool{
	models.AppPreparing: true, models.AppNeedsReview: true, models.AppReady: true, models.AppApproved: true,
	models.AppSubmitted: true, models.AppNeedsYou: true, models.AppFailed: true, models.AppSubmitting: true,
}

// jobSummary loads the job fields the application screens show.
func jobSummary(db *gorm.DB) *gorm.DB {
	return db.Select("id", "title", "company", "company_logo", "location", "is_remote", "posted_at", "apply_link",
		"salary_min", "salary_max", "salary_period", "status")
}

// List returns the user's applications with counts per status.
func (h *ApplicationHandler) List(c *gin.Context) {
	ctx := c.Request.Context()
	q := h.DB.WithContext(ctx).Where("user_id = ?", uid(c))
	if st := c.Query("status"); st != "" {
		var list []string
		for _, s := range strings.Split(st, ",") {
			if !appStatuses[s] {
				badRequest(c, "unknown status "+s)
				return
			}
			list = append(list, s)
		}
		q = q.Where("status IN ?", list)
	}
	var apps []models.Application
	err := q.Preload("Job", jobSummary).Order("updated_at DESC, id DESC").Limit(queryInt(c, "limit", 100, 500)).Find(&apps).Error
	if err != nil {
		dbError(c, err)
		return
	}
	type count struct {
		Status string
		N      int
	}
	var counts []count
	if err := h.DB.WithContext(ctx).Model(&models.Application{}).Select("status, count(*) AS n").
		Where("user_id = ?", uid(c)).Group("status").Scan(&counts).Error; err != nil {
		dbError(c, err)
		return
	}
	byStatus := map[string]int{}
	for _, ct := range counts {
		byStatus[ct.Status] = ct.N
	}
	candidates, err := h.Apply.Candidates(ctx, uid(c), nil)
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"applications": apps,
		"counts":       byStatus,
		"preparing":    h.Apply.Running(uid(c)),
		"can_prepare":  len(candidates),
		"ai_enabled":   h.Apply.Writer != nil,
	})
}

func (h *ApplicationHandler) find(c *gin.Context) (*models.Application, bool) {
	id, ok := idParam(c)
	if !ok {
		return nil, false
	}
	var app models.Application
	err := h.DB.WithContext(c.Request.Context()).Preload("Job", jobSummary).
		Where("user_id = ?", uid(c)).First(&app, id).Error
	if err != nil {
		dbError(c, err)
		return nil, false
	}
	return &app, true
}

func (h *ApplicationHandler) Get(c *gin.Context) {
	if app, ok := h.find(c); ok {
		c.JSON(http.StatusOK, app)
	}
}

// Prepare starts preparing applications for the given jobs, or for every
// auto-apply job that doesn't have one yet.
func (h *ApplicationHandler) Prepare(c *gin.Context) {
	var body struct {
		JobIDs []uint `json:"job_ids"`
	}
	if c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&body); err != nil {
			badRequest(c, "invalid body")
			return
		}
	}
	if len(body.JobIDs) > 100 {
		badRequest(c, "at most 100 jobs at a time")
		return
	}
	n, err := h.Apply.Start(uid(c), body.JobIDs)
	var lim apply.LimitError
	if errors.Is(err, apply.ErrBusy) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if errors.As(err, &lim) {
		PlanLimit(c, lim.Msg)
		return
	}
	if err != nil {
		dbError(c, err)
		return
	}
	if n == 0 {
		c.JSON(http.StatusOK, gin.H{"queued": 0, "message": "No auto-apply jobs are waiting to be prepared."})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"queued": n})
}

type answerEdit struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// Update edits answers and the cover letter. Editing an approved
// application takes it back to review, so it must be approved again.
func (h *ApplicationHandler) Update(c *gin.Context) {
	app, ok := h.find(c)
	if !ok {
		return
	}
	var body struct {
		Answers     []answerEdit `json:"answers"`
		CoverLetter *string      `json:"cover_letter"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "invalid body")
		return
	}
	switch app.Status {
	case models.AppPreparing, models.AppSubmitting, models.AppSubmitted, models.AppFailed:
		c.JSON(http.StatusConflict, gin.H{"error": "this application can't be edited while it is " + app.Status})
		return
	}
	answers := []models.Answer(app.Answers)
	index := map[string]int{}
	for i, a := range answers {
		index[a.ID] = i
	}
	fields := map[string]string{}
	for _, e := range body.Answers {
		i, ok := index[e.ID]
		if !ok {
			badRequest(c, "unknown question "+e.ID)
			return
		}
		q := &answers[i]
		v := strings.TrimSpace(strings.ReplaceAll(e.Value, "\r\n", "\n"))
		switch {
		case q.Type == models.FieldFile:
			continue // files are attached at submit time
		case len(v) > 10000:
			fields[e.ID] = "keep it under 10,000 characters"
			continue
		case v != "" && !apply.ValidOption(*q, v):
			fields[e.ID] = "pick one of the options"
			continue
		}
		q.Value = v
		q.Source = models.AnswerUser
		if v == "" {
			q.Source = models.AnswerNone
		}
		q.NeedsReview = false
		q.Note = ""
	}
	if len(fields) > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "some answers need fixing", "fields": fields})
		return
	}
	if body.CoverLetter != nil {
		cl := strings.TrimSpace(strings.ReplaceAll(*body.CoverLetter, "\r\n", "\n"))
		if len(cl) > 10000 {
			badRequest(c, "the cover letter must be under 10,000 characters")
			return
		}
		app.CoverLetter = cl
	}
	for i := range answers {
		q := &answers[i]
		if apply.IsCoverLetter(*q) && q.Type == models.FieldFile {
			if app.CoverLetter != "" {
				q.Value, q.NeedsReview, q.Note = "(cover letter below)", false, ""
			} else {
				q.Value = ""
			}
		}
		// A required question left empty still needs an answer.
		if q.Required && q.Value == "" {
			q.NeedsReview = true
			if q.Note == "" {
				q.Note = "Needs an answer."
			}
		}
	}
	app.Answers = answers
	status := apply.Status(answers)
	if app.Status == models.AppNeedsYou {
		status = models.AppNeedsYou
	}
	err := h.DB.WithContext(c.Request.Context()).Model(&models.Application{}).Where("id = ? AND user_id = ?", app.ID, uid(c)).
		Updates(map[string]any{"answers": app.Answers, "cover_letter": app.CoverLetter, "status": status, "approved_at": nil}).Error
	if err != nil {
		dbError(c, err)
		return
	}
	app.Status = status
	app.ApprovedAt = nil
	c.JSON(http.StatusOK, app)
}

// Approve approves ready applications: the given ids, or all ready ones.
// This is the user's go-ahead for the browser extension to send them;
// nothing is submitted without it. Needs a complete profile. With
// "resume": "tailored", each uses the resume tailored for its job when the
// user finalized one, else the uploaded resume.
func (h *ApplicationHandler) Approve(c *gin.Context) {
	var body struct {
		IDs      []uint `json:"ids"`
		AllReady bool   `json:"all_ready"`
		Resume   string `json:"resume"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "invalid body")
		return
	}
	if !body.AllReady && len(body.IDs) == 0 {
		badRequest(c, "give ids or all_ready")
		return
	}
	// Without a resume choice, each application keeps the one it has (the
	// review page approves one at a time this way).
	keepChoice := body.Resume == ""
	if keepChoice {
		body.Resume = models.ResumeUploaded
	}
	if body.Resume != models.ResumeUploaded && body.Resume != models.ResumeTailored {
		badRequest(c, "resume must be uploaded or tailored")
		return
	}
	ctx := c.Request.Context()
	if err := h.Apply.RequireComplete(ctx, uid(c)); err != nil {
		applyError(c, err)
		return
	}
	tailored := map[uint]bool{}
	if body.Resume == models.ResumeTailored {
		var jobIDs []uint
		q := h.DB.WithContext(ctx).Model(&models.Application{}).Where("user_id = ? AND status = ?", uid(c), models.AppReady)
		if !body.AllReady {
			q = q.Where("id IN ?", body.IDs)
		}
		if err := q.Pluck("job_id", &jobIDs).Error; err != nil {
			dbError(c, err)
			return
		}
		for _, j := range jobIDs {
			tailored[j] = h.Apply.HasTailored(ctx, uid(c), j)
		}
	}
	var approved, skipped int64
	err := h.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		scope := func() *gorm.DB {
			q := tx.Model(&models.Application{}).Where("user_id = ? AND status = ?", uid(c), models.AppReady)
			if !body.AllReady {
				q = q.Where("id IN ?", body.IDs)
			}
			return q
		}
		var jobIDs []uint
		if err := scope().Pluck("job_id", &jobIDs).Error; err != nil {
			return err
		}
		for _, j := range jobIDs {
			if keepChoice {
				break
			}
			choice := models.ResumeUploaded
			if tailored[j] {
				choice = models.ResumeTailored
			}
			if err := scope().Where("job_id = ?", j).Update("resume_choice", choice).Error; err != nil {
				return err
			}
		}
		res := scope().Updates(map[string]any{"status": models.AppApproved, "approved_at": time.Now(), "auto_submit": true, "submit_note": ""})
		if res.Error != nil {
			return res.Error
		}
		approved = res.RowsAffected
		if len(jobIDs) > 0 {
			if err := tx.Model(&models.Job{}).Where("user_id = ? AND id IN ? AND status = ?", uid(c), jobIDs, "new").
				Update("status", "ready").Error; err != nil {
				return err
			}
		}
		if !body.AllReady {
			skipped = int64(len(body.IDs)) - approved
		}
		return nil
	})
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"approved": approved, "skipped": skipped})
}

// Delete discards a prepared application (the job can be prepared again).
func (h *ApplicationHandler) Delete(c *gin.Context) {
	app, ok := h.find(c)
	if !ok {
		return
	}
	if app.Status == models.AppSubmitted {
		c.JSON(http.StatusConflict, gin.H{"error": "this application was already submitted"})
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Delete(&models.Application{}, app.ID).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
