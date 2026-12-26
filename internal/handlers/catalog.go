package handlers

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/colleges"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
)

// The course catalog: universities, their courses (read from their own
// sites and shared by every student) and adding a course to the shortlist.

const (
	searchLimit = 40
	courseLimit = 500
)

// listParam reads a repeated or comma-separated query parameter.
func listParam(c *gin.Context, name string, max int) []string {
	var out []string
	for _, v := range c.QueryArray(name) {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" && !slices.Contains(out, p) && len(out) < max && len(p) <= 80 {
				out = append(out, p)
			}
		}
	}
	return out
}

// Universities searches the directory.
// GET /universities?q=&country=US,GB&field=Computer+Science
func (h *CollegeHandler) Universities(c *gin.Context) {
	countries := listParam(c, "country", 6)
	for i, cc := range countries {
		countries[i] = strings.ToUpper(cc)
		if !colleges.IsCountry(countries[i]) {
			badRequest(c, "unknown country")
			return
		}
	}
	hits, err := colleges.SearchCatalog(c.Request.Context(), h.DB, c.Query("q"), countries, listParam(c, "field", 5), searchLimit)
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"universities": hits})
}

func (h *CollegeHandler) university(c *gin.Context) (*models.University, bool) {
	id, ok := idParam(c)
	if !ok {
		return nil, false
	}
	var u models.University
	if err := h.DB.WithContext(c.Request.Context()).First(&u, id).Error; err != nil {
		dbError(c, err)
		return nil, false
	}
	if h.Catalog != nil {
		if err := h.Catalog.FreshUniversity(c.Request.Context(), &u); err != nil {
			dbError(c, err)
			return nil, false
		}
	}
	if u.CoursesPages == nil {
		u.CoursesPages = []string{}
	}
	return &u, true
}

// startNote turns a refused start into a note for the page.
func startNote(err error) (string, error) {
	var ie colleges.InputError
	switch {
	case err == nil:
		return "", nil
	case errors.Is(err, colleges.ErrNoAI):
		return "Reading course lists isn't available right now.", nil
	case errors.As(err, &ie):
		return ie.Msg, nil
	}
	return "", err
}

// onList maps the user's programs added from courses: course id -> program id.
func (h *CollegeHandler) onList(c *gin.Context, courseIDs []uint) (map[uint]uint, error) {
	var ps []models.CollegeProgram
	err := h.DB.WithContext(c.Request.Context()).Select("id", "course_id").
		Where("user_id = ? AND course_id IN ?", uid(c), courseIDs).Find(&ps).Error
	out := map[uint]uint{}
	for _, p := range ps {
		out[*p.CourseID] = p.ID
	}
	return out, err
}

// courseRow is a course in a university's list.
type courseRow struct {
	ID        uint   `json:"id"`
	Name      string `json:"name"`
	Level     string `json:"level"`
	Subject   string `json:"subject"`
	Link      string `json:"link"`
	ProgramID *uint  `json:"program_id"`
	Source    string `json:"source"`
	// Official is the register's figures (CRICOS), when it has them.
	Official *models.CourseOfficial `json:"official,omitempty"`
}

// GetUniversity is a university and its courses. Opening it starts reading
// its course list when it hasn't been read (or is a month old).
// GET /universities/:id?q=&field=&level=
func (h *CollegeHandler) GetUniversity(c *gin.Context) {
	u, ok := h.university(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	note := ""
	if u.Website != "" && colleges.CoursesDue(*u, time.Now()) && u.CoursesStatus != models.ReadFailed {
		// Without the AI this says so, rather than showing an unread list.
		_, err := h.Catalog.StartCourses(ctx, uid(c), u)
		if note, err = startNote(err); err != nil {
			dbError(c, err)
			return
		}
	}
	h.writeUniversity(c, u, note)
}

func (h *CollegeHandler) writeUniversity(c *gin.Context, u *models.University, note string) {
	ctx := c.Request.Context()
	var total int64
	if err := h.DB.WithContext(ctx).Model(&models.Course{}).Where("university_id = ?", u.ID).Count(&total).Error; err != nil {
		dbError(c, err)
		return
	}
	tx := colleges.CourseFilter(h.DB.WithContext(ctx).Model(&models.Course{}).Where("university_id = ?", u.ID), c.Query("q"), listParam(c, "field", 5))
	if lv := c.Query("level"); lv != "" {
		tx = tx.Where("level = ?", lv)
	}
	var cs []models.Course
	if err := tx.Order("level, name_key").Limit(courseLimit).Find(&cs).Error; err != nil {
		dbError(c, err)
		return
	}
	ids := make([]uint, len(cs))
	for i, co := range cs {
		ids[i] = co.ID
	}
	listed, err := h.onList(c, ids)
	if err != nil {
		dbError(c, err)
		return
	}
	rows := make([]courseRow, len(cs))
	for i, co := range cs {
		rows[i] = courseRow{ID: co.ID, Name: co.Name, Level: co.Level, Subject: co.Subject, Link: co.Link, Source: co.Source}
		if o := co.Official.Data(); o.Source != "" {
			rows[i].Official = &o
		}
		if p, ok := listed[co.ID]; ok {
			rows[i].ProgramID = &p
		}
	}
	// Fields of study it awards degrees in (College Scorecard, US).
	var degreesTotal int64
	if err := h.DB.WithContext(ctx).Model(&models.UniversityField{}).Where("university_id = ?", u.ID).Count(&degreesTotal).Error; err != nil {
		dbError(c, err)
		return
	}
	degrees := []models.UniversityField{}
	if degreesTotal > 0 {
		ft := colleges.FieldOfStudyFilter(h.DB.WithContext(ctx).Model(&models.UniversityField{}).Where("university_id = ?", u.ID), c.Query("q"), listParam(c, "field", 5))
		if lv := c.Query("level"); lv != "" {
			ft = ft.Where("level = ?", lv)
		}
		if err := ft.Order("level, awards DESC NULLS LAST, title").Limit(courseLimit).Find(&degrees).Error; err != nil {
			dbError(c, err)
			return
		}
	}
	degreeRows, err := h.degreeRows(c, u.ID, degrees)
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"university": u, "courses": rows, "total": total, "note": note,
		"degrees": degreeRows, "degrees_total": degreesTotal,
		"can_read": h.Catalog.Enabled() && u.Website != "" && colleges.CoursesDue(*u, time.Now()),
	})
}

// ReadUniversity reads a university's course list again (after a failure
// or when it's a month old). POST /universities/:id/courses/read
func (h *CollegeHandler) ReadUniversity(c *gin.Context) {
	u, ok := h.university(c)
	if !ok {
		return
	}
	_, err := h.Catalog.StartCourses(c.Request.Context(), uid(c), u)
	if err != nil {
		collegeError(c, readError(err))
		return
	}
	h.writeUniversity(c, u, "")
}

func readError(err error) error {
	if errors.Is(err, colleges.ErrNoAI) {
		return colleges.InputError{Msg: "Reading course lists isn't available right now."}
	}
	return err
}

func (h *CollegeHandler) course(c *gin.Context) (*models.Course, *models.University, bool) {
	id, ok := idParam(c)
	if !ok {
		return nil, nil, false
	}
	ctx := c.Request.Context()
	var co models.Course
	if err := h.DB.WithContext(ctx).First(&co, id).Error; err != nil {
		dbError(c, err)
		return nil, nil, false
	}
	var u models.University
	if err := h.DB.WithContext(ctx).First(&u, co.UniversityID).Error; err != nil {
		dbError(c, err)
		return nil, nil, false
	}
	if h.Catalog != nil {
		if err := h.Catalog.FreshCourse(ctx, &co); err != nil {
			dbError(c, err)
			return nil, nil, false
		}
	}
	return &co, &u, true
}

func (h *CollegeHandler) writeCourse(c *gin.Context, co *models.Course, u *models.University, note string) {
	listed, err := h.onList(c, []uint{co.ID})
	if err != nil {
		dbError(c, err)
		return
	}
	var pid *uint
	if p, ok := listed[co.ID]; ok {
		pid = &p
	}
	d := co.Details.Data()
	fixDetails(&d)
	c.JSON(http.StatusOK, gin.H{
		"course": co, "details": d,
		"university": gin.H{"id": u.ID, "name": u.Name, "country": u.Country, "website": u.Website, "official": u.Official.Data()},
		"program_id": pid, "note": note,
		"can_read": h.Catalog.Enabled() && colleges.CourseDue(*co, time.Now()),
	})
}

// fixDetails makes empty lists [] rather than null.
func fixDetails(d *models.CourseDetails) {
	if d.Deadlines == nil {
		d.Deadlines = []models.PageDeadline{}
	}
	if d.Tests == nil {
		d.Tests = []models.PageTest{}
	}
	if d.Documents == nil {
		d.Documents = []models.PageDocument{}
	}
	if d.Averages == nil {
		d.Averages = []models.PageTest{}
	}
}

// GetCourse is a course with what its page states. Opening it starts
// reading the page when it hasn't been read (or is a month old).
// GET /courses/:id
func (h *CollegeHandler) GetCourse(c *gin.Context) {
	co, u, ok := h.course(c)
	if !ok {
		return
	}
	note := ""
	if h.Catalog.Enabled() && colleges.CourseDue(*co, time.Now()) && co.DetailStatus != models.ReadFailed {
		_, err := h.Catalog.StartCourse(c.Request.Context(), uid(c), co, u.Name)
		if note, err = startNote(err); err != nil {
			dbError(c, err)
			return
		}
	}
	h.writeCourse(c, co, u, note)
}

// ReadCourse reads a course's page again. POST /courses/:id/read
func (h *CollegeHandler) ReadCourse(c *gin.Context) {
	co, u, ok := h.course(c)
	if !ok {
		return
	}
	if _, err := h.Catalog.StartCourse(c.Request.Context(), uid(c), co, u.Name); err != nil {
		collegeError(c, readError(err))
		return
	}
	h.writeCourse(c, co, u, "")
}

// AddCourse puts a course (with its university) on the shortlist; adding
// it twice gives the program already there. POST /courses/:id/add
func (h *CollegeHandler) AddCourse(c *gin.Context) {
	co, u, ok := h.course(c)
	if !ok {
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var existing models.CollegeProgram
	if err := db.Where("user_id = ? AND course_id = ?", uid(c), co.ID).Limit(1).Find(&existing).Error; err != nil {
		dbError(c, err)
		return
	}
	if existing.ID != 0 {
		c.JSON(http.StatusOK, gin.H{"program": existing})
		return
	}
	now := time.Now()
	p := models.CollegeProgram{
		UserID: uid(c), UniversityID: &u.ID, CourseID: &co.ID, University: u.Name, Country: u.Country, Website: u.Website,
		Program: co.Name, Level: co.Level, Link: co.Link, Status: models.ProgramResearching, StatusAt: &now,
	}
	if len([]rune(p.Program)) > 200 {
		p.Program = string([]rune(p.Program)[:200])
	}
	if err := db.Create(&p).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"program": p})
}

// degreeRow is a field of study with the university's own program pages
// for it and the student's shortlist entry added from it.
type degreeRow struct {
	models.UniversityField
	Links     []models.FieldLink `json:"links"`
	ProgramID *uint              `json:"program_id"`
}

func fieldKey(cip, level string) string { return cip + "|" + level }

func (h *CollegeHandler) degreeRows(c *gin.Context, uniID uint, fields []models.UniversityField) ([]degreeRow, error) {
	out := make([]degreeRow, len(fields))
	if len(fields) == 0 {
		return out, nil
	}
	db := h.DB.WithContext(c.Request.Context())
	var links []models.FieldLink
	if err := db.Where("university_id = ?", uniID).Order("title, url").Find(&links).Error; err != nil {
		return nil, err
	}
	byField := map[string][]models.FieldLink{}
	for _, l := range links {
		byField[fieldKey(l.CIP, l.Level)] = append(byField[fieldKey(l.CIP, l.Level)], l)
	}
	var ps []models.CollegeProgram
	if err := db.Select("id", "field_cip", "level").Where("user_id = ? AND university_id = ? AND field_cip <> ''", uid(c), uniID).Find(&ps).Error; err != nil {
		return nil, err
	}
	listed := map[string]uint{}
	for _, p := range ps {
		listed[fieldKey(p.FieldCIP, p.Level)] = p.ID
	}
	for i, f := range fields {
		k := fieldKey(f.CIP, f.Level)
		out[i] = degreeRow{UniversityField: f, Links: byField[k]}
		if out[i].Links == nil {
			out[i].Links = []models.FieldLink{}
		}
		if id, ok := listed[k]; ok {
			out[i].ProgramID = &id
		}
	}
	return out, nil
}

// AddDegree puts a field of study at a university on the shortlist, named
// as the field (the student can rename it to the program's own name), with
// the program's page when exactly one is known. Once per field and level.
// POST /degrees/:id/add
func (h *CollegeHandler) AddDegree(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "invalid id")
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var f models.UniversityField
	if err := db.First(&f, id).Error; err != nil {
		dbError(c, err)
		return
	}
	var u models.University
	if err := db.First(&u, f.UniversityID).Error; err != nil {
		dbError(c, err)
		return
	}
	var existing models.CollegeProgram
	if err := db.Where("user_id = ? AND university_id = ? AND field_cip = ? AND level = ?", uid(c), u.ID, f.CIP, f.Level).Limit(1).Find(&existing).Error; err != nil {
		dbError(c, err)
		return
	}
	if existing.ID != 0 {
		c.JSON(http.StatusOK, gin.H{"program": existing})
		return
	}
	var links []models.FieldLink
	if err := db.Where("university_id = ? AND c_ip = ? AND level = ?", u.ID, f.CIP, f.Level).Limit(2).Find(&links).Error; err != nil {
		dbError(c, err)
		return
	}
	now := time.Now()
	p := models.CollegeProgram{
		UserID: uid(c), UniversityID: &u.ID, FieldCIP: f.CIP, University: u.Name, Country: u.Country, Website: u.Website,
		Program: f.Title, Level: f.Level, Status: models.ProgramResearching, StatusAt: &now,
	}
	if len(links) == 1 {
		p.Link = links[0].URL
	}
	if len([]rune(p.Program)) > 200 {
		p.Program = string([]rune(p.Program)[:200])
	}
	if err := db.Create(&p).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"program": p})
}
