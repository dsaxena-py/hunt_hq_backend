package handlers

import (
	"net/http"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ingest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type FetchHandler struct {
	DB      *gorm.DB
	Service *ingest.Service
}

// List returns recent fetch runs, newest first.
func (h *FetchHandler) List(c *gin.Context) {
	var runs []models.FetchRun
	err := h.DB.WithContext(c.Request.Context()).
		Where("user_id = ?", uid(c)).Order("id DESC").Limit(queryInt(c, "limit", 20, 100)).Find(&runs).Error
	if err != nil {
		dbError(c, err)
		return
	}
	out := gin.H{"fetch_runs": runs}
	if h.Service != nil && h.Service.NextRun != nil {
		if t := h.Service.NextRun(); !t.IsZero() {
			out["next_run_at"] = t
		}
	}
	c.JSON(http.StatusOK, out)
}

func (h *FetchHandler) Get(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var run models.FetchRun
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&run, id).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, run)
}
