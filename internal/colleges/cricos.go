package colleges

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// CRICOS, the Australian Government's register of institutions and courses
// for overseas students, published on data.gov.au under Creative Commons
// Attribution 2.5 Australia. Its courses become the course lists of the
// Australian universities in our directory: names, levels, length and fees
// as the register publishes them, never edited.

// CRICOS files on data.gov.au.
const (
	CRICOSInstitutionsURL = "https://data.gov.au/data/dataset/e5ae7059-bfa8-4fa4-a5c0-c13cf3520193/resource/7f6941f3-5327-4db7-b556-5f16d77f63c1/download/cricos-institutions.csv"
	CRICOSCoursesURL      = "https://data.gov.au/data/dataset/e5ae7059-bfa8-4fa4-a5c0-c13cf3520193/resource/48cacf69-2082-415e-9595-f17d0c3a4af0/download/cricos-courses.csv"
)

// cricosLevels maps the register's degree levels to ours; the rest
// (diplomas, certificates, school) aren't imported.
var cricosLevels = map[string]string{
	"Bachelor Degree":             "bachelor",
	"Bachelor Honours Degree":     "bachelor",
	"Masters Degree (Coursework)": "master",
	"Masters Degree (Research)":   "master",
	"Masters Degree (Extended)":   "master",
	"Doctoral Degree":             "phd",
}

// CRICOSProvider is one institution in the register.
type CRICOSProvider struct {
	Code, Name, TradingName, Website string
	Capacity                         *int
}

// CRICOSCourse is one current degree course in the register.
type CRICOSCourse struct {
	Provider, Code, Name, Level, LevelName string
	Fields                                 []string // detailed, narrow, broad; second field after
	Weeks                                  int
	Language                               string
	Tuition, OtherFees, TotalCost          int64
}

// CRICOSData is what ReadCRICOS kept from the two files.
type CRICOSData struct {
	Providers map[string]CRICOSProvider
	Courses   []CRICOSCourse
}

// csvRows reads a CSV with a header row, calling fn with each row as a map.
func csvRows(r io.Reader, need []string, fn func(map[string]string)) error {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	head, err := cr.Read()
	if err != nil {
		return fmt.Errorf("header: %w", err)
	}
	for i, h := range head {
		head[i] = strings.TrimSpace(strings.TrimPrefix(h, "\ufeff"))
	}
	for _, n := range need {
		if !slices.Contains(head, n) {
			return fmt.Errorf("column %q is missing: the file's layout changed", n)
		}
	}
	row := map[string]string{}
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		clear(row)
		for i, v := range rec {
			if i < len(head) {
				row[head[i]] = strings.TrimSpace(v)
			}
		}
		fn(row)
	}
}

// money reads "$13,300.00" as 13300 (rounded); "" or junk is 0.
func money(s string) int64 {
	s = strings.NewReplacer("$", "", ",", "", " ", "").Replace(s)
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return 0
	}
	return int64(f + 0.5)
}

func wholeNumber(s string) *int {
	n, err := strconv.Atoi(strings.ReplaceAll(strings.TrimSpace(s), ",", ""))
	if err != nil || n < 0 {
		return nil
	}
	return &n
}

// fieldName turns "020119 - Artificial Intelligence" into its name.
func fieldName(s string) string {
	if _, name, ok := strings.Cut(s, " - "); ok {
		return strings.TrimSpace(name)
	}
	return strings.TrimSpace(s)
}

// ReadCRICOS reads the register's institutions and courses files, keeping
// current (not expired) bachelor's, master's and doctoral courses.
func ReadCRICOS(institutions, courses io.Reader) (*CRICOSData, error) {
	d := &CRICOSData{Providers: map[string]CRICOSProvider{}}
	err := csvRows(institutions, []string{"CRICOS Provider Code", "Institution Name", "Website"}, func(r map[string]string) {
		d.Providers[r["CRICOS Provider Code"]] = CRICOSProvider{
			Code: r["CRICOS Provider Code"], Name: r["Institution Name"], TradingName: r["Trading Name"],
			Website: r["Website"], Capacity: wholeNumber(r["Institution Capacity"]),
		}
	})
	if err != nil {
		return nil, fmt.Errorf("institutions: %w", err)
	}
	need := []string{"CRICOS Provider Code", "CRICOS Course Code", "Course Name", "Course Level", "Expired",
		"Duration (Weeks)", "Tuition Fee", "Non Tuition Fee", "Estimated Total Course Cost"}
	err = csvRows(courses, need, func(r map[string]string) {
		level, ok := cricosLevels[r["Course Level"]]
		if !ok || !strings.EqualFold(r["Expired"], "No") || r["Course Name"] == "" {
			return
		}
		c := CRICOSCourse{
			Provider: r["CRICOS Provider Code"], Code: r["CRICOS Course Code"],
			Name: strings.Join(strings.Fields(r["Course Name"]), " "), Level: level, LevelName: r["Course Level"],
			Language: r["Course Language"], Tuition: money(r["Tuition Fee"]),
			OtherFees: money(r["Non Tuition Fee"]), TotalCost: money(r["Estimated Total Course Cost"]),
		}
		if w := wholeNumber(r["Duration (Weeks)"]); w != nil {
			c.Weeks = *w
		}
		for _, n := range []string{"1 Detailed", "1 Narrow", "1 Broad", "2 Detailed", "2 Narrow", "2 Broad"} {
			if f := fieldName(r["Field of Education "+n+" Field"]); f != "" && !slices.Contains(c.Fields, f) {
				c.Fields = append(c.Fields, f)
			}
		}
		d.Courses = append(d.Courses, c)
	})
	if err != nil {
		return nil, fmt.Errorf("courses: %w", err)
	}
	return d, nil
}

var (
	companyWords = regexp.MustCompile(`\b(pty|ltd|limited|inc|incorporated)\b\.?`)
	parentheses  = regexp.MustCompile(`\([^)]*\)`)
)

// orgKey is an institution name for matching: folded, without
// parentheses, company words or "the".
func orgKey(name string) string {
	name = parentheses.ReplaceAllString(name, " ")
	name = fold(name)
	name = companyWords.ReplaceAllString(name, " ")
	name = strings.TrimPrefix(strings.TrimSpace(name), "the ")
	return strings.Join(strings.Fields(name), " ")
}

// websiteSite is the registrable domain of a website as the directory or a
// dataset writes it ("www.mq.edu.au", "https://x.edu/y").
func websiteSite(w string) string {
	w = strings.TrimSpace(strings.ToLower(w))
	if w == "" {
		return ""
	}
	if !strings.Contains(w, "://") {
		w = "http://" + w
	}
	u, err := url.Parse(w)
	if err != nil || u.Hostname() == "" || !strings.Contains(u.Hostname(), ".") {
		return ""
	}
	return site(strings.TrimPrefix(u.Hostname(), "www."))
}

// Matcher finds a dataset's institution among the directory's universities
// of one country: by website when exactly one university has that site,
// else by exact name.
type Matcher struct {
	bySite map[string][]uint
	byName map[string][]uint
}

// NewMatcher loads the country's universities.
func NewMatcher(ctx context.Context, db *gorm.DB, country string) (*Matcher, []models.University, error) {
	var unis []models.University
	if err := db.WithContext(ctx).Where("country = ?", country).Find(&unis).Error; err != nil {
		return nil, nil, err
	}
	m := &Matcher{bySite: map[string][]uint{}, byName: map[string][]uint{}}
	for _, u := range unis {
		if s := websiteSite(u.Website); s != "" {
			m.bySite[s] = append(m.bySite[s], u.ID)
		}
		k := orgKey(u.Name)
		m.byName[k] = append(m.byName[k], u.ID)
	}
	return m, unis, nil
}

// nameAliases are datasets' names for universities the directory names
// differently (dataset name -> directory name, both as orgKey).
var nameAliases = map[string]string{
	"western sydney university": "university of western sydney",
}

// Match returns the university for a website and names, or 0.
func (m *Matcher) Match(website string, names ...string) uint {
	if ids := m.bySite[websiteSite(website)]; len(ids) == 1 {
		return ids[0]
	}
	for _, n := range names {
		k := orgKey(n)
		if a, ok := nameAliases[k]; ok {
			k = a
		}
		if ids := m.byName[k]; k != "" && len(ids) == 1 {
			return ids[0]
		}
	}
	return 0
}

// ImportReport says what an import did.
type ImportReport struct {
	Universities, Courses, Removed int
	Unmatched                      []string // institutions with degree courses we couldn't place
}

// ImportCRICOS makes the register's courses the course lists of the
// Australian universities it matches. A re-import replaces each list:
// courses no longer in it are removed unless a student's shortlist uses
// them.
func ImportCRICOS(ctx context.Context, db *gorm.DB, d *CRICOSData, now time.Time) (ImportReport, error) {
	var rep ImportReport
	m, _, err := NewMatcher(ctx, db, "AU")
	if err != nil {
		return rep, err
	}
	asOf := now.UTC().Format("2006-01-02")
	uniOf := map[string]uint{}
	byUni := map[uint][]CRICOSCourse{}
	unmatched := map[string]bool{}
	for _, c := range d.Courses {
		id, seen := uniOf[c.Provider]
		if !seen {
			p := d.Providers[c.Provider]
			id = m.Match(p.Website, p.Name, p.TradingName)
			uniOf[c.Provider] = id
		}
		if id == 0 {
			if p, ok := d.Providers[c.Provider]; ok && !unmatched[p.Name] {
				unmatched[p.Name] = true
				rep.Unmatched = append(rep.Unmatched, p.Name)
			} else if !ok && !unmatched[c.Provider] {
				unmatched[c.Provider] = true
				rep.Unmatched = append(rep.Unmatched, c.Provider)
			}
			continue
		}
		byUni[id] = append(byUni[id], c)
	}
	// Providers of one university (several CRICOS codes) add up.
	capacity := map[uint]int{}
	for code, id := range uniOf {
		if p := d.Providers[code]; id != 0 && p.Capacity != nil {
			capacity[id] += *p.Capacity
		}
	}

	for uniID, list := range byUni {
		courses := cricosCourses(uniID, list, asOf)
		removed, err := saveImported(ctx, db, uniID, courses, now, func(o *models.UniversityOfficial) {
			o.Source, o.AsOf = "cricos", asOf
			if c, ok := capacity[uniID]; ok {
				o.InternationalCapacity = &c
			}
		})
		if err != nil {
			return rep, err
		}
		rep.Universities++
		rep.Courses += len(courses)
		rep.Removed += removed
	}
	return rep, nil
}

// cricosCourses turns one university's register courses into catalog
// courses. The same name twice (a coursework and a research master's, or
// two campuses' providers) keeps the first per level; a name at two
// levels gets keys with the course code, so both stay.
func cricosCourses(uniID uint, list []CRICOSCourse, asOf string) []models.Course {
	seen := map[string]bool{}
	levels := map[string]map[string]bool{}
	for _, c := range list {
		k := Key(c.Name)
		if levels[k] == nil {
			levels[k] = map[string]bool{}
		}
		levels[k][c.LevelName] = true
	}
	var out []models.Course
	for _, c := range list {
		k := Key(c.Name)
		if len(levels[k]) > 1 {
			k += " #" + strings.ToLower(c.LevelName)
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		subject := ""
		if len(c.Fields) > 1 {
			subject = c.Fields[1] // the narrow field: "Computer Science"
		} else if len(c.Fields) == 1 {
			subject = c.Fields[0]
		}
		field := ""
		if len(c.Fields) > 0 {
			field = c.Fields[0]
		}
		lang := ""
		if !strings.EqualFold(c.Language, "English") {
			lang = c.Language
		}
		out = append(out, models.Course{
			UniversityID: uniID, Name: c.Name, NameKey: k, Level: c.Level, Subject: subject,
			Source:    "cricos",
			SearchKey: fold(c.Name + " " + strings.Join(c.Fields, " ")),
			Official: datatypes.NewJSONType(models.CourseOfficial{
				Source: "cricos", Code: c.Code, LevelName: c.LevelName, Field: field, DurationWeeks: c.Weeks,
				Language: lang, Currency: "AUD", Tuition: c.Tuition, OtherFees: c.OtherFees, TotalCost: c.TotalCost,
				AsOf: asOf,
			}),
		})
	}
	return out
}

// saveImported replaces a university's course list with an official one.
// Links found by earlier page reads stay; courses not in the list go,
// unless a shortlist uses them.
func saveImported(ctx context.Context, db *gorm.DB, uniID uint, courses []models.Course, now time.Time, official func(*models.UniversityOfficial)) (int, error) {
	removed := 0
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var u models.University
		if err := tx.First(&u, uniID).Error; err != nil {
			return err
		}
		if len(courses) > 0 {
			err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "university_id"}, {Name: "name_key"}},
				DoUpdates: clause.AssignmentColumns([]string{"name", "level", "subject", "source", "search_key", "official", "updated_at"}),
			}).CreateInBatches(courses, 200).Error
			if err != nil {
				return err
			}
		}
		keys := make([]string, len(courses))
		for i, c := range courses {
			keys[i] = c.NameKey
		}
		q := tx.Where("university_id = ?", uniID).
			Where("id NOT IN (?)", tx.Model(&models.CollegeProgram{}).Select("course_id").Where("course_id IS NOT NULL"))
		if len(keys) > 0 {
			q = q.Where("name_key NOT IN ?", keys)
		}
		res := q.Delete(&models.Course{})
		if res.Error != nil {
			return res.Error
		}
		removed = int(res.RowsAffected)
		o := u.Official.Data()
		official(&o)
		return tx.Model(&models.University{}).Where("id = ?", uniID).Updates(map[string]any{
			"courses_from": o.Source, "courses_status": models.ReadReady, "courses_error": "", "courses_at": now,
			"courses_pages": datatypes.JSONSlice[string]{}, "official": datatypes.NewJSONType(o),
		}).Error
	})
	return removed, err
}
