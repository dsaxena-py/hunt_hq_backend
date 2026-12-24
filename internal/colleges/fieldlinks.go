package colleges

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// FieldLinkRow is a line of a program-links file: a university's own page
// for a program in a field of study (a 4-digit CIP code) at a level.
type FieldLinkRow struct {
	UniversityID uint
	CIP          string
	Level        string
	URL          string
}

// ReadFieldLinks reads a CSV with the columns university_id, cip, level
// and link. CIP codes may be written 11.0701 or 1107; only the first four
// digits count (College Scorecard's fields).
func ReadFieldLinks(r io.Reader) ([]FieldLinkRow, error) {
	var out []FieldLinkRow
	var bad error
	line := 1
	err := csvRows(r, []string{"university_id", "cip", "level", "link"}, func(row map[string]string) {
		line++
		if bad != nil {
			return
		}
		id, err := strconv.ParseUint(strings.TrimSpace(row["university_id"]), 10, 32)
		if err != nil {
			bad = fmt.Errorf("line %d: university_id %q isn't a number", line, row["university_id"])
			return
		}
		cip := strings.ReplaceAll(strings.TrimSpace(row["cip"]), ".", "")
		if len(cip) < 4 {
			bad = fmt.Errorf("line %d: cip %q is too short", line, row["cip"])
			return
		}
		level := strings.ToLower(strings.TrimSpace(row["level"]))
		if level != "bachelor" && level != "master" && level != "phd" {
			bad = fmt.Errorf("line %d: level %q must be bachelor, master or phd", line, row["level"])
			return
		}
		out = append(out, FieldLinkRow{UniversityID: uint(id), CIP: cip[:4], Level: level, URL: strings.TrimSpace(row["link"])})
	})
	if err == nil {
		err = bad
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// PageFetcher fetches a page (Fetcher.Fetch).
type PageFetcher func(ctx context.Context, url string) (*Page, error)

// LinksReport says what an import of program links did.
type LinksReport struct {
	Saved int
	// Skipped: link -> reason, for links that weren't saved.
	Skipped map[string]string
}

// onSite: the link is an https or http page on the university's site.
func onSite(link, website string) bool {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return false
	}
	want := websiteSite(website)
	return want != "" && site(strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")) == want
}

// ImportFieldLinks saves program links after checking each one: the
// university is in the directory, offers that field at that level (College
// Scorecard), and the page loads on the university's own site, after
// redirects. A link that fails is skipped, and one saved before is kept.
func ImportFieldLinks(ctx context.Context, db *gorm.DB, fetch PageFetcher, rows []FieldLinkRow, now time.Time) (LinksReport, error) {
	rep := LinksReport{Skipped: map[string]string{}}
	ids := map[uint]bool{}
	for _, r := range rows {
		ids[r.UniversityID] = true
	}
	idList := make([]uint, 0, len(ids))
	for id := range ids {
		idList = append(idList, id)
	}
	var unis []models.University
	if err := db.WithContext(ctx).Select("id", "website").Where("id IN ?", idList).Find(&unis).Error; err != nil {
		return rep, err
	}
	website := map[uint]string{}
	for _, u := range unis {
		website[u.ID] = u.Website
	}
	var fields []models.UniversityField
	if err := db.WithContext(ctx).Select("university_id", "c_ip", "level", "title").Where("university_id IN ?", idList).Find(&fields).Error; err != nil {
		return rep, err
	}
	offered := map[string]bool{}
	for _, f := range fields {
		offered[fmt.Sprintf("%d|%s|%s", f.UniversityID, f.CIP, f.Level)] = true
	}

	type job struct {
		row  FieldLinkRow
		link models.FieldLink
		err  error
	}
	var todo []*job
	seen := map[string]bool{}
	for _, r := range rows {
		key := fmt.Sprintf("%d|%s|%s|%s", r.UniversityID, r.CIP, r.Level, r.URL)
		if seen[key] {
			continue
		}
		seen[key] = true
		switch w, ok := website[r.UniversityID]; {
		case !ok:
			rep.Skipped[r.URL] = fmt.Sprintf("university %d isn't in the directory", r.UniversityID)
		case !offered[fmt.Sprintf("%d|%s|%s", r.UniversityID, r.CIP, r.Level)]:
			rep.Skipped[r.URL] = fmt.Sprintf("College Scorecard has no %s field %s for university %d", r.Level, r.CIP, r.UniversityID)
		case !onSite(r.URL, w):
			rep.Skipped[r.URL] = "not on the university's own site (" + w + ")"
		default:
			todo = append(todo, &job{row: r})
		}
	}

	// Check the pages, a few at a time.
	work := make(chan *job)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range work {
				cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				page, err := fetch(cctx, j.row.URL)
				cancel()
				switch {
				case err != nil:
					j.err = err
				case !onSite(page.URL, website[j.row.UniversityID]):
					j.err = errors.New("redirects off the university's site, to " + page.URL)
				default:
					j.link = models.FieldLink{UniversityID: j.row.UniversityID, CIP: j.row.CIP, Level: j.row.Level, URL: j.row.URL,
						Title: clip(collapse(page.Title), 200), CheckedAt: now}
				}
			}
		}()
	}
	for _, j := range todo {
		work <- j
	}
	close(work)
	wg.Wait()

	var save []models.FieldLink
	for _, j := range todo {
		if j.err != nil {
			rep.Skipped[j.row.URL] = j.err.Error()
			continue
		}
		save = append(save, j.link)
	}
	if len(save) > 0 {
		err := db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "university_id"}, {Name: "c_ip"}, {Name: "level"}, {Name: "url"}},
			DoUpdates: clause.AssignmentColumns([]string{"title", "checked_at"}),
		}).CreateInBatches(save, 200).Error
		if err != nil {
			return rep, err
		}
	}
	rep.Saved = len(save)
	return rep, nil
}
