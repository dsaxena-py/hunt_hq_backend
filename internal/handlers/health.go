package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type HealthHandler struct {
	DB *gorm.DB
}

// Health reports service status and whether Postgres is reachable.
func (h *HealthHandler) Health(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()

	dbStatus := "up"
	sqlDB, err := h.DB.DB()
	if err == nil {
		err = sqlDB.PingContext(ctx)
	}
	if err != nil {
		dbStatus = "down"
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "degraded", "database": dbStatus})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "database": dbStatus})
}
