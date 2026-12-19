package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume/pick"
	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// ResumeReviewHandler serves the resume check on a job page.
type ResumeReviewHandler struct {
	DB     *gorm.DB
	Resume *resume.Service
}

type resumeInfo struct {
	// ID and Name tell which of the user's resumes this job uses.
	ID          uint   `json:"id"`
	Name        string `json:"name"`
	FileName    string `json:"file_name"`
	ParseStatus string `json:"parse_status"`
	ParseError  string `json:"parse_error,omitempty"`
}

type reviewResponse struct {
	AIEnabled bool                 `json:"ai_enabled"`
	Resume    *resumeInfo          `json:"resume"` // nil without a resume
	Review    *models.ResumeReview `json:"review"` // nil until the first check
	Running   bool                 `json:"running"`
	// Outdated means the resume was replaced after this check.
	Outdated bool `json:"outdated"`
	// Original is the resume as read; Tailored has the selected changes
	// applied (when the check is ready).
	Original *models.ResumeDoc `json:"original,omitempty"`
	Tailored *models.ResumeDoc `json:"tailored,omitempty"`
}

// load gathers the job's review and the user's resume. It writes an error
// response and returns false when the job doesn't exist.
func (h *ResumeReviewHandler) load(c *gin.Context) (*models.Resume, *models.ResumeReview, uint, bool) {
	id, ok := idParam(c)
	if !ok {
		return nil, nil, 0, false
	}
	db := h.DB.WithContext(c.Request.Context())
	var n int64
	if err := db.Model(&models.Job{}).Where("user_id = ? AND id = ?", uid(c), id).Count(&n).Error; err != nil {
		dbError(c, err)
		return nil, nil, 0, false
	}
	if n == 0 {
		dbError(c, gorm.ErrRecordNotFound)
		return nil, nil, 0, false
	}
	r, err := pick.ForJob(c.Request.Context(), h.DB, uid(c), id)
	if errors.Is(err, pick.ErrNone) {
		r, err = nil, nil
	}
	if err != nil {
		dbError(c, err)
		return nil, nil, 0, false
	}
	var rev *models.ResumeReview
	var rv models.ResumeReview
	if err := db.Where("user_id = ? AND job_id = ?", uid(c), id).First(&rv).Error; err == nil {
		rev = &rv
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		dbError(c, err)
		return nil, nil, 0, false
	}
	return r, rev, id, true
}

func (h *ResumeReviewHandler) respond(c *gin.Context, status int, r *models.Resume, rev *models.ResumeReview, jobID uint) {
	out := reviewResponse{AIEnabled: h.Resume.Enabled(), Review: rev, Running: h.Resume.Reviewing(uid(c), jobID)}
	if r != nil {
		out.Resume = &resumeInfo{ID: r.ID, Name: r.Name, FileName: r.FileName, ParseStatus: r.ParseStatus, ParseError: r.ParseError}
		if r.ParseStatus == models.ResumeParsed {
			d := r.Parsed.Data()
			out.Original = &d
		}
		if rev != nil {
			out.Outdated = !rev.ResumeVersion.Equal(r.CreatedAt)
			if rev.Status == models.ReviewReady && r.ParseStatus == models.ResumeParsed {
				t := resume.Tailor(r.Parsed.Data(), rev.Analysis.Data(), rev.Selection.Data())
				out.Tailored = &t
			}
		}
	}
	// A check that died with the server would stay "analyzing" forever.
	if rev != nil && rev.Status == models.ReviewAnalyzing && !out.Running {
		rev.Status = models.ReviewFailed
		rev.Error = "the check was interrupted; run it again"
	}
	c.JSON(status, out)
}

// Get returns the resume check for a job. GET /jobs/:id/resume-review
func (h *ResumeReviewHandler) Get(c *gin.Context) {
	r, rev, id, ok := h.load(c)
	if !ok {
		return
	}
	h.respond(c, http.StatusOK, r, rev, id)
}

// Start (re)checks the resume against the job. POST /jobs/:id/resume-review
func (h *ResumeReviewHandler) Start(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	_, err := h.Resume.StartReview(c.Request.Context(), uid(c), id)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		dbError(c, err)
		return
	case errors.Is(err, resume.ErrNoAI), errors.Is(err, resume.ErrNoResume), errors.Is(err, resume.ErrResumeNotReady),
		errors.Is(err, resume.ErrResumeFailed), errors.Is(err, resume.ErrBusy):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	case err != nil:
		dbError(c, err)
		return
	}
	r, rev, id, ok := h.load(c)
	if !ok {
		return
	}
	h.respond(c, http.StatusAccepted, r, rev, id)
}

// Select saves which changes to apply. PUT /jobs/:id/resume-review/selection
func (h *ResumeReviewHandler) Select(c *gin.Context) {
	var req models.ReviewSelection
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request")
		return
	}
	r, rev, id, ok := h.load(c)
	if !ok {
		return
	}
	if rev == nil || rev.Status != models.ReviewReady {
		c.JSON(http.StatusConflict, gin.H{"error": "check your resume against this job first"})
		return
	}
	if r == nil || r.ParseStatus != models.ResumeParsed {
		c.JSON(http.StatusConflict, gin.H{"error": "your resume hasn't been read yet"})
		return
	}
	sel, msg := resume.CleanSelection(req, rev.Analysis.Data(), r.Parsed.Data())
	if msg != "" {
		badRequest(c, msg)
		return
	}
	rev.Selection = datatypes.NewJSONType(sel)
	if err := h.DB.WithContext(c.Request.Context()).Model(rev).Update("selection", rev.Selection).Error; err != nil {
		dbError(c, err)
		return
	}
	h.respond(c, http.StatusOK, r, rev, id)
}

var unsafeFileChars = regexp.MustCompile(`[^A-Za-z0-9 ._-]+`)

// PDF downloads the resume tailored for this job (or the resume as read,
// before any changes are chosen). GET /jobs/:id/resume.pdf
func (h *ResumeReviewHandler) PDF(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var job models.Job
	if err := db.Select("id", "company").Where("user_id = ?", uid(c)).First(&job, id).Error; err != nil {
		dbError(c, err)
		return
	}
	r, err := pick.ForJob(c.Request.Context(), h.DB, uid(c), id)
	if errors.Is(err, pick.ErrNone) {
		err = gorm.ErrRecordNotFound
	}
	if err != nil {
		dbError(c, err)
		return
	}
	if r.ParseStatus != models.ResumeParsed {
		c.JSON(http.StatusConflict, gin.H{"error": resume.ErrResumeNotReady.Error()})
		return
	}
	doc := r.Parsed.Data()
	var rev models.ResumeReview
	if err := db.Where("user_id = ? AND job_id = ? AND status = ?", uid(c), id, models.ReviewReady).First(&rev).Error; err == nil {
		doc = resume.Tailor(doc, rev.Analysis.Data(), rev.Selection.Data())
	}
	pdf, err := resume.PDF(doc)
	if err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "couldn't build the PDF"})
		return
	}
	name := strings.TrimSpace(unsafeFileChars.ReplaceAllString(fmt.Sprintf("%s - %s resume", doc.Name, job.Company), ""))
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", strings.TrimPrefix(name, "- ")+".pdf"))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "application/pdf", pdf)
}
