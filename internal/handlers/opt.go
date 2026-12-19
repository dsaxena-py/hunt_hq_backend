package handlers

import (
	"errors"
	"net/http"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/digest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/opt"
	"github.com/dsaxena-py/hunt_hq_backend/internal/region"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OPTHandler serves the OPT unemployment-day counter.
type OPTHandler struct {
	DB *gorm.DB
	// Now is the clock (tests set it).
	Now func() time.Time
}

func (h *OPTHandler) today() time.Time {
	now := time.Now
	if h.Now != nil {
		now = h.Now
	}
	// OPT is a US status: count in US Eastern time.
	return now().In(digest.Zone(region.US))
}

func (h *OPTHandler) respond(c *gin.Context, p *models.OPTPlan) {
	if p == nil {
		c.JSON(http.StatusOK, gin.H{"plan": nil, "result": nil})
		return
	}
	r := opt.Count(*p, h.today())
	c.JSON(http.StatusOK, gin.H{"plan": p, "result": r})
}

// Get returns the user's OPT details and their count. GET /opt
func (h *OPTHandler) Get(c *gin.Context) {
	var p models.OPTPlan
	err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		h.respond(c, nil)
		return
	}
	if err != nil {
		dbError(c, err)
		return
	}
	h.respond(c, &p)
}

// Save replaces the user's OPT details. PUT /opt
func (h *OPTHandler) Save(c *gin.Context) {
	var req struct {
		Kind      string          `json:"kind"`
		StartDate string          `json:"start_date"`
		EndDate   string          `json:"end_date"`
		Jobs      []models.OPTJob `json:"jobs"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request body")
		return
	}
	p := models.OPTPlan{UserID: uid(c), Kind: req.Kind, StartDate: req.StartDate, EndDate: req.EndDate, Jobs: req.Jobs}
	if p.Jobs == nil {
		p.Jobs = []models.OPTJob{}
	}
	if err := opt.Validate(&p); err != nil {
		badRequest(c, err.Error())
		return
	}
	err := h.DB.WithContext(c.Request.Context()).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"updated_at", "kind", "start_date", "end_date", "jobs"}),
	}).Create(&p).Error
	if err != nil {
		dbError(c, err)
		return
	}
	h.respond(c, &p)
}

// Delete forgets the user's OPT details. DELETE /opt
func (h *OPTHandler) Delete(c *gin.Context) {
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Delete(&models.OPTPlan{}).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
