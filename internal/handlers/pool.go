package handlers

import (
	"net/http"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ingest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// PoolHandler reports JSearch spend and the shared job pool, for admins.
type PoolHandler struct {
	DB     *gorm.DB
	Ingest *ingest.Service
}

// Get answers GET /admin/jsearch.
func (h *PoolHandler) Get(c *gin.Context) {
	db := h.DB.WithContext(c.Request.Context())
	var days []models.JSearchUsage
	if err := db.Order("day DESC").Limit(31).Find(&days).Error; err != nil {
		dbError(c, err)
		return
	}
	var byCountry []struct {
		Country string `json:"country"`
		N       int64  `json:"postings"`
	}
	if err := db.Model(&models.Posting{}).Select("upper(country) AS country, count(*) AS n").
		Group("upper(country)").Order("n DESC").Scan(&byCountry).Error; err != nil {
		dbError(c, err)
		return
	}
	var queries []models.PoolQuery
	if err := db.Order("users DESC, requests DESC").Limit(100).Find(&queries).Error; err != nil {
		dbError(c, err)
		return
	}
	var month int
	now := time.Now()
	if h.Ingest != nil && h.Ingest.Loc != nil {
		now = now.In(h.Ingest.Loc)
	}
	for _, d := range days {
		if len(d.Day) >= 7 && d.Day[:7] == now.Format("2006-01") {
			month += d.Requests
		}
	}
	out := gin.H{
		"month_requests": month, "days": days, "postings_by_country": byCountry, "searches": queries,
	}
	if h.Ingest != nil {
		out["budget"] = h.Ingest.Budget
		if h.Ingest.NextRun != nil {
			out["next_run_at"] = h.Ingest.NextRun()
		}
	}
	c.JSON(http.StatusOK, out)
}
