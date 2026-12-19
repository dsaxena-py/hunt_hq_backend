package visa

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/xuri/excelize/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The LCA disclosure file's columns that are used.
const (
	colStatus   = "CASE_STATUS"
	colVisa     = "VISA_CLASS"
	colEmployer = "EMPLOYER_NAME"
	colTitle    = "JOB_TITLE"
	colCase     = "CASE_NUMBER"
	colWage     = "WAGE_RATE_OF_PAY_FROM"
	colWageUnit = "WAGE_UNIT_OF_PAY"
)

// Counts is H-1B filing counts by employer key.
type Counts map[string]*employer

type employer struct {
	names  map[string]int // spellings seen, to pick the most common
	total  int
	titles map[string]int
	// wages: yearly pay by title ("" for all the employer's filings).
	wages map[string][]int
}

// Add counts one filing.
func (c Counts) Add(name, title string) { c.AddWage(name, title, 0) }

// AddWage counts one filing with its yearly wage (0 when unknown).
func (c Counts) AddWage(name, title string, wage int) {
	k := Key(name)
	if k == "" {
		return
	}
	e := c[k]
	if e == nil {
		e = &employer{names: map[string]int{}, titles: map[string]int{}, wages: map[string][]int{}}
		c[k] = e
	}
	e.total++
	e.names[strings.TrimSpace(name)]++
	t := normTitle(title)
	if t != "" {
		e.titles[t]++
	}
	if wage > 0 {
		e.wages[""] = append(e.wages[""], wage)
		if t != "" {
			e.wages[t] = append(e.wages[t], wage)
		}
	}
}

// ReadFile adds the certified H-1B filings in an LCA disclosure file (.xlsx
// or .csv, as published by the Department of Labor) to c, and returns how
// many rows were counted. seen holds the case numbers counted so far, so a
// filing that appears in two files (or a file passed twice) counts once; it
// may be nil.
func (c Counts) ReadFile(path string, seen map[string]bool) (int, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".xlsx":
		return c.readXLSX(path, seen)
	case ".csv":
		f, err := os.Open(path)
		if err != nil {
			return 0, err
		}
		defer f.Close()
		return c.readCSV(f, seen)
	}
	return 0, fmt.Errorf("%s: use the .xlsx or .csv file", path)
}

func (c Counts) readCSV(r io.Reader, seen map[string]bool) (int, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	rows := rowReader{seen: seen}
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return rows.counted, err
		}
		if err := rows.row(c, rec); err != nil {
			return rows.counted, err
		}
	}
	return rows.counted, rows.done()
}

func (c Counts) readXLSX(path string, seen map[string]bool) (int, error) {
	f, err := excelize.OpenFile(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return 0, fmt.Errorf("%s: no sheets", path)
	}
	it, err := f.Rows(sheets[0]) // streams; the files have hundreds of thousands of rows
	if err != nil {
		return 0, err
	}
	defer it.Close()
	rows := rowReader{seen: seen}
	for it.Next() {
		rec, err := it.Columns()
		if err != nil {
			return rows.counted, err
		}
		if err := rows.row(c, rec); err != nil {
			return rows.counted, err
		}
	}
	if err := it.Error(); err != nil {
		return rows.counted, err
	}
	return rows.counted, rows.done()
}

// rowReader finds the header row, then counts certified H-1B rows.
type rowReader struct {
	cols    map[string]int
	seen    map[string]bool
	counted int
}

func (r *rowReader) row(c Counts, rec []string) error {
	if r.cols == nil {
		cols := map[string]int{}
		for i, h := range rec {
			cols[strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
		}
		for _, need := range []string{colStatus, colVisa, colEmployer} {
			if _, ok := cols[need]; !ok {
				return fmt.Errorf("missing column %s: is this an LCA disclosure file?", need)
			}
		}
		r.cols = cols
		return nil
	}
	get := func(col string) string {
		if i, ok := r.cols[col]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	if !strings.HasPrefix(strings.ToUpper(get(colStatus)), "CERTIFIED") ||
		strings.ToUpper(strings.ReplaceAll(get(colVisa), "-", "")) != "H1B" {
		return nil
	}
	if id := strings.ToUpper(get(colCase)); id != "" && r.seen != nil {
		if r.seen[id] {
			return nil
		}
		r.seen[id] = true
	}
	c.AddWage(get(colEmployer), get(colTitle), Annual(get(colWage), get(colWageUnit)))
	r.counted++
	return nil
}

func (r *rowReader) done() error {
	if r.cols == nil {
		return errors.New("the file is empty")
	}
	return nil
}

// Save stores the counts and wages for fiscalYear, replacing earlier data
// for the same employers. It returns how many employers were saved.
func (c Counts) Save(ctx context.Context, db *gorm.DB, fiscalYear string) (int, error) {
	n, err := c.saveCounts(ctx, db, fiscalYear)
	if err != nil {
		return n, err
	}
	return n, c.saveWages(ctx, db, fiscalYear)
}

func (c Counts) saveCounts(ctx context.Context, db *gorm.DB, fiscalYear string) (int, error) {
	rows := make([]models.SponsorEmployer, 0, len(c))
	for key, e := range c {
		rows = append(rows, models.SponsorEmployer{
			NameKey: key, Name: mostCommon(e.names), FiscalYear: fiscalYear,
			Filings: e.total, TopTitles: topTitles(e.titles, 5),
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].NameKey < rows[j].NameKey })
	err := db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"updated_at", "name", "fiscal_year", "filings", "top_titles"}),
	}).CreateInBatches(&rows, 500).Error
	return len(rows), err
}

func mostCommon(m map[string]int) string {
	best, n := "", -1
	for k, v := range m {
		if v > n || (v == n && k < best) {
			best, n = k, v
		}
	}
	return best
}

func topTitles(m map[string]int, n int) []models.TitleCount {
	out := make([]models.TitleCount, 0, len(m))
	for t, c := range m {
		out = append(out, models.TitleCount{Title: t, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Title < out[j].Title
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// Lookup returns filing history by company key for the given keys.
func Lookup(ctx context.Context, db *gorm.DB, keys []string) (map[string]*models.SponsorEmployer, error) {
	out := map[string]*models.SponsorEmployer{}
	uniq := map[string]bool{}
	var list []string
	for _, k := range keys {
		if k != "" && !uniq[k] {
			uniq[k] = true
			list = append(list, k)
		}
	}
	if len(list) == 0 {
		return out, nil
	}
	var rows []models.SponsorEmployer
	if err := db.WithContext(ctx).Where("name_key IN ?", list).Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		out[rows[i].NameKey] = &rows[i]
	}
	return out, nil
}

// Attach fills in Sponsor on each job from the filing data.
func Attach(ctx context.Context, db *gorm.DB, jobs []models.Job) error {
	keys := make([]string, len(jobs))
	for i, j := range jobs {
		keys[i] = j.CompanyKey
	}
	m, err := Lookup(ctx, db, keys)
	if err != nil {
		return err
	}
	for i := range jobs {
		jobs[i].Sponsor = m[jobs[i].CompanyKey]
	}
	return nil
}
