// Package colleges holds College hunt's university directory and the rules
// for student profiles and shortlisted programs.
//
// universities.json is built from the Hipo university-domains-list
// (github.com/Hipo/university-domains-list), filtered to the six countries
// College hunt covers: name, country, state and website only.
package colleges

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

//go:embed universities.json
var directory []byte

type entry struct {
	Name    string `json:"name"`
	Country string `json:"country"`
	State   string `json:"state"`
	Website string `json:"website"`
}

// Directory returns the built-in universities.
func Directory() ([]models.University, error) {
	var es []entry
	if err := json.Unmarshal(directory, &es); err != nil {
		return nil, err
	}
	out := make([]models.University, 0, len(es))
	for _, e := range es {
		out = append(out, models.University{Name: e.Name, Country: e.Country, NameKey: Key(e.Name), State: e.State, Website: e.Website,
			SearchKey: SearchKey(e.Name, e.Country)})
	}
	return out, nil
}

// Key is a university name as stored for matching: lowercased, single spaces.
func Key(name string) string { return strings.Join(strings.Fields(strings.ToLower(name)), " ") }

// Seed adds the directory's universities that aren't in the database yet
// and refreshes their search keys. It does nothing once every row is there
// with a search key, so it's cheap at every start.
func Seed(ctx context.Context, db *gorm.DB) (int, error) {
	us, err := Directory()
	if err != nil {
		return 0, err
	}
	var n, unkeyed int64
	d := db.WithContext(ctx).Model(&models.University{})
	if err := d.Count(&n).Error; err != nil {
		return 0, err
	}
	if err := db.WithContext(ctx).Model(&models.University{}).Where("search_key = ''").Count(&unkeyed).Error; err != nil {
		return 0, err
	}
	if int(n) >= len(us) && unkeyed == 0 {
		return 0, nil
	}
	// The insert is thousands of rows long: don't print it as slow SQL.
	quiet := db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	res := quiet.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "country"}, {Name: "name_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"search_key"}),
	}).CreateInBatches(us, 500)
	return max(0, len(us)-int(n)), res.Error
}

var folds = strings.NewReplacer("ä", "a", "ö", "o", "ü", "u", "ß", "ss", "é", "e", "è", "e", "ê", "e", "á", "a", "à", "a",
	"â", "a", "í", "i", "ó", "o", "ô", "o", "ú", "u", "ç", "c", "ñ", "n", "’", "'", "-", " ", ",", " ", "(", " ", ")", " ", ".", " ")

// fold lowercases and drops accents and punctuation.
func fold(s string) string {
	return strings.Join(strings.Fields(folds.Replace(strings.ToLower(s))), " ")
}

// english turns common German words in university names into English, so
// "Technical University Munich" finds "Technische Universität München".
var english = strings.NewReplacer(
	"technische universitat", "technical university", "universitat", "university", "hochschule", "university of applied sciences",
	"fachhochschule", "university of applied sciences", "kunsthochschule", "art academy", "musikhochschule", "music academy",
	"munchen", "munich", "koln", "cologne", "nurnberg", "nuremberg", "hannover", "hanover", "frankfurt am main", "frankfurt",
	"braunschweig", "brunswick",
)

// SearchKey is what Search matches a university by.
func SearchKey(name, country string) string {
	k := fold(name)
	if country == "DE" {
		if en := english.Replace(k); en != k {
			k += " " + en
		}
	}
	return k
}

// stopWords are left out of searches ("University of Oxford" = "oxford university").
var stopWords = map[string]bool{"of": true, "the": true, "and": true, "for": true, "at": true, "in": true, "&": true}

// IsCountry reports whether College hunt covers a country code.
func IsCountry(c string) bool { return slices.Contains(models.CollegeCountries, c) }

// Search finds universities by name (any part), in any of the given
// countries (all six when none). Names that start with the query come first.
func Search(ctx context.Context, db *gorm.DB, q string, countries []string, limit int) ([]models.University, error) {
	out := []models.University{}
	tx, ok := nameFilter(db.WithContext(ctx).Model(&models.University{}), q, countries)
	if !ok {
		return out, nil
	}
	if err := tx.Order("name_key").Limit(limit).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("search universities: %w", err)
	}
	return out, nil
}

var likeEscape = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// nameFilter narrows universities (or a join on them) by name and country.
// ok is false when the query has only stop words.
func nameFilter(tx *gorm.DB, q string, countries []string) (*gorm.DB, bool) {
	q = Key(q)
	if len(countries) > 0 {
		tx = tx.Where("universities.country IN ?", countries)
	}
	if q == "" {
		return tx, true
	}
	words := 0
	for _, w := range strings.Fields(fold(q)) {
		if stopWords[w] {
			continue
		}
		tx = tx.Where("universities.search_key LIKE ?", "%"+likeEscape.Replace(w)+"%")
		words++
	}
	if words == 0 {
		return tx, false
	}
	return tx.Order(clause.Expr{SQL: "CASE WHEN universities.search_key LIKE ? THEN 0 ELSE 1 END", Vars: []any{likeEscape.Replace(fold(q)) + "%"}}), true
}

// fieldMatch is a SQL condition on courses matching any of the fields:
// every word of a field must be in the course's name or subject.
func fieldMatch(fields []string) (clause.Expr, bool) {
	return fieldMatchOn("courses.search_key", fields)
}

// fieldMatchOn is fieldMatch against another search_key column.
func fieldMatchOn(column string, fields []string) (clause.Expr, bool) {
	var parts []string
	var vars []any
	for _, f := range fields {
		var and []string
		for _, w := range strings.Fields(fold(f)) {
			if stopWords[w] {
				continue
			}
			and = append(and, column+" LIKE ?")
			vars = append(vars, "%"+likeEscape.Replace(w)+"%")
		}
		if len(and) > 0 {
			parts = append(parts, "("+strings.Join(and, " AND ")+")")
		}
	}
	if len(parts) == 0 {
		return clause.Expr{}, false
	}
	return clause.Expr{SQL: "(" + strings.Join(parts, " OR ") + ")", Vars: vars}, true
}

// UniversityHit is a search result with its course counts.
type UniversityHit struct {
	models.University
	// Courses is how many courses are known; FieldCourses how many match
	// the field filter; FieldDegrees how many of its Scorecard fields of
	// study (US) do.
	Courses      int `json:"courses"`
	FieldCourses int `json:"field_courses"`
	FieldDegrees int `json:"field_degrees"`
}

// SearchCatalog searches universities like Search. With fields, the
// universities whose known courses match one come first; the rest follow,
// since most course lists haven't been read yet.
func SearchCatalog(ctx context.Context, db *gorm.DB, q string, countries, fields []string, limit int) ([]UniversityHit, error) {
	var first []models.University
	match, hasField := fieldMatch(fields)
	if hasField {
		tx, ok := nameFilter(db.WithContext(ctx).Model(&models.University{}), q, countries)
		if ok {
			sub := db.Model(&models.Course{}).Select("1").Where("courses.university_id = universities.id").Where(match)
			fm, _ := fieldMatchOn("university_fields.search_key", fields)
			subFields := db.Model(&models.UniversityField{}).Select("1").Where("university_fields.university_id = universities.id").Where(fm)
			if err := tx.Where("EXISTS (?) OR EXISTS (?)", sub, subFields).Order("universities.name_key").Limit(limit).Find(&first).Error; err != nil {
				return nil, fmt.Errorf("search universities by field: %w", err)
			}
		}
	}
	rest, err := Search(ctx, db, q, countries, limit)
	if err != nil {
		return nil, err
	}
	seen := map[uint]bool{}
	hits := []UniversityHit{}
	for _, u := range append(first, rest...) {
		if !seen[u.ID] && len(hits) < limit {
			seen[u.ID] = true
			hits = append(hits, UniversityHit{University: u})
		}
	}
	if len(hits) == 0 {
		return hits, nil
	}
	ids := make([]uint, len(hits))
	for i, h := range hits {
		ids[i] = h.ID
	}
	var counts []struct {
		UniversityID uint
		N, F         int
	}
	sel := "university_id, count(*) AS n, 0 AS f"
	var vars []any
	if hasField {
		sel = "university_id, count(*) AS n, count(*) FILTER (WHERE " + match.SQL + ") AS f"
		vars = match.Vars
	}
	if err := db.WithContext(ctx).Model(&models.Course{}).Select(sel, vars...).Where("university_id IN ?", ids).
		Group("university_id").Scan(&counts).Error; err != nil {
		return nil, fmt.Errorf("count courses: %w", err)
	}
	by := map[uint][2]int{}
	for _, c := range counts {
		by[c.UniversityID] = [2]int{c.N, c.F}
	}
	for i := range hits {
		hits[i].Courses, hits[i].FieldCourses = by[hits[i].ID][0], by[hits[i].ID][1]
	}
	if hasField {
		fm, _ := fieldMatchOn("search_key", fields)
		var degrees []struct {
			UniversityID uint
			N            int
		}
		if err := db.WithContext(ctx).Model(&models.UniversityField{}).Select("university_id, count(*) AS n").
			Where("university_id IN ?", ids).Where(fm).Group("university_id").Scan(&degrees).Error; err != nil {
			return nil, fmt.Errorf("count fields of study: %w", err)
		}
		for _, d := range degrees {
			for i := range hits {
				if hits[i].ID == d.UniversityID {
					hits[i].FieldDegrees = d.N
				}
			}
		}
	}
	return hits, nil
}

// CourseFilter narrows a university's courses by words and fields.
func CourseFilter(tx *gorm.DB, q string, fields []string) *gorm.DB {
	for _, w := range strings.Fields(fold(Key(q))) {
		if !stopWords[w] {
			tx = tx.Where("courses.search_key LIKE ?", "%"+likeEscape.Replace(w)+"%")
		}
	}
	if m, ok := fieldMatch(fields); ok {
		tx = tx.Where(m)
	}
	return tx
}

// FieldOfStudyFilter narrows a university's Scorecard fields of study by
// words and fields, like CourseFilter.
func FieldOfStudyFilter(tx *gorm.DB, q string, fields []string) *gorm.DB {
	for _, w := range strings.Fields(fold(Key(q))) {
		if !stopWords[w] {
			tx = tx.Where("university_fields.search_key LIKE ?", "%"+likeEscape.Replace(w)+"%")
		}
	}
	if m, ok := fieldMatchOn("university_fields.search_key", fields); ok {
		tx = tx.Where(m)
	}
	return tx
}

// ByLink finds the directory's university whose website a page belongs
// to: the page's host or a parent domain of it (cs.stanford.edu belongs to
// stanford.edu). The longest matching domain wins.
// websiteHost pulls the host (without www.) out of a university's website.
// It is passed as a parameter: a literal ? would be read as a placeholder.
const websiteHost = `^https?://(www\.)?([^/:]+).*$`

func ByLink(ctx context.Context, db *gorm.DB, link string) (*models.University, error) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, nil
	}
	host := strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), "www.")
	labels := strings.Split(host, ".")
	var hosts []string
	for i := 0; i+2 <= len(labels); i++ {
		hosts = append(hosts, strings.Join(labels[i:], "."))
	}
	if len(hosts) == 0 {
		return nil, nil
	}
	var found []struct {
		models.University
		Host string
	}
	err = db.WithContext(ctx).Model(&models.University{}).
		Select("universities.*, regexp_replace(lower(website), ?, '\\2') AS host", websiteHost).
		Where("regexp_replace(lower(website), ?, '\\2') IN ?", websiteHost, hosts).
		Scan(&found).Error
	if err != nil || len(found) == 0 {
		return nil, err
	}
	best := found[0]
	for _, f := range found[1:] {
		if len(f.Host) > len(best.Host) || (len(f.Host) == len(best.Host) && f.ID < best.ID) {
			best = f
		}
	}
	return &best.University, nil
}
