package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/followup"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// FollowUpHandler serves follow-up reminders and drafts, and the answers to
// the "did they reply?" email.
type FollowUpHandler struct {
	DB *gorm.DB
}

type followUpItem struct {
	Job   models.Job     `json:"job"`
	Draft followup.Draft `json:"draft"`
}

func (h *FollowUpHandler) profile(c *gin.Context) (models.Profile, error) {
	var p models.Profile
	err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Limit(1).Find(&p).Error
	return p, err
}

// Due lists applications where a follow-up is due, with drafts.
// GET /followups
func (h *FollowUpHandler) Due(c *gin.Context) {
	jobs, err := followup.Due(c.Request.Context(), h.DB, uid(c), time.Now())
	if err != nil {
		dbError(c, err)
		return
	}
	p, err := h.profile(c)
	if err != nil {
		dbError(c, err)
		return
	}
	out := make([]followUpItem, len(jobs))
	for i, j := range jobs {
		out[i] = followUpItem{Job: j, Draft: followup.Write(j, p)}
	}
	c.JSON(http.StatusOK, gin.H{"followups": out})
}

func (h *FollowUpHandler) job(c *gin.Context) (*models.Job, bool) {
	id, ok := idParam(c)
	if !ok {
		return nil, false
	}
	var j models.Job
	if err := h.DB.WithContext(c.Request.Context()).Omit("description", "highlights").Where("user_id = ?", uid(c)).First(&j, id).Error; err != nil {
		dbError(c, err)
		return nil, false
	}
	return &j, true
}

// Get is the follow-up for one job: whether one is due, when the next is,
// and a draft. GET /jobs/:id/follow-up
func (h *FollowUpHandler) Get(c *gin.Context) {
	j, ok := h.job(c)
	if !ok {
		return
	}
	out := gin.H{"due": followup.IsDue(*j, time.Now()), "next_due": followup.NextDue(*j),
		"follow_ups": j.FollowUps, "followed_up_at": j.FollowedUpAt, "max": followup.MaxFollowUps}
	if j.Status == models.JobStatusApplied && j.Outcome == "" {
		p, err := h.profile(c)
		if err != nil {
			dbError(c, err)
			return
		}
		out["draft"] = followup.Write(*j, p)
	}
	c.JSON(http.StatusOK, out)
}

// Sent records that the user sent a follow-up. POST /jobs/:id/follow-up
func (h *FollowUpHandler) Sent(c *gin.Context) {
	j, ok := h.job(c)
	if !ok {
		return
	}
	if j.Status != models.JobStatusApplied {
		c.JSON(http.StatusConflict, gin.H{"error": "Mark the job applied first."})
		return
	}
	err := h.DB.WithContext(c.Request.Context()).Model(&models.Job{}).Where("id = ?", j.ID).
		Updates(map[string]any{"follow_ups": gorm.Expr("follow_ups + 1"), "followed_up_at": time.Now()}).Error
	if err != nil {
		dbError(c, err)
		return
	}
	h.Get(c)
}

// replyLink reads and checks an answer link's user, job and token.
func (h *FollowUpHandler) replyLink(c *gin.Context, u, j, t string) (*models.Job, bool) {
	userID, err1 := strconv.ParseUint(u, 10, 64)
	jobID, err2 := strconv.ParseUint(j, 10, 64)
	if err1 != nil || err2 != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": replyLinkInvalid})
		return nil, false
	}
	job, err := followup.Verify(c.Request.Context(), h.DB, uint(userID), uint(jobID), t)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": replyLinkInvalid})
		return nil, false
	}
	if err != nil {
		dbError(c, err)
		return nil, false
	}
	return job, true
}

const replyLinkInvalid = "This link isn't valid anymore. Update the job on your pipeline in Hunt HQ instead."

func replyView(j *models.Job) gin.H {
	return gin.H{"title": j.Title, "company": j.Company, "outcome": j.Outcome, "no_reply_at": j.NoReplyAt, "applied_at": j.AppliedAt}
}

// ReplyInfo shows what an answer link is about, without a session.
// GET /email/reply?u=&j=&t=
func (h *FollowUpHandler) ReplyInfo(c *gin.Context) {
	j, ok := h.replyLink(c, c.Query("u"), c.Query("j"), c.Query("t"))
	if !ok {
		return
	}
	c.JSON(http.StatusOK, replyView(j))
}

// Reply saves an answer from the check-in email, without a session.
// POST /email/reply {"u", "j", "t", "answer"}
func (h *FollowUpHandler) Reply(c *gin.Context) {
	var req struct {
		U      string `json:"u"`
		J      string `json:"j"`
		T      string `json:"t"`
		Answer string `json:"answer"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || !followup.ValidAnswer(req.Answer) {
		badRequest(c, "answer must be one of: replied, interview, offer, rejected, no_reply")
		return
	}
	j, ok := h.replyLink(c, req.U, req.J, req.T)
	if !ok {
		return
	}
	if err := followup.Record(c.Request.Context(), h.DB, j, req.Answer, time.Now()); err != nil {
		dbError(c, err)
		return
	}
	j, ok = h.replyLink(c, req.U, req.J, req.T)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, replyView(j))
}
