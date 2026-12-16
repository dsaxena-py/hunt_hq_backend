package handlers

import (
	"net/http"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/workday"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type SourcesHandler struct {
	DB *gorm.DB
}

var validDatePosted = map[string]bool{"all": true, "today": true, "3days": true, "week": true, "month": true}

type searchQueryRequest struct {
	Query           *string `json:"query"`
	Country         *string `json:"country"`
	DatePosted      *string `json:"date_posted"`
	RemoteOnly      *bool   `json:"remote_only"`
	EmploymentTypes *string `json:"employment_types"`
	JobRequirements *string `json:"job_requirements"`
	NumPages        *int    `json:"num_pages"`
	Enabled         *bool   `json:"enabled"`
}

func (r searchQueryRequest) apply(q *models.SearchQuery) string {
	if r.Query != nil {
		q.Query = strings.TrimSpace(*r.Query)
	}
	if r.Country != nil {
		q.Country = strings.ToLower(strings.TrimSpace(*r.Country))
	}
	if r.DatePosted != nil {
		q.DatePosted = *r.DatePosted
	}
	if r.RemoteOnly != nil {
		q.RemoteOnly = *r.RemoteOnly
	}
	if r.EmploymentTypes != nil {
		q.EmploymentTypes = strings.ToUpper(strings.ReplaceAll(*r.EmploymentTypes, " ", ""))
	}
	if r.JobRequirements != nil {
		q.JobRequirements = strings.ReplaceAll(*r.JobRequirements, " ", "")
	}
	if r.NumPages != nil {
		q.NumPages = *r.NumPages
	}
	if r.Enabled != nil {
		q.Enabled = *r.Enabled
	}
	switch {
	case q.Query == "":
		return "query is required, e.g. \"growth engineer in new york\""
	case len(q.Country) != 2:
		return "country must be a 2-letter code, e.g. us"
	case !validDatePosted[q.DatePosted]:
		return "date_posted must be one of: all, today, 3days, week, month"
	case q.NumPages < 1 || q.NumPages > 20:
		return "num_pages must be between 1 and 20 (each page costs one JSearch credit)"
	}
	return ""
}

func (h *SourcesHandler) ListSearchQueries(c *gin.Context) {
	var out []models.SearchQuery
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Order("id").Find(&out).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"search_queries": out})
}

func (h *SourcesHandler) CreateSearchQuery(c *gin.Context) {
	var req searchQueryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err.Error())
		return
	}
	q := models.SearchQuery{UserID: uid(c), Country: "us", DatePosted: "3days", NumPages: 1, Enabled: true}
	if msg := req.apply(&q); msg != "" {
		badRequest(c, msg)
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Create(&q).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, q)
}

func (h *SourcesHandler) UpdateSearchQuery(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var req searchQueryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err.Error())
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var q models.SearchQuery
	if err := db.Where("user_id = ?", uid(c)).First(&q, id).Error; err != nil {
		dbError(c, err)
		return
	}
	if msg := req.apply(&q); msg != "" {
		badRequest(c, msg)
		return
	}
	if err := db.Save(&q).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, q)
}

func (h *SourcesHandler) DeleteSearchQuery(c *gin.Context) {
	h.delete(c, &models.SearchQuery{})
}

type workdayCompanyRequest struct {
	Name       *string `json:"name"`
	CareersURL *string `json:"careers_url"`
	SearchText *string `json:"search_text"`
	Enabled    *bool   `json:"enabled"`
}

func (r workdayCompanyRequest) apply(w *models.WorkdayCompany) string {
	if r.Name != nil {
		w.Name = strings.TrimSpace(*r.Name)
	}
	if r.CareersURL != nil {
		w.CareersURL = strings.TrimSpace(*r.CareersURL)
	}
	if r.SearchText != nil {
		w.SearchText = strings.TrimSpace(*r.SearchText)
	}
	if r.Enabled != nil {
		w.Enabled = *r.Enabled
	}
	if w.Name == "" {
		return "name is required"
	}
	if _, err := workday.ParseCareersURL(w.CareersURL); err != nil {
		return err.Error()
	}
	return ""
}

func (h *SourcesHandler) ListWorkdayCompanies(c *gin.Context) {
	var out []models.WorkdayCompany
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Order("name").Find(&out).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"workday_companies": out})
}

func (h *SourcesHandler) CreateWorkdayCompany(c *gin.Context) {
	var req workdayCompanyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err.Error())
		return
	}
	w := models.WorkdayCompany{UserID: uid(c), Enabled: true}
	if msg := req.apply(&w); msg != "" {
		badRequest(c, msg)
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Create(&w).Error; err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			c.JSON(http.StatusConflict, gin.H{"error": "this careers URL is already added"})
			return
		}
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, w)
}

func (h *SourcesHandler) UpdateWorkdayCompany(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var req workdayCompanyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err.Error())
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var w models.WorkdayCompany
	if err := db.Where("user_id = ?", uid(c)).First(&w, id).Error; err != nil {
		dbError(c, err)
		return
	}
	if msg := req.apply(&w); msg != "" {
		badRequest(c, msg)
		return
	}
	if err := db.Save(&w).Error; err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			c.JSON(http.StatusConflict, gin.H{"error": "this careers URL is already added"})
			return
		}
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, w)
}

func (h *SourcesHandler) DeleteWorkdayCompany(c *gin.Context) {
	h.delete(c, &models.WorkdayCompany{})
}

func (h *SourcesHandler) delete(c *gin.Context, model any) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	res := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Delete(model, id)
	if res.Error != nil {
		dbError(c, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	c.Status(http.StatusNoContent)
}
