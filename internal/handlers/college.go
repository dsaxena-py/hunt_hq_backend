package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/dsaxena-py/hunt_hq_backend/internal/colleges"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// CollegeHandler serves College hunt: the student profile, the university
// directory and the shortlist of programs.
type CollegeHandler struct {
	DB *gorm.DB
}

func collegeError(c *gin.Context, err error) {
	var ie colleges.InputError
	if errors.As(err, &ie) {
		badRequest(c, ie.Msg)
		return
	}
	dbError(c, err)
}

// loadCollegeProfile returns the user's College profile, empty without one.
func loadCollegeProfile(db *gorm.DB, userID uint) (models.CollegeProfile, error) {
	p := models.CollegeProfile{UserID: userID}
	err := db.Where("user_id = ?", userID).Limit(1).Find(&p).Error
	if p.Tests == nil {
		p.Tests = []models.TestScore{}
	}
	if p.TargetFields == nil {
		p.TargetFields = []string{}
	}
	if p.TargetCountries == nil {
		p.TargetCountries = []string{}
	}
	return p, err
}

// collegeReady: the student has finished College onboarding.
func collegeReady(db *gorm.DB, userID uint) bool {
	p, err := loadCollegeProfile(db, userID)
	return err == nil && p.Ready()
}

// GetProfile is the student's College profile. GET /college/profile
func (h *CollegeHandler) GetProfile(c *gin.Context) {
	p, err := loadCollegeProfile(h.DB.WithContext(c.Request.Context()), uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"profile": p, "ready": p.Ready()})
}

// SaveProfile replaces the College profile. PUT /college/profile
func (h *CollegeHandler) SaveProfile(c *gin.Context) {
	var in models.CollegeProfile
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	in.ID, in.UserID = 0, uid(c)
	if err := colleges.CleanProfile(&in, time.Now()); err != nil {
		collegeError(c, err)
		return
	}
	in.UpdatedAt = time.Now()
	err := h.DB.WithContext(c.Request.Context()).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"updated_at", "current_level", "institution", "field", "grade", "grade_scale", "graduation_year", "work_years",
			"tests", "target_level", "target_fields", "target_countries", "intake_term", "intake_year", "budget", "budget_currency",
		}),
	}).Create(&in).Error
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"profile": in, "ready": in.Ready()})
}

// Universities searches the directory. GET /universities?q=&country=
func (h *CollegeHandler) Universities(c *gin.Context) {
	country := strings.ToUpper(c.Query("country"))
	if country != "" && !colleges.IsCountry(country) {
		badRequest(c, "unknown country")
		return
	}
	us, err := colleges.Search(c.Request.Context(), h.DB, c.Query("q"), country, 20)
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"universities": us})
}

// Programs lists the shortlist, soonest deadline first. GET /college/programs
func (h *CollegeHandler) Programs(c *gin.Context) {
	ps := []models.CollegeProgram{}
	err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).
		Order("CASE WHEN deadline = '' THEN 1 ELSE 0 END, deadline, id").Find(&ps).Error
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"programs": ps})
}

type newProgram struct {
	colleges.ProgramInput
	// From the directory, or typed (University and Country).
	UniversityID *uint  `json:"university_id"`
	University   string `json:"university"`
	Country      string `json:"country"`
}

// AddProgram puts a program on the shortlist. POST /college/programs
func (h *CollegeHandler) AddProgram(c *gin.Context) {
	var in newProgram
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	p := models.CollegeProgram{UserID: uid(c), Status: models.ProgramResearching}
	if in.UniversityID != nil {
		var u models.University
		if err := db.First(&u, *in.UniversityID).Error; err != nil {
			dbError(c, err)
			return
		}
		p.UniversityID, p.University, p.Country, p.Website = &u.ID, u.Name, u.Country, u.Website
	} else {
		name := strings.Join(strings.Fields(in.University), " ")
		country := strings.ToUpper(strings.TrimSpace(in.Country))
		switch {
		case name == "":
			badRequest(c, "Choose a university.")
			return
		case len(name) > 200:
			badRequest(c, "The university's name is too long.")
			return
		case !colleges.IsCountry(country):
			badRequest(c, "College hunt covers the US, the UK, Canada, Australia, Germany and India.")
			return
		}
		p.University, p.Country = name, country
	}
	if _, err := in.ProgramInput.Apply(&p); err != nil {
		collegeError(c, err)
		return
	}
	now := time.Now()
	p.StatusAt = &now
	if err := db.Create(&p).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"program": p})
}

func (h *CollegeHandler) program(c *gin.Context) (*models.CollegeProgram, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "invalid id")
		return nil, false
	}
	var p models.CollegeProgram
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&p, id).Error; err != nil {
		dbError(c, err)
		return nil, false
	}
	return &p, true
}

// UpdateProgram changes a shortlisted program. PATCH /college/programs/:id
func (h *CollegeHandler) UpdateProgram(c *gin.Context) {
	p, ok := h.program(c)
	if !ok {
		return
	}
	var in colleges.ProgramInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	changed, err := in.Apply(p)
	if err != nil {
		collegeError(c, err)
		return
	}
	if changed {
		now := time.Now()
		p.StatusAt = &now
	}
	if err := h.DB.WithContext(c.Request.Context()).Save(p).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"program": p})
}

// DeleteProgram removes a program from the shortlist. DELETE /college/programs/:id
func (h *CollegeHandler) DeleteProgram(c *gin.Context) {
	p, ok := h.program(c)
	if !ok {
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Delete(p).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// SetMode switches between Jobs and College. PATCH /account/mode {"mode"}
func (h *CollegeHandler) SetMode(c *gin.Context) {
	var in struct {
		Mode string `json:"mode"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || (in.Mode != models.ModeJobs && in.Mode != models.ModeCollege) {
		badRequest(c, "Choose jobs or college.")
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	if err := db.Model(&models.User{}).Where("id = ?", uid(c)).Update("mode", in.Mode).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"mode": in.Mode, "onboarded": onboarded(db, uid(c), in.Mode)})
}

// onboarded: the user has what their mode's onboarding asks for (a resume
// for Jobs, a College profile with a level and countries for College).
func onboarded(db *gorm.DB, userID uint, mode string) bool {
	if mode == models.ModeCollege {
		return collegeReady(db, userID)
	}
	var n int64
	db.Model(&models.Resume{}).Where("user_id = ?", userID).Count(&n)
	return n > 0
}
