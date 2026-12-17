package handlers

import (
	"net/http"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/report"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type ReportHandler struct {
	DB *gorm.DB
	// Loc is the time zone weeks and days are counted in (FETCH_TIMEZONE).
	Loc *time.Location
}

// Get returns the report for the 7 days ending today, or weeks_ago weeks before.
func (h *ReportHandler) Get(c *gin.Context) {
	r, err := report.Compute(c.Request.Context(), h.DB, uid(c), h.Loc, queryInt(c, "weeks_ago", 0, 104), time.Now())
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"report": r, "time_zone": h.Loc.String()})
}
