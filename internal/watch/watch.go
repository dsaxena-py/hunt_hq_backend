// Package watch checks the job boards of companies users watch, every few
// minutes, and alerts them to new openings that match their roles.
package watch

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ingest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/boards"
	"gorm.io/gorm"
)

// MaxPerUser is how many companies one account can watch.
const MaxPerUser = 25

// maxAlertsPerCheck caps alerts from one check, so a board that reposts
// everything doesn't flood the user.
const maxAlertsPerCheck = 20

type Service struct {
	DB     *gorm.DB
	Boards *boards.Client
	Ingest *ingest.Service
	// AfterNew runs with the new jobs Hunt HQ can apply to itself (used to
	// prepare their applications).
	AfterNew func(userID uint, jobIDs []uint)
	// Seen gets every full read of a board (internal/ghost records which
	// postings are still open).
	Seen func(ctx context.Context, atsName, slug string, jobs []sources.Job, err error)

	mu       sync.Mutex
	checking map[uint]bool // watch IDs being checked
}

// Loop checks every watched board every interval until ctx ends.
func (s *Service) Loop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.CheckAll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type board struct{ ats, slug string }

// CheckAll checks every enabled watch, up to each user's plan limit (the
// oldest first). Each board is fetched once, however many users watch it.
func (s *Service) CheckAll(ctx context.Context) {
	var all []models.WatchedCompany
	if err := s.DB.WithContext(ctx).Where("enabled").Order("user_id, id").Find(&all).Error; err != nil {
		log.Printf("watch: list: %v", err)
		return
	}
	ps, err := plans.ForUsers(ctx, s.DB, nil)
	if err != nil {
		log.Printf("watch: plans: %v", err)
		return
	}
	var watches []models.WatchedCompany
	n := map[uint]int{}
	for _, w := range all {
		if p, ok := ps[w.UserID]; ok && n[w.UserID] < p.Limits.Watchlist {
			n[w.UserID]++
			watches = append(watches, w)
		}
	}
	byBoard := map[board][]models.WatchedCompany{}
	for _, w := range watches {
		b := board{w.ATS, w.Slug}
		byBoard[b] = append(byBoard[b], w)
	}
	work := make(chan []models.WatchedCompany)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ws := range work {
				fctx, cancel := context.WithTimeout(ctx, time.Minute)
				jobs, err := s.Boards.Fetch(fctx, ws[0].ATS, ws[0].Slug, "")
				cancel()
				s.seen(ctx, ws[0].ATS, ws[0].Slug, jobs, err)
				for _, w := range ws {
					if _, err := s.apply(ctx, w, jobs, err); err != nil {
						log.Printf("watch %d (%s/%s): %v", w.ID, w.ATS, w.Slug, err)
					}
				}
			}
		}()
	}
	for _, ws := range byBoard {
		select {
		case work <- ws:
		case <-ctx.Done():
		}
	}
	close(work)
	wg.Wait()
}

// ErrBusy means the company is being checked already.
var ErrBusy = errors.New("this company is being checked right now")

// Check fetches one watch's board now and returns how many new matching
// openings were found.
func (s *Service) Check(ctx context.Context, w models.WatchedCompany) (int, error) {
	jobs, err := s.Boards.Fetch(ctx, w.ATS, w.Slug, w.Name)
	s.seen(ctx, w.ATS, w.Slug, jobs, err)
	return s.apply(ctx, w, jobs, err)
}

func (s *Service) seen(ctx context.Context, atsName, slug string, jobs []sources.Job, err error) {
	if s.Seen != nil {
		s.Seen(ctx, atsName, slug, jobs, err)
	}
}

func (s *Service) claim(id uint) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checking == nil {
		s.checking = map[uint]bool{}
	}
	if s.checking[id] {
		return false
	}
	s.checking[id] = true
	return true
}

func (s *Service) release(id uint) {
	s.mu.Lock()
	delete(s.checking, id)
	s.mu.Unlock()
}

// apply stores the board's matching openings for one watch, records the
// check, and alerts the user to new ones.
func (s *Service) apply(ctx context.Context, w models.WatchedCompany, jobs []sources.Job, fetchErr error) (int, error) {
	if !s.claim(w.ID) {
		return 0, ErrBusy
	}
	defer s.release(w.ID)
	db := s.DB.WithContext(ctx)
	now := time.Now()
	if fetchErr != nil {
		msg := "Couldn't reach the job board; we'll try again soon."
		if errors.Is(fetchErr, boards.ErrNotFound) {
			msg = "We couldn't find this job board. Check the link."
		}
		db.Model(&models.WatchedCompany{}).Where("id = ?", w.ID).
			Updates(map[string]any{"last_checked_at": now, "last_error": msg})
		return 0, fetchErr
	}
	keywords, err := Keywords(ctx, s.DB, w)
	if err != nil {
		return 0, err
	}
	var matches []sources.Job
	for _, j := range jobs {
		j.Company = w.Name
		if Match(j.Title, j.Location, j.IsRemote, keywords, w.Location) {
			matches = append(matches, j)
		}
	}
	created, err := s.Ingest.StoreFromWatch(ctx, w.UserID, w.ID, matches)
	if err != nil {
		return 0, err
	}
	err = db.Model(&models.WatchedCompany{}).Where("id = ?", w.ID).Updates(map[string]any{
		"last_checked_at": now, "last_error": "", "openings": len(matches), "seeded": true,
	}).Error
	if err != nil {
		return 0, err
	}
	if !w.Seeded {
		// The first check finds what is already open: store it, but don't alert.
		return 0, nil
	}
	var auto []uint
	for i, j := range created {
		if j.ApplyRoute == models.ApplyRouteAuto {
			auto = append(auto, j.ID)
		}
		if i >= maxAlertsPerCheck {
			continue
		}
		id := j.ID
		body := "Posted on their careers page"
		if j.Location != "" {
			body = j.Location + " · " + body
		}
		a := models.Alert{
			UserID: w.UserID, Kind: models.AlertNewJob, JobID: &id,
			Title: fmt.Sprintf("New at %s: %s", w.Name, j.Title), Body: body,
			Link: fmt.Sprintf("/jobs/%d", j.ID), Logo: j.CompanyLogo,
		}
		if err := db.Create(&a).Error; err != nil {
			log.Printf("watch %d: alert: %v", w.ID, err)
		}
	}
	if len(auto) > 0 && s.AfterNew != nil {
		s.AfterNew(w.UserID, auto)
	}
	return len(created), nil
}

// Keywords are the roles a watch matches: its own, or else the roles of the
// user's searches and the target titles in their profile.
func Keywords(ctx context.Context, db *gorm.DB, w models.WatchedCompany) ([]string, error) {
	if k := splitList(w.Keywords); len(k) > 0 {
		return k, nil
	}
	var roles []string
	if err := db.WithContext(ctx).Model(&models.SearchQuery{}).
		Where("user_id = ? AND enabled AND role <> ''", w.UserID).Pluck("role", &roles).Error; err != nil {
		return nil, err
	}
	var p models.Profile
	if err := db.WithContext(ctx).Where("user_id = ?", w.UserID).Limit(1).Find(&p).Error; err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, r := range append(roles, p.TargetTitles...) {
		k := strings.ToLower(strings.TrimSpace(r))
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var nonWord = regexp.MustCompile(`[^a-z0-9+#]+`)

func words(s string) []string {
	s = strings.ReplaceAll(strings.ToLower(s), "-", "")
	return strings.Fields(nonWord.ReplaceAllString(s, " "))
}

// Match reports whether a posting fits: every word of one keyword starts a
// word of the title (no keywords match everything), and the location
// contains loc ("remote" also matches remote jobs).
func Match(title, location string, isRemote bool, keywords []string, loc string) bool {
	if loc = strings.ToLower(strings.TrimSpace(loc)); loc != "" {
		ok := strings.Contains(strings.ToLower(location), loc) || (loc == "remote" && isRemote)
		if !ok {
			return false
		}
	}
	if len(keywords) == 0 {
		return true
	}
	tw := words(title)
	for _, k := range keywords {
		kw := words(k)
		if len(kw) == 0 {
			continue
		}
		all := true
		for _, w := range kw {
			found := false
			for _, t := range tw {
				if strings.HasPrefix(t, w) {
					found = true
					break
				}
			}
			if !found {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}
