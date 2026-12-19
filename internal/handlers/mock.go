package handlers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/interview"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// MockHandler serves mock interviews.
type MockHandler struct {
	DB   *gorm.DB
	Mock *interview.MockService
}

// List returns a job's mock interviews, newest first. GET /jobs/:id/mock-interviews
func (h *MockHandler) List(c *gin.Context) {
	ih := InterviewHandler{DB: h.DB}
	id, ok := ih.jobID(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	out := []models.MockInterview{}
	if err := h.DB.WithContext(ctx).Where("user_id = ? AND job_id = ?", uid(c), id).Order("id DESC").Limit(10).Find(&out).Error; err != nil {
		dbError(c, err)
		return
	}
	for i := range out {
		if err := h.Mock.Fresh(ctx, &out[i]); err != nil {
			dbError(c, err)
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"ai_enabled": h.Mock.Enabled(), "sessions": out})
}

// Start begins a mock interview. POST /jobs/:id/mock-interviews
func (h *MockHandler) Start(c *gin.Context) {
	ih := InterviewHandler{DB: h.DB}
	id, ok := ih.jobID(c)
	if !ok {
		return
	}
	m, err := h.Mock.Start(c.Request.Context(), uid(c), id)
	if errors.Is(err, interview.ErrNoAI) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Mock interviews need ANTHROPIC_API_KEY on the server."})
		return
	}
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, m)
}

func (h *MockHandler) load(c *gin.Context) (*models.MockInterview, bool) {
	id, ok := idParam(c)
	if !ok {
		return nil, false
	}
	var m models.MockInterview
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&m, id).Error; err != nil {
		dbError(c, err)
		return nil, false
	}
	if err := h.Mock.Fresh(c.Request.Context(), &m); err != nil {
		dbError(c, err)
		return nil, false
	}
	return &m, true
}

// Get returns one mock interview. GET /mock-interviews/:id
func (h *MockHandler) Get(c *gin.Context) {
	if m, ok := h.load(c); ok {
		c.JSON(http.StatusOK, m)
	}
}

// Answer answers (or skips) the current question. POST /mock-interviews/:id/answer
func (h *MockHandler) Answer(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var req struct {
		Index  int    `json:"index"`
		Answer string `json:"answer"`
		Skip   bool   `json:"skip"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request body")
		return
	}
	m, err := h.Mock.Answer(c.Request.Context(), uid(c), id, req.Index, req.Answer, req.Skip)
	switch {
	case err == nil:
		c.JSON(http.StatusAccepted, m)
	case errors.Is(err, interview.ErrEmptyAnswer), errors.Is(err, interview.ErrLongAnswer):
		badRequest(c, err.Error())
	case errors.Is(err, interview.ErrMockDone), errors.Is(err, interview.ErrNotYourTurn), errors.Is(err, interview.ErrMockNotReady):
		c.JSON(http.StatusConflict, gin.H{"error": capitalize(err.Error())})
	case errors.Is(err, interview.ErrNoAI):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Mock interviews need ANTHROPIC_API_KEY on the server."})
	default:
		dbError(c, err)
	}
}

// Delete removes a mock interview. DELETE /mock-interviews/:id
func (h *MockHandler) Delete(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	res := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Delete(&models.MockInterview{}, id)
	if res.Error != nil {
		dbError(c, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		dbError(c, gorm.ErrRecordNotFound)
		return
	}
	c.Status(http.StatusNoContent)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
