package handlers

import (
	"net/http"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type JobsHandler struct {
	DB *gorm.DB
}

var validStatuses = map[string]bool{
	models.JobStatusNew: true, models.JobStatusReady: true,
	models.JobStatusApplied: true, models.JobStatusSkipped: true,
}

// List returns jobs, newest first.
// Filters: status, route (auto|manual), work_site, ats, q (title/company search).
// Paging: limit (default 50, max 200), offset.
func (h *JobsHandler) List(c *gin.Context) {
	q := h.DB.WithContext(c.Request.Context()).Model(&models.Job{}).Where("user_id = ?", uid(c))
	if s := c.Query("status"); s != "" {
		q = q.Where("status = ?", s)
	}
	if r := c.Query("route"); r != "" {
		q = q.Where("apply_route = ?", r)
	}
	if w := c.Query("work_site"); w != "" {
		q = q.Where("work_site = ?", w)
	}
	if a := c.Query("ats"); a != "" {
		q = q.Where("apply_ats = ?", a)
	}
	if text := c.Query("q"); text != "" {
		like := "%" + text + "%"
		q = q.Where("title ILIKE ? OR company ILIKE ?", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		dbError(c, err)
		return
	}
	var jobs []models.Job
	err := q.Omit("description").
		Order("posted_at DESC NULLS LAST, id DESC").
		Limit(queryInt(c, "limit", 50, 200)).
		Offset(queryInt(c, "offset", 0, 1<<30)).
		Find(&jobs).Error
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"jobs": jobs, "total": total})
}

func (h *JobsHandler) Get(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var job models.Job
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&job, id).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, job)
}

type updateJobRequest struct {
	Status *string `json:"status"`
}

func (h *JobsHandler) Update(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var req updateJobRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err.Error())
		return
	}
	if req.Status == nil || !validStatuses[*req.Status] {
		badRequest(c, "status must be one of: new, ready, applied, skipped")
		return
	}
	var job models.Job
	db := h.DB.WithContext(c.Request.Context())
	if err := db.Where("user_id = ?", uid(c)).First(&job, id).Error; err != nil {
		dbError(c, err)
		return
	}
	if err := db.Model(&job).Update("status", *req.Status).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, job)
}
