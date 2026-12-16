package router

import (
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func New(db *gorm.DB) *gin.Engine {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())

	health := &handlers.HealthHandler{DB: db}
	r.GET("/health", health.Health)

	_ = r.Group("/api/v1") // register API routes here

	return r
}
