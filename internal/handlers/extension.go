package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/apply"
	"github.com/dsaxena-py/hunt_hq_backend/internal/auth"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ExtensionHandler serves the dashboard's auto apply controls and the
// browser extension, which fills in and sends approved applications.
type ExtensionHandler struct {
	DB    *gorm.DB
	Auth  *auth.Service
	Apply *apply.Service
}

// applyError maps auto apply errors to responses.
func applyError(c *gin.Context, err error) {
	var inc apply.IncompleteError
	var lim apply.LimitError
	switch {
	case errors.As(err, &lim):
		PlanLimit(c, lim.Msg)
	case errors.As(err, &inc):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "completion": inc.Completion})
	case errors.Is(err, apply.ErrNotSupported), errors.Is(err, apply.ErrNoTailored),
		errors.Is(err, apply.ErrAlreadySubmitted), errors.Is(err, apply.ErrNotStarted), errors.Is(err, apply.ErrBusy):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	default:
		dbError(c, err)
	}
}

// --- Dashboard (session token) ---

// Status reports whether an extension is connected. GET /extension
func (h *ExtensionHandler) Status(c *gin.Context) {
	last, err := h.Auth.ExtensionStatus(c.Request.Context(), uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"connected": last != nil, "last_used_at": last})
}

// Connect creates a token for the extension, replacing any earlier one.
// The dashboard hands it to the extension in the browser. POST /extension/token
func (h *ExtensionHandler) Connect(c *gin.Context) {
	token, err := h.Auth.ConnectExtension(c.Request.Context(), uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"token": token})
}

// Disconnect revokes the extension's token. DELETE /extension/token
func (h *ExtensionHandler) Disconnect(c *gin.Context) {
	if err := h.Auth.DisconnectExtension(c.Request.Context(), uid(c)); err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// JobOptions is what the job page needs to offer auto apply.
// GET /jobs/:id/auto-apply
func (h *ExtensionHandler) JobOptions(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	var job models.Job
	if err := h.DB.WithContext(ctx).Where("user_id = ?", uid(c)).First(&job, id).Error; err != nil {
		dbError(c, err)
		return
	}
	completion, err := h.Apply.Completion(ctx, uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	last, err := h.Auth.ExtensionStatus(ctx, uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	var app *models.Application
	var a models.Application
	if err := h.DB.WithContext(ctx).Omit("answers").Where("user_id = ? AND job_id = ?", uid(c), id).First(&a).Error; err == nil {
		app = &a
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		dbError(c, err)
		return
	}
	resumeName := ""
	var r models.Resume
	if err := h.DB.WithContext(ctx).Select("file_name").Where("user_id = ?", uid(c)).First(&r).Error; err == nil {
		resumeName = r.FileName
	}
	c.JSON(http.StatusOK, gin.H{
		"supported":           job.ApplyRoute == "auto" && apply.Supported(job.ApplyATS),
		"ats":                 job.ApplyATS,
		"completion":          completion,
		"extension_connected": last != nil,
		"can_apply":           plans.Of(*currentUser(c), time.Now()).Limits.Applications > 0,
		"has_tailored":        h.Apply.HasTailored(ctx, uid(c), id),
		"resume_file_name":    resumeName,
		"application":         app,
	})
}

// AutoApply approves applying to a job through the extension with the
// chosen resume. POST /jobs/:id/auto-apply {"resume": "uploaded" | "tailored"}
func (h *ExtensionHandler) AutoApply(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var body struct {
		Resume string `json:"resume"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "invalid body")
		return
	}
	app, err := h.Apply.AutoApply(c.Request.Context(), uid(c), id, body.Resume)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			dbError(c, err)
			return
		}
		if errors.Is(err, apply.ErrBadChoice) {
			badRequest(c, err.Error())
			return
		}
		applyError(c, err)
		return
	}
	c.JSON(http.StatusOK, app)
}

// --- Extension (extension token) ---

// Session tells the extension whose account it is connected to.
// GET /ext/session
func (h *ExtensionHandler) Session(c *gin.Context) {
	user := currentUser(c)
	var p models.Profile
	h.DB.WithContext(c.Request.Context()).Where("user_id = ?", user.ID).Limit(1).Find(&p)
	c.JSON(http.StatusOK, gin.H{"email": user.Email, "first_name": p.FirstName})
}

type queueItem struct {
	ID        uint   `json:"id"`
	JobID     uint   `json:"job_id"`
	Title     string `json:"title"`
	Company   string `json:"company"`
	ATS       string `json:"ats"`
	ApplyLink string `json:"apply_link"`
}

func toQueueItem(a models.Application) queueItem {
	q := queueItem{ID: a.ID, JobID: a.JobID, ATS: a.ATS, ApplyLink: a.ApplyLink}
	if a.Job != nil {
		q.Title, q.Company = a.Job.Title, a.Job.Company
	}
	return q
}

// Queue lists approved applications waiting to be sent. GET /ext/queue
func (h *ExtensionHandler) Queue(c *gin.Context) {
	ctx := c.Request.Context()
	if p := plans.Of(*currentUser(c), time.Now()); p.Limits.Applications == 0 {
		// Approved applications wait until the user is on a plan that sends them.
		c.JSON(http.StatusOK, gin.H{"applications": []queueItem{}, "blocked": p.ApplicationsMessage()})
		return
	}
	if err := h.Apply.RequireComplete(ctx, uid(c)); err != nil {
		// Nothing is sent until the profile is complete.
		c.JSON(http.StatusOK, gin.H{"applications": []queueItem{}, "blocked": err.Error()})
		return
	}
	apps, err := h.Apply.Queue(ctx, uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	items := make([]queueItem, len(apps))
	for i, a := range apps {
		items[i] = toQueueItem(a)
	}
	c.JSON(http.StatusOK, gin.H{"applications": items})
}

// Start claims an application: the extension is opening its form.
// POST /ext/applications/:id/start
func (h *ExtensionHandler) Start(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if err := h.Apply.RequireComplete(ctx, uid(c)); err != nil {
		applyError(c, err)
		return
	}
	app, err := h.Apply.Claim(ctx, uid(c), id)
	if err != nil {
		applyError(c, err)
		return
	}
	c.JSON(http.StatusOK, toQueueItem(*app))
}

// sending loads an application the extension is working on.
func (h *ExtensionHandler) sending(c *gin.Context) (*models.Application, bool) {
	id, ok := idParam(c)
	if !ok {
		return nil, false
	}
	var app models.Application
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&app, id).Error; err != nil {
		dbError(c, err)
		return nil, false
	}
	if app.Status != models.AppSubmitting && app.Status != models.AppNeedsYou {
		applyError(c, apply.ErrNotStarted)
		return nil, false
	}
	return &app, true
}

// Resolve answers the fields the extension found on the form.
// POST /ext/applications/:id/resolve {"fields": [...]}
func (h *ExtensionHandler) Resolve(c *gin.Context) {
	app, ok := h.sending(c)
	if !ok {
		return
	}
	var body struct {
		Fields []apply.PageField `json:"fields"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "invalid body")
		return
	}
	values, err := h.Apply.Resolve(c.Request.Context(), app, body.Fields)
	if err != nil {
		c.Error(err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "couldn't work out the answers: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"values": values})
}

// Resume downloads the resume to attach. GET /ext/applications/:id/resume
func (h *ExtensionHandler) Resume(c *gin.Context) {
	app, ok := h.sending(c)
	if !ok {
		return
	}
	data, name, ctype, err := h.Apply.ResumeFile(c.Request.Context(), app)
	if err != nil {
		dbError(c, err)
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", safeFileName(name)))
	c.Data(http.StatusOK, ctype, data)
}

// CoverLetter downloads the cover letter as a PDF.
// GET /ext/applications/:id/cover-letter
func (h *ExtensionHandler) CoverLetter(c *gin.Context) {
	app, ok := h.sending(c)
	if !ok {
		return
	}
	data, name, err := h.Apply.CoverLetterFile(c.Request.Context(), app)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", safeFileName(name)))
	c.Data(http.StatusOK, "application/pdf", data)
}

// Report records the outcome. POST /ext/applications/:id/status
// {"status": "submitted" | "needs_you", "message": "..."}
func (h *ExtensionHandler) Report(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var body struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "invalid body")
		return
	}
	if body.Status != models.AppSubmitted && body.Status != models.AppNeedsYou {
		badRequest(c, "status must be submitted or needs_you")
		return
	}
	if err := h.Apply.Report(c.Request.Context(), uid(c), id, body.Status, body.Message); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			dbError(c, err)
			return
		}
		applyError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": body.Status, "at": time.Now()})
}

func safeFileName(name string) string {
	out := unsafeFileChars.ReplaceAllString(name, "")
	if out == "" {
		return "file.pdf"
	}
	return out
}
