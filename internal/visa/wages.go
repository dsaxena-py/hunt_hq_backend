package visa

import (
	"context"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Pay below or above these is a typo in the filing, not a yearly wage.
const (
	minYearly = 15_000
	maxYearly = 2_000_000
)

// Annual turns an LCA wage ("$125,000.00", "Year") into yearly pay, or 0
// when it can't be read.
func Annual(rate, unit string) int {
	rate = strings.NewReplacer("$", "", ",", "", " ", "").Replace(rate)
	v, err := strconv.ParseFloat(rate, 64)
	if err != nil || v <= 0 {
		return 0
	}
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(unit), "-", "")) {
	case "year", "yr", "":
	case "month", "mth":
		v *= 12
	case "biweekly", "biweek":
		v *= 26
	case "week", "wk":
		v *= 52
	case "hour", "hr":
		v *= 2080
	default:
		return 0
	}
	if v < minYearly || v > maxYearly {
		return 0
	}
	return int(math.Round(v))
}

var titleSpaces = regexp.MustCompile(`\s+`)

// normTitle is how titles are stored: upper case, single spaces.
func normTitle(t string) string {
	return titleSpaces.ReplaceAllString(strings.ToUpper(strings.TrimSpace(t)), " ")
}

// MaxWageTitles caps how many titles per employer are stored (the most
// filed ones), so one huge employer doesn't fill the table.
const MaxWageTitles = 200

// minWageFilings: a title needs this many filings to get its own row.
const minWageFilings = 1

func percentile(sorted []int, p float64) int {
	if len(sorted) == 0 {
		return 0
	}
	i := p * float64(len(sorted)-1)
	lo := int(math.Floor(i))
	hi := int(math.Ceil(i))
	v := float64(sorted[lo]) + (float64(sorted[hi])-float64(sorted[lo]))*(i-float64(lo))
	return int(math.Round(v))
}

// Summarize builds a wage row from yearly amounts.
func Summarize(key, title, fiscalYear string, wages []int) models.H1BWage {
	s := append([]int(nil), wages...)
	sort.Ints(s)
	return models.H1BWage{
		NameKey: key, Title: title, FiscalYear: fiscalYear, Filings: len(s),
		Min: s[0], P25: percentile(s, 0.25), Median: percentile(s, 0.5), P75: percentile(s, 0.75), Max: s[len(s)-1],
	}
}

func (c Counts) wageRows(fiscalYear string) []models.H1BWage {
	var rows []models.H1BWage
	for key, e := range c {
		titles := make([]string, 0, len(e.wages))
		for t, w := range e.wages {
			if t != "" && len(w) >= minWageFilings {
				titles = append(titles, t)
			}
		}
		sort.Slice(titles, func(i, j int) bool {
			a, b := len(e.wages[titles[i]]), len(e.wages[titles[j]])
			if a != b {
				return a > b
			}
			return titles[i] < titles[j]
		})
		if len(titles) > MaxWageTitles {
			titles = titles[:MaxWageTitles]
		}
		if all := e.wages[""]; len(all) > 0 {
			rows = append(rows, Summarize(key, "", fiscalYear, all))
		}
		for _, t := range titles {
			rows = append(rows, Summarize(key, t, fiscalYear, e.wages[t]))
		}
	}
	return rows
}

func (c Counts) saveWages(ctx context.Context, db *gorm.DB, fiscalYear string) error {
	rows := c.wageRows(fiscalYear)
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Titles an employer no longer files for go with the old data.
		for i := 0; i < len(keys); i += 1000 {
			end := min(i+1000, len(keys))
			if err := tx.Where("name_key IN ?", keys[i:end]).Delete(&models.H1BWage{}).Error; err != nil {
				return err
			}
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "name_key"}, {Name: "title"}},
			DoUpdates: clause.AssignmentColumns([]string{"updated_at", "fiscal_year", "filings", "min", "p25", "median", "p75", "max"}),
		}).CreateInBatches(&rows, 1000).Error
	})
}

// Words that don't tell titles apart, and short forms written out.
var (
	titleStop = map[string]bool{"OF": true, "AND": true, "THE": true, "FOR": true, "IN": true, "A": true, "AN": true, "TO": true, "AT": true}
	titleLong = map[string]string{
		"SR": "SENIOR", "JR": "JUNIOR", "ENGR": "ENGINEER", "ENG": "ENGINEER", "MGR": "MANAGER", "MNGR": "MANAGER",
		"DEV": "DEVELOPER", "ASSOC": "ASSOCIATE", "ASST": "ASSISTANT", "SPEC": "SPECIALIST", "ADMIN": "ADMINISTRATOR",
		"PROG": "PROGRAMMER", "SW": "SOFTWARE", "TECH": "TECHNICAL", "MGMT": "MANAGEMENT",
		"1": "I", "2": "II", "3": "III", "4": "IV",
	}
	titleSplit = regexp.MustCompile(`[^A-Z0-9]+`)
)

func titleWords(t string) map[string]bool {
	out := map[string]bool{}
	for _, w := range titleSplit.Split(strings.ToUpper(t), -1) {
		if w == "" || titleStop[w] {
			continue
		}
		if l, ok := titleLong[w]; ok {
			w = l
		}
		out[w] = true
	}
	return out
}

// TitleSimilarity is the share of words two job titles have in common (0-1).
func TitleSimilarity(a, b string) float64 {
	wa, wb := titleWords(a), titleWords(b)
	if len(wa) == 0 || len(wb) == 0 {
		return 0
	}
	common := 0
	for w := range wa {
		if wb[w] {
			common++
		}
	}
	return float64(common) / float64(len(wa)+len(wb)-common)
}

// similarTitle is how close a filed title must be to count as similar.
const similarTitle = 0.5

// Wages returns an employer's H-1B pay for titles like title (the closest
// first, at most n) and for all its filings (nil without data). With an
// empty title it returns the most filed titles.
func Wages(ctx context.Context, db *gorm.DB, key, title string, n int) ([]models.H1BWage, *models.H1BWage, error) {
	if key == "" {
		return nil, nil, nil
	}
	var rows []models.H1BWage
	if err := db.WithContext(ctx).Where("name_key = ?", key).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	var all *models.H1BWage
	type scored struct {
		w models.H1BWage
		s float64
	}
	var list []scored
	for _, r := range rows {
		if r.Title == "" {
			r := r
			all = &r
			continue
		}
		s := 1.0
		if title != "" {
			s = TitleSimilarity(title, r.Title)
			if s < similarTitle {
				continue
			}
		}
		list = append(list, scored{r, s})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].s != list[j].s {
			return list[i].s > list[j].s
		}
		if list[i].w.Filings != list[j].w.Filings {
			return list[i].w.Filings > list[j].w.Filings
		}
		return list[i].w.Title < list[j].w.Title
	})
	out := []models.H1BWage{}
	for _, s := range list {
		if len(out) == n {
			break
		}
		out = append(out, s.w)
	}
	return out, all, nil
}
