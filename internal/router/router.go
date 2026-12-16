package router

import (
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/ingest"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Deps struct {
	DB       *gorm.DB
	Ingest   *ingest.Service
	APIToken string
}

func New(d Deps) *gin.Engine {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())

	health := &handlers.HealthHandler{DB: d.DB}
	r.GET("/health", health.Health)

	api := r.Group("/api/v1")
	if d.APIToken != "" {
		api.Use(requireToken(d.APIToken))
	}

	jobs := &handlers.JobsHandler{DB: d.DB}
	api.GET("/jobs", jobs.List)
	api.GET("/jobs/:id", jobs.Get)
	api.PATCH("/jobs/:id", jobs.Update)

	src := &handlers.SourcesHandler{DB: d.DB}
	api.GET("/search-queries", src.ListSearchQueries)
	api.POST("/search-queries", src.CreateSearchQuery)
	api.PATCH("/search-queries/:id", src.UpdateSearchQuery)
	api.DELETE("/search-queries/:id", src.DeleteSearchQuery)
	api.GET("/workday-companies", src.ListWorkdayCompanies)
	api.POST("/workday-companies", src.CreateWorkdayCompany)
	api.PATCH("/workday-companies/:id", src.UpdateWorkdayCompany)
	api.DELETE("/workday-companies/:id", src.DeleteWorkdayCompany)

	fetch := &handlers.FetchHandler{DB: d.DB, Service: d.Ingest}
	api.POST("/fetch-runs", fetch.Start)
	api.GET("/fetch-runs", fetch.List)
	api.GET("/fetch-runs/:id", fetch.Get)

	return r
}
