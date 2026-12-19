package handlers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/match"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/region"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume/pick"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/workday"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type SourcesHandler struct {
	DB *gorm.DB
	// Match fills the user's board from the shared job pool for a search
	// right after it's saved (run in the background).
	Match func(userID, searchID uint)
}

func (h *SourcesHandler) matchLater(q models.SearchQuery) {
	if h.Match != nil && q.Enabled {
		go h.Match(q.UserID, q.ID)
	}
}

var validDatePosted = map[string]bool{"all": true, "today": true, "3days": true, "week": true, "month": true}

var validWorkSite = map[string]bool{models.WorkSiteAny: true, models.WorkSiteRemote: true, models.WorkSiteHybrid: true, models.WorkSiteOnsite: true}

var validRequirements = map[string]bool{"under_3_years_experience": true, "more_than_3_years_experience": true, "no_experience": true, "no_degree": true}

var validEmploymentTypes = map[string]bool{"FULLTIME": true, "CONTRACTOR": true, "PARTTIME": true, "INTERN": true}

type searchQueryRequest struct {
	Role            *string `json:"role"`
	Location        *string `json:"location"`
	WorkSite        *string `json:"work_site"`
	SalaryMin       *int    `json:"salary_min"`
	SalaryMax       *int    `json:"salary_max"`
	ClearSalaryMin  bool    `json:"clear_salary_min"`
	ClearSalaryMax  bool    `json:"clear_salary_max"`
	SalaryRequired  *bool   `json:"salary_required"`
	Country         *string `json:"country"`
	DatePosted      *string `json:"date_posted"`
	EmploymentTypes *string `json:"employment_types"`
	JobRequirements *string `json:"job_requirements"`
	NumPages        *int    `json:"num_pages"`
	Enabled         *bool   `json:"enabled"`
	// ResumeID picks the resume for this search's jobs; 0 uses the default.
	ResumeID *uint `json:"resume_id"`
}

// setResume applies the request's resume choice after checking the resume
// is the user's. It writes the error response and returns false otherwise.
func (h *SourcesHandler) setResume(c *gin.Context, r searchQueryRequest, q *models.SearchQuery) bool {
	if r.ResumeID == nil {
		return true
	}
	if *r.ResumeID == 0 {
		q.ResumeID = nil
		return true
	}
	if _, err := pick.ID(c.Request.Context(), h.DB, uid(c), *r.ResumeID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			badRequest(c, "that resume doesn't exist")
		} else {
			dbError(c, err)
		}
		return false
	}
	id := *r.ResumeID
	q.ResumeID = &id
	return true
}

func (r searchQueryRequest) apply(q *models.SearchQuery) string {
	if r.Role != nil {
		q.Role = strings.Join(strings.Fields(*r.Role), " ")
	}
	if r.Location != nil {
		q.Location = strings.Join(strings.Fields(*r.Location), " ")
	}
	if r.WorkSite != nil {
		q.WorkSite = *r.WorkSite
	}
	if r.SalaryMin != nil {
		q.SalaryMin = r.SalaryMin
	}
	if r.SalaryMax != nil {
		q.SalaryMax = r.SalaryMax
	}
	if r.ClearSalaryMin {
		q.SalaryMin = nil
	}
	if r.ClearSalaryMax {
		q.SalaryMax = nil
	}
	if r.SalaryRequired != nil {
		q.SalaryRequired = *r.SalaryRequired
	}
	if r.Country != nil {
		q.Country = strings.ToLower(strings.TrimSpace(*r.Country))
	}
	if r.DatePosted != nil {
		q.DatePosted = *r.DatePosted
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
	q.RemoteOnly = q.WorkSite == models.WorkSiteRemote
	q.Query = q.Role
	if q.Location != "" {
		q.Query += " in " + q.Location
	}
	for _, t := range strings.Split(q.EmploymentTypes, ",") {
		if t != "" && !validEmploymentTypes[t] {
			return "employment types must be from: FULLTIME, CONTRACTOR, PARTTIME, INTERN"
		}
	}
	for _, t := range strings.Split(q.JobRequirements, ",") {
		if t != "" && !validRequirements[t] {
			return "experience must be from: no_experience, under_3_years_experience, more_than_3_years_experience, no_degree"
		}
	}
	switch {
	case q.Role == "":
		return "job role is required, e.g. \"growth engineer\""
	case len(q.Role) > 120 || len(q.Location) > 120:
		return "job role and location must be under 120 characters"
	case !validWorkSite[q.WorkSite]:
		return "work site must be one of: any, remote, hybrid, onsite"
	case q.SalaryMin != nil && (*q.SalaryMin < 0 || *q.SalaryMin > 10_000_000),
		q.SalaryMax != nil && (*q.SalaryMax < 0 || *q.SalaryMax > 10_000_000):
		return "salary must be a yearly amount between 0 and 10,000,000"
	case q.SalaryMin != nil && q.SalaryMax != nil && *q.SalaryMin > *q.SalaryMax:
		return "minimum salary can't be more than the maximum"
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
	q := models.SearchQuery{UserID: uid(c), Country: "us", DatePosted: "3days", WorkSite: models.WorkSiteAny, NumPages: 1, Enabled: true}
	if msg := req.apply(&q); msg != "" {
		badRequest(c, msg)
		return
	}
	if !h.setResume(c, req, &q) {
		return
	}
	// Searches cover the user's own market (RequireRegion on the route).
	if info := regionFrom(c); info != nil {
		q.Country = info.Region
	}
	if err := h.DB.WithContext(c.Request.Context()).Create(&q).Error; err != nil {
		dbError(c, err)
		return
	}
	h.matchLater(q)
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
	oldResume := q.ResumeID
	if !h.setResume(c, req, &q) {
		return
	}
	if req.Country != nil {
		info, err := RegionOf(h.DB, c)
		if err != nil {
			dbError(c, err)
			return
		}
		if !region.Open(info.Region) {
			RegionUnavailable(c, info)
			return
		}
		q.Country = info.Region
	}
	if err := db.Save(&q).Error; err != nil {
		dbError(c, err)
		return
	}
	if !sameUint(oldResume, q.ResumeID) {
		// The search's jobs are now scored against another resume.
		match.StartRescore(h.DB, uid(c))
	}
	h.matchLater(q)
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

func sameUint(a, b *uint) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}
