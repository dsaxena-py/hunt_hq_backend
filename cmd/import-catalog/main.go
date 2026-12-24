// Command import-catalog loads official open data into the course catalog:
//
//	import-catalog -cricos      Australia: CRICOS courses (data.gov.au, CC BY 2.5 AU)
//	import-catalog -scorecard   US: College Scorecard institutions and fields of study
//	import-catalog -field-links data/field_links.csv
//	                            US: universities' own program pages for fields of
//	                            study (each is checked: it must load on the
//	                            university's site; run after -scorecard)
//
// Each source downloads its current files unless other copies are given
// (-cricos-institutions, -cricos-courses, -scorecard-institutions,
// -scorecard-fields: a path or URL; Scorecard files may be its zips). Run
// it again when a source publishes new data (CRICOS monthly, Scorecard a
// few times a year, with new file names: copy the links from
// collegescorecard.ed.gov/data); a run replaces what the last one imported.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/colleges"
	"github.com/dsaxena-py/hunt_hq_backend/internal/config"
	"github.com/dsaxena-py/hunt_hq_backend/internal/database"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

func main() {
	cricos := flag.Bool("cricos", false, "import CRICOS courses for Australian universities")
	cricosInst := flag.String("cricos-institutions", colleges.CRICOSInstitutionsURL, "CRICOS institutions CSV (path or URL)")
	cricosCourses := flag.String("cricos-courses", colleges.CRICOSCoursesURL, "CRICOS courses CSV (path or URL)")
	scorecard := flag.Bool("scorecard", false, "import College Scorecard figures and fields of study for US universities")
	scInst := flag.String("scorecard-institutions", colleges.ScorecardInstitutionsURL, "Scorecard institution data, CSV or zip (path or URL)")
	scFields := flag.String("scorecard-fields", colleges.ScorecardFieldsURL, "Scorecard field-of-study data, CSV or zip (path or URL)")
	fieldLinks := flag.String("field-links", "", "CSV of program pages for fields of study: university_id, cip, level, link (path or URL)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: import-catalog [-cricos] [-scorecard] [-field-links file.csv]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if !*cricos && !*scorecard && *fieldLinks == "" {
		flag.Usage()
		os.Exit(2)
	}
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	db, err := database.Connect(cfg.DB, false)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer database.Close(db)
	if err := database.Migrate(db); err != nil {
		log.Fatalf("migrate: %v", err)
	}
	ctx := context.Background()
	// The directory must be in place to match against.
	if _, err := colleges.Seed(ctx, db); err != nil {
		log.Fatalf("seed: %v", err)
	}

	if *cricos {
		inst, err := open(*cricosInst)
		if err != nil {
			log.Fatalf("cricos institutions: %v", err)
		}
		courses, err := open(*cricosCourses)
		if err != nil {
			log.Fatalf("cricos courses: %v", err)
		}
		data, err := colleges.ReadCRICOS(inst, courses)
		inst.Close()
		courses.Close()
		if err != nil {
			log.Fatalf("cricos: %v", err)
		}
		rep, err := colleges.ImportCRICOS(ctx, db, data, time.Now())
		if err != nil {
			log.Fatalf("cricos import: %v", err)
		}
		log.Printf("cricos: %d courses at %d universities (%d old courses removed); %d institutions with degrees aren't in the directory",
			rep.Courses, rep.Universities, rep.Removed, len(rep.Unmatched))
	}

	if *scorecard {
		if err := importScorecard(ctx, db, *scInst, *scFields); err != nil {
			log.Fatalf("scorecard: %v", err)
		}
	}

	if *fieldLinks != "" {
		f, err := open(*fieldLinks)
		if err != nil {
			log.Fatalf("field links: %v", err)
		}
		rows, err := colleges.ReadFieldLinks(f)
		f.Close()
		if err != nil {
			log.Fatalf("field links: %v", err)
		}
		fetch := colleges.NewFetcher()
		rep, err := colleges.ImportFieldLinks(ctx, db, fetch.Fetch, rows, time.Now())
		if err != nil {
			log.Fatalf("field links: %v", err)
		}
		for link, why := range rep.Skipped {
			log.Printf("field links: skipped %s: %s", link, why)
		}
		log.Printf("field links: %d of %d saved, %d skipped (listed above)", rep.Saved, len(rows), len(rep.Skipped))
	}
}

func importScorecard(ctx context.Context, db *gorm.DB, instSrc, fieldsSrc string) error {
	instFile, err := local(instSrc)
	if err != nil {
		return fmt.Errorf("institutions: %w", err)
	}
	defer instFile.done()
	r, err := colleges.OpenCSV(instFile.path)
	if err != nil {
		return fmt.Errorf("institutions: %w", err)
	}
	schools, err := colleges.ReadScorecardSchools(r)
	r.Close()
	if err != nil {
		return fmt.Errorf("institutions: %w", err)
	}
	m, unis, err := colleges.NewMatcher(ctx, db, "US")
	if err != nil {
		return err
	}
	byID := map[uint]models.University{}
	for _, u := range unis {
		byID[u.ID] = u
	}
	matched := colleges.ScorecardMatch(m, schools, byID)
	keep := map[string]bool{}
	for _, s := range matched {
		keep[s.UnitID] = true
	}
	log.Printf("scorecard: %d operating institutions, %d of our %d US universities matched", len(schools), len(matched), len(unis))

	fieldsFile, err := local(fieldsSrc)
	if err != nil {
		return fmt.Errorf("fields: %w", err)
	}
	defer fieldsFile.done()
	r, err = colleges.OpenCSV(fieldsFile.path)
	if err != nil {
		return fmt.Errorf("fields: %w", err)
	}
	fields, err := colleges.ReadScorecardFields(r, keep)
	r.Close()
	if err != nil {
		return fmt.Errorf("fields: %w", err)
	}
	rep, err := colleges.ImportScorecard(ctx, db, matched, fields, time.Now())
	if err != nil {
		return err
	}
	log.Printf("scorecard: %d universities updated, %d fields of study", rep.Universities, rep.Courses)
	return nil
}

// localFile is a source on disk; done removes it if it was downloaded.
type localFile struct {
	path string
	temp bool
}

func (f localFile) done() {
	if f.temp {
		os.Remove(f.path)
	}
}

// local downloads a URL to a temporary file (zips need random access).
func local(src string) (localFile, error) {
	if !strings.HasPrefix(src, "https://") && !strings.HasPrefix(src, "http://") {
		return localFile{path: src}, nil
	}
	body, err := open(src)
	if err != nil {
		return localFile{}, err
	}
	defer body.Close()
	f, err := os.CreateTemp("", "catalog-*")
	if err != nil {
		return localFile{}, err
	}
	if _, err := io.Copy(f, body); err != nil {
		f.Close()
		os.Remove(f.Name())
		return localFile{}, err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return localFile{}, err
	}
	return localFile{path: f.Name(), temp: true}, nil
}

// open reads a local file or downloads a URL.
func open(src string) (io.ReadCloser, error) {
	if !strings.HasPrefix(src, "https://") && !strings.HasPrefix(src, "http://") {
		return os.Open(src)
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	req, err := http.NewRequest(http.MethodGet, src, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "HuntHQ-catalog-import/1.0")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s: HTTP %d", src, res.StatusCode)
	}
	return res.Body, nil
}
