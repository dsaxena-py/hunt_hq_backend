package handlers

import (
	"errors"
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

// Start begins a fetch across all sources in the background.
func (h *FetchHandler) Start(c *gin.Context) {
	run, err := h.Service.StartRun(uid(c), "manual")
	if errors.Is(err, ingest.ErrRunInProgress) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, run)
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
	c.JSON(http.StatusOK, gin.H{"fetch_runs": runs})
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
