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
	// Reader reads program pages (nil: not available).
	Reader *colleges.Reader
	// Essays reviews and drafts essays (nil: not available).
	Essays *colleges.Essays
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
			"tests", "target_level", "target_fields", "target_countries", "intake_term", "intake_year", "budget", "budget_currency", "citizenship",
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
	if h.Reader != nil {
		if err := h.Reader.Fresh(c.Request.Context(), &p); err != nil {
			dbError(c, err)
			return nil, false
		}
	}
	return &p, true
}

// programColumns are the ones the student edits; saving only these never
// overwrites a page read finishing at the same time.
var programColumns = []string{"program", "level", "link", "deadline", "status", "status_at", "notes",
	"tuition_year", "living_year", "cost_currency", "duration_months", "reply_by", "updated_at"}

// GetProgram is one program with its test checks. GET /college/programs/:id
func (h *CollegeHandler) GetProgram(c *gin.Context) {
	p, ok := h.program(c)
	if !ok {
		return
	}
	prof, err := loadCollegeProfile(h.DB.WithContext(c.Request.Context()), uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	essays, letters, err := h.programDocs(c, p.ID)
	if err != nil {
		dbError(c, err)
		return
	}
	scholarships, err := h.scholarshipViews(c, "program_id = ?", p.ID)
	if err != nil {
		dbError(c, err)
		return
	}
	plain := make([]models.Scholarship, len(scholarships))
	for i, s := range scholarships {
		plain[i] = s.Scholarship
	}
	c.JSON(http.StatusOK, gin.H{
		"program":      p,
		"checks":       colleges.TestChecks(p.Details.Data().Tests, prof.Tests),
		"can_read":     h.Reader != nil && h.Reader.Enabled(),
		"essays":       essays,
		"letters":      letters,
		"scholarships": scholarships,
		"offer":        colleges.CompareOffer(*p, plain),
	})
}

// ReadPage starts reading the program's page. POST /college/programs/:id/read
func (h *CollegeHandler) ReadPage(c *gin.Context) {
	p, ok := h.program(c)
	if !ok {
		return
	}
	if h.Reader == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Reading program pages isn't set up yet."})
		return
	}
	if err := h.Reader.Start(c.Request.Context(), uid(c), p); err != nil {
		if errors.Is(err, colleges.ErrNoAI) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Reading program pages isn't set up yet."})
			return
		}
		collegeError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"program": p})
}

// ConfirmDetails applies what the student kept from the page and builds
// the checklist. POST /college/programs/:id/confirm {program?, level?, deadline?}
func (h *CollegeHandler) ConfirmDetails(c *gin.Context) {
	p, ok := h.program(c)
	if !ok {
		return
	}
	if p.ReadStatus != models.ReadReady {
		badRequest(c, "Read the program page first.")
		return
	}
	var in struct {
		Program  *string `json:"program"`
		Level    *string `json:"level"`
		Deadline *string `json:"deadline"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	if _, err := (colleges.ProgramInput{Program: in.Program, Level: in.Level, Deadline: in.Deadline}).Apply(p); err != nil {
		collegeError(c, err)
		return
	}
	now := time.Now()
	p.ConfirmedAt = &now
	p.Checklist = colleges.Checklist(p.Details.Data(), p.Checklist)
	err := h.DB.WithContext(c.Request.Context()).Model(p).
		Select("program", "level", "deadline", "confirmed_at", "checklist", "updated_at").Updates(p).Error
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"program": p})
}

// SaveChecklist replaces the checklist (ticks, the student's own items).
// PUT /college/programs/:id/checklist {"items": [...]}
func (h *CollegeHandler) SaveChecklist(c *gin.Context) {
	p, ok := h.program(c)
	if !ok {
		return
	}
	var in struct {
		Items []models.ChecklistItem `json:"items"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	items, err := colleges.CleanChecklist(in.Items, p.Checklist)
	if err != nil {
		collegeError(c, err)
		return
	}
	p.Checklist = items
	if err := h.DB.WithContext(c.Request.Context()).Model(p).Select("checklist", "updated_at").Updates(p).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"program": p})
}

// AddFromLink adds a program from its page's address, finding the
// university by the site's domain. POST /college/programs/from-link {"link"}
func (h *CollegeHandler) AddFromLink(c *gin.Context) {
	var in struct {
		Link string `json:"link"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	link, err := colleges.Link(in.Link)
	if err != nil || link == "" {
		badRequest(c, "Paste the program's web address, like https://university.edu/program.")
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	u, err := colleges.ByLink(c.Request.Context(), db, link)
	if err != nil {
		dbError(c, err)
		return
	}
	if u == nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": "We couldn't tell which university that page belongs to. Find the university in the list, or add it yourself, and paste the link there.",
			"code":  "unknown_university",
		})
		return
	}
	prof, err := loadCollegeProfile(db, uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	now := time.Now()
	p := models.CollegeProgram{UserID: uid(c), UniversityID: &u.ID, University: u.Name, Country: u.Country, Website: u.Website,
		Link: link, Level: prof.TargetLevel, Status: models.ProgramResearching, StatusAt: &now}
	if err := db.Create(&p).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"program": p})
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
	p.UpdatedAt = time.Now()
	if err := h.DB.WithContext(c.Request.Context()).Model(p).Select(programColumns).Updates(p).Error; err != nil {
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
	// Its letters go with it; essays and scholarships stay, no longer tied to it.
	err := h.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ? AND program_id = ?", uid(c), p.ID).Delete(&models.LetterRequest{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.CollegeEssay{}).Where("user_id = ? AND program_id = ?", uid(c), p.ID).UpdateColumn("program_id", nil).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.Scholarship{}).Where("user_id = ? AND program_id = ?", uid(c), p.ID).UpdateColumn("program_id", nil).Error; err != nil {
			return err
		}
		return tx.Delete(p).Error
	})
	if err != nil {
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
