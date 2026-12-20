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

// Search finds universities by name (any part), optionally in one country.
// Names that start with the query come first.
func Search(ctx context.Context, db *gorm.DB, q, country string, limit int) ([]models.University, error) {
	q = Key(q)
	out := []models.University{}
	tx := db.WithContext(ctx).Model(&models.University{})
	if country != "" {
		tx = tx.Where("country = ?", country)
	}
	if q != "" {
		esc := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)
		words := 0
		for _, w := range strings.Fields(fold(q)) {
			if stopWords[w] {
				continue
			}
			tx = tx.Where("search_key LIKE ?", "%"+esc.Replace(w)+"%")
			words++
		}
		if words == 0 {
			return out, nil
		}
		tx = tx.Order(clause.Expr{SQL: "CASE WHEN search_key LIKE ? THEN 0 ELSE 1 END", Vars: []any{esc.Replace(fold(q)) + "%"}})
	}
	err := tx.Order("name_key").Limit(limit).Find(&out).Error
	if err != nil {
		return nil, fmt.Errorf("search universities: %w", err)
	}
	return out, nil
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
