package handlers

import (
	"errors"
	"net/http"

	"github.com/dsaxena-py/hunt_hq_backend/internal/interview"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type InterviewHandler struct {
	DB        *gorm.DB
	Interview *interview.Service
}

type prepResponse struct {
	AIEnabled bool                  `json:"ai_enabled"`
	Prep      *models.InterviewPrep `json:"prep"` // nil until it's first written
	Running   bool                  `json:"running"`
}

func (h *InterviewHandler) respond(c *gin.Context, status int, jobID uint) {
	out := prepResponse{AIEnabled: h.Interview.Enabled(), Running: h.Interview.Running(uid(c), jobID)}
	var p models.InterviewPrep
	err := h.DB.WithContext(c.Request.Context()).Where("user_id = ? AND job_id = ?", uid(c), jobID).First(&p).Error
	switch {
	case err == nil:
		out.Prep = &p
	case !errors.Is(err, gorm.ErrRecordNotFound):
		dbError(c, err)
		return
	}
	c.JSON(status, out)
}

func (h *InterviewHandler) jobID(c *gin.Context) (uint, bool) {
	id, ok := idParam(c)
	if !ok {
		return 0, false
	}
	var n int64
	if err := h.DB.WithContext(c.Request.Context()).Model(&models.Job{}).Where("user_id = ? AND id = ?", uid(c), id).Count(&n).Error; err != nil {
		dbError(c, err)
		return 0, false
	}
	if n == 0 {
		dbError(c, gorm.ErrRecordNotFound)
		return 0, false
	}
	return id, true
}

func (h *InterviewHandler) Get(c *gin.Context) {
	if id, ok := h.jobID(c); ok {
		h.respond(c, http.StatusOK, id)
	}
}

// Start writes (or rewrites) the interview prep in the background.
func (h *InterviewHandler) Start(c *gin.Context) {
	id, ok := h.jobID(c)
	if !ok {
		return
	}
	if _, err := h.Interview.Start(c.Request.Context(), uid(c), id); err != nil {
		switch {
		case errors.Is(err, interview.ErrNoAI):
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		case errors.Is(err, interview.ErrBusy):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		default:
			dbError(c, err)
		}
		return
	}
	h.respond(c, http.StatusAccepted, id)
}
