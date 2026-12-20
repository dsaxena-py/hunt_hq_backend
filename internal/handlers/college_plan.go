package handlers

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/dsaxena-py/hunt_hq_backend/internal/colleges"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// MaxScholarships per student, and programs on the compare page.
const (
	MaxScholarships = 100
	MaxCompare      = 6
)

// visaView is one country's guide with the student's progress.
type visaView struct {
	Country   string                 `json:"country"`
	Guide     colleges.VisaGuide     `json:"guide"`
	Needed    bool                   `json:"needed"`
	Reason    string                 `json:"reason"`
	Items     []models.ChecklistItem `json:"items"`
	UpdatedAt *time.Time             `json:"updated_at"`
}

func visaFor(country, citizenship string, saved *models.VisaChecklist) visaView {
	g := colleges.VisaGuides[country]
	needed, reason := colleges.VisaNeeded(country, citizenship)
	v := visaView{Country: country, Guide: g, Needed: needed, Reason: reason}
	var items []models.ChecklistItem
	if saved != nil {
		items = saved.Items
		v.UpdatedAt = &saved.UpdatedAt
	}
	v.Items = colleges.VisaItems(g, items)
	return v
}

// Visas lists the visa steps for every country the student is looking at:
// their target countries and their programs' countries. GET /college/visas
func (h *CollegeHandler) Visas(c *gin.Context) {
	db := h.DB.WithContext(c.Request.Context())
	prof, err := loadCollegeProfile(db, uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	var programCountries []string
	if err := db.Model(&models.CollegeProgram{}).Where("user_id = ?", uid(c)).Distinct().Pluck("country", &programCountries).Error; err != nil {
		dbError(c, err)
		return
	}
	var saved []models.VisaChecklist
	if err := db.Where("user_id = ?", uid(c)).Find(&saved).Error; err != nil {
		dbError(c, err)
		return
	}
	out := []visaView{}
	for _, country := range models.CollegeCountries {
		if !slices.Contains(prof.TargetCountries, country) && !slices.Contains(programCountries, country) {
			continue
		}
		var s *models.VisaChecklist
		if i := slices.IndexFunc(saved, func(v models.VisaChecklist) bool { return v.Country == country }); i >= 0 {
			s = &saved[i]
		}
		out = append(out, visaFor(country, prof.Citizenship, s))
	}
	others := []string{}
	for _, country := range models.CollegeCountries {
		if !slices.ContainsFunc(out, func(v visaView) bool { return v.Country == country }) {
			others = append(others, country)
		}
	}
	c.JSON(http.StatusOK, gin.H{"citizenship": prof.Citizenship, "countries": out, "others": others})
}

// Visa is one country's steps (any of the six). GET /college/visas/:country
func (h *CollegeHandler) Visa(c *gin.Context) {
	country := strings.ToUpper(c.Param("country"))
	if !colleges.IsCountry(country) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	prof, err := loadCollegeProfile(db, uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	var saved []models.VisaChecklist
	if err := db.Where("user_id = ? AND country = ?", uid(c), country).Limit(1).Find(&saved).Error; err != nil {
		dbError(c, err)
		return
	}
	var s *models.VisaChecklist
	if len(saved) > 0 {
		s = &saved[0]
	}
	c.JSON(http.StatusOK, gin.H{"citizenship": prof.Citizenship, "visa": visaFor(country, prof.Citizenship, s)})
}

// SaveVisa saves the student's ticks and own items for a country.
// PUT /college/visas/:country {"items"}
func (h *CollegeHandler) SaveVisa(c *gin.Context) {
	country := strings.ToUpper(c.Param("country"))
	if !colleges.IsCountry(country) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	var in struct {
		Items []models.ChecklistItem `json:"items"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	items, err := colleges.CleanVisaItems(colleges.VisaGuides[country], in.Items)
	if err != nil {
		collegeError(c, err)
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	v := models.VisaChecklist{UserID: uid(c), Country: country}
	if err := db.Where("user_id = ? AND country = ?", uid(c), country).FirstOrCreate(&v).Error; err != nil {
		dbError(c, err)
		return
	}
	v.Items = items
	if err := db.Model(&v).Select("items", "updated_at").Updates(&v).Error; err != nil {
		dbError(c, err)
		return
	}
	prof, err := loadCollegeProfile(db, uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"visa": visaFor(country, prof.Citizenship, &v)})
}

// scholarshipView adds the program's names.
type scholarshipView struct {
	models.Scholarship
	University string `json:"university"`
	Program    string `json:"program"`
}

func (h *CollegeHandler) scholarshipViews(c *gin.Context, where string, args ...any) ([]scholarshipView, error) {
	var ss []models.Scholarship
	q := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c))
	if where != "" {
		q = q.Where(where, args...)
	}
	if err := q.Order("CASE WHEN deadline = '' THEN 1 ELSE 0 END, deadline, id").Find(&ss).Error; err != nil {
		return nil, err
	}
	names, err := h.programNames(c)
	if err != nil {
		return nil, err
	}
	out := []scholarshipView{}
	for _, s := range ss {
		v := scholarshipView{Scholarship: s}
		if s.ProgramID != nil {
			p := names[*s.ProgramID]
			v.University, v.Program = p.University, p.Program
		}
		out = append(out, v)
	}
	return out, nil
}

// Scholarships lists the student's scholarships, soonest deadline first.
// GET /college/scholarships
func (h *CollegeHandler) Scholarships(c *gin.Context) {
	list, err := h.scholarshipViews(c, "")
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"scholarships": list})
}

func (h *CollegeHandler) scholarship(c *gin.Context) (*models.Scholarship, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "invalid id")
		return nil, false
	}
	var s models.Scholarship
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&s, id).Error; err != nil {
		dbError(c, err)
		return nil, false
	}
	return &s, true
}

func (h *CollegeHandler) applyScholarship(c *gin.Context, s *models.Scholarship) bool {
	var in colleges.ScholarshipInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return false
	}
	if in.ProgramID != nil && *in.ProgramID == 0 {
		in.ProgramID = nil
		in.Clear = append(in.Clear, "program_id")
	}
	if _, err := h.ownProgram(c, in.ProgramID); err != nil {
		collegeError(c, err)
		return false
	}
	changed, err := in.Apply(s)
	if err != nil {
		collegeError(c, err)
		return false
	}
	if changed || s.StatusAt == nil {
		now := time.Now()
		s.StatusAt = &now
	}
	return true
}

// AddScholarship starts tracking a scholarship. POST /college/scholarships
func (h *CollegeHandler) AddScholarship(c *gin.Context) {
	db := h.DB.WithContext(c.Request.Context())
	var n int64
	if err := db.Model(&models.Scholarship{}).Where("user_id = ?", uid(c)).Count(&n).Error; err != nil {
		dbError(c, err)
		return
	}
	if n >= MaxScholarships {
		badRequest(c, "You can track up to "+strconv.Itoa(MaxScholarships)+" scholarships.")
		return
	}
	s := models.Scholarship{UserID: uid(c), Status: models.ScholarshipResearching}
	if !h.applyScholarship(c, &s) {
		return
	}
	if err := db.Create(&s).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"scholarship": s})
}

// UpdateScholarship changes a scholarship. PATCH /college/scholarships/:id
func (h *CollegeHandler) UpdateScholarship(c *gin.Context) {
	s, ok := h.scholarship(c)
	if !ok || !h.applyScholarship(c, s) {
		return
	}
	s.UpdatedAt = time.Now()
	err := h.DB.WithContext(c.Request.Context()).Model(s).
		Select("program_id", "name", "provider", "link", "amount", "currency", "per", "deadline", "status", "status_at", "notes", "updated_at").
		Updates(s).Error
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"scholarship": s})
}

// DeleteScholarship stops tracking a scholarship. DELETE /college/scholarships/:id
func (h *CollegeHandler) DeleteScholarship(c *gin.Context) {
	s, ok := h.scholarship(c)
	if !ok {
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Delete(s).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// compareRow is one program on the compare page.
type compareRow struct {
	Program      models.CollegeProgram `json:"program"`
	Offer        colleges.Offer        `json:"offer"`
	Scholarships []scholarshipView     `json:"scholarships"`
}

// Compare puts offers side by side: the programs in ?ids=1,2 (up to
// MaxCompare), or else every admitted or accepted one. GET /college/compare
func (h *CollegeHandler) Compare(c *gin.Context) {
	db := h.DB.WithContext(c.Request.Context())
	var all []models.CollegeProgram
	err := db.Omit("details", "checklist").Where("user_id = ?", uid(c)).
		Order("CASE WHEN deadline = '' THEN 1 ELSE 0 END, deadline, id").Find(&all).Error
	if err != nil {
		dbError(c, err)
		return
	}
	var ids []uint
	if q := strings.TrimSpace(c.Query("ids")); q != "" {
		for _, part := range strings.Split(q, ",") {
			id, err := strconv.ParseUint(strings.TrimSpace(part), 10, 64)
			if err != nil {
				badRequest(c, "invalid ids")
				return
			}
			if !slices.Contains(ids, uint(id)) {
				ids = append(ids, uint(id))
			}
		}
	} else {
		for _, p := range all {
			if colleges.IsComparable(p.Status) {
				ids = append(ids, p.ID)
			}
		}
	}
	if len(ids) > MaxCompare {
		ids = ids[:MaxCompare]
	}
	scholarships, err := h.scholarshipViews(c, "status = ?", models.ScholarshipAwarded)
	if err != nil {
		dbError(c, err)
		return
	}
	plain := make([]models.Scholarship, len(scholarships))
	for i, s := range scholarships {
		plain[i] = s.Scholarship
	}
	rows := []compareRow{}
	others := []gin.H{}
	for _, p := range all {
		if !slices.Contains(ids, p.ID) {
			others = append(others, gin.H{"id": p.ID, "university": p.University, "program": p.Program, "status": p.Status})
			continue
		}
		mine := []scholarshipView{}
		for _, s := range scholarships {
			if s.ProgramID != nil && *s.ProgramID == p.ID {
				mine = append(mine, s)
			}
		}
		rows = append(rows, compareRow{Program: p, Offer: colleges.CompareOffer(p, plain), Scholarships: mine})
	}
	// Keep the order asked for.
	if c.Query("ids") != "" {
		slices.SortStableFunc(rows, func(a, b compareRow) int {
			return slices.Index(ids, a.Program.ID) - slices.Index(ids, b.Program.ID)
		})
	}
	c.JSON(http.StatusOK, gin.H{"programs": rows, "others": others, "max": MaxCompare})
}
