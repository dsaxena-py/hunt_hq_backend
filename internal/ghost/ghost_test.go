package ghost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
)

func TestEvergreen(t *testing.T) {
	yes := []struct{ title, desc string }{
		{"Software Engineer - Talent Pool", ""},
		{"General Application", ""},
		{"Engineer", "We are building a pipeline of candidates for future openings on our team."},
		{"Engineer", "This is an evergreen requisition. Apply and we'll reach out."},
		{"Nurse", "We are always accepting applications for this role."},
		{"Analyst", "Please note there are no current openings; this posting is for future hiring needs."},
		{"Analyst", "This is not an active opening. Positions may not be immediately available."},
	}
	for _, c := range yes {
		if Evergreen(c.title, c.desc) == "" {
			t.Errorf("Evergreen(%q, %q) = \"\", want a quote", c.title, c.desc)
		}
	}
	no := []struct{ title, desc string }{
		{"Software Engineer", "Build payments. Not the right fit? Join our talent community to hear about new roles."},
		{"Data Engineer", "You will design pipelines for our data platform. We are looking for strong SQL skills."},
		{"Product Manager", "We're hiring now for this role and plan to start interviews next week."},
	}
	for _, c := range no {
		if q := Evergreen(c.title, c.desc); q != "" {
			t.Errorf("Evergreen(%q, %q) = %q, want none", c.title, c.desc, q)
		}
	}
	q := Evergreen("Engineer", "Great team. We are always looking for talented engineers. Benefits include lunch.")
	if q != "We are always looking for talented engineers." {
		t.Errorf("quote = %q", q)
	}
}

func board(link string) models.Job {
	return models.Job{Company: "Acme", ApplyLink: link, ApplyRoute: models.ApplyRouteAuto, Source: "jsearch"}
}

func TestRef(t *testing.T) {
	a, s, id, ok := Ref(board("https://job-boards.greenhouse.io/acme/jobs/42"))
	if !ok || a != "greenhouse" || s != "acme" || id != "42" {
		t.Errorf("Ref = %q %q %q %v", a, s, id, ok)
	}
	// A board link that isn't the employer's own (manual route) doesn't count.
	j := board("https://job-boards.greenhouse.io/acme/jobs/42")
	j.ApplyRoute = models.ApplyRouteManual
	if _, _, _, ok := Ref(j); ok {
		t.Error("manual route with a jsearch source should not count")
	}
	// Jobs found on a watched board do.
	j.Source = "lever"
	j.ApplyLink = "https://jobs.lever.co/acme/0a1b2c3d-1111-2222-3333-444455556666"
	if _, _, _, ok := Ref(j); !ok {
		t.Error("lever-sourced job should count")
	}
	if _, _, _, ok := Ref(board("https://www.linkedin.com/jobs/view/1")); ok {
		t.Error("linkedin link should not count")
	}
}

func TestAssess(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ptr := func(t time.Time) *time.Time { return &t }
	empty := facts{openings: map[[3]string]models.BoardOpening{}, firstSeen: map[string]time.Time{}, company: map[[2]string]*models.Forecast{}}

	j := board("https://www.linkedin.com/jobs/view/1")
	j.PostedAt = ptr(now.Add(-2 * 24 * time.Hour))
	f := assess(j, now, empty)
	if f.Level != models.FreshOK || *f.DaysOpen != 2 || len(f.Signals) != 1 || !f.Signals[0].Good {
		t.Errorf("fresh job: %+v", f)
	}

	j.PostedAt = ptr(now.Add(-45 * 24 * time.Hour))
	if f := assess(j, now, empty); f.Level != models.FreshCaution {
		t.Errorf("45 days: %s", f.Level)
	}
	j.EvergreenQuote = "We are always hiring."
	if f := assess(j, now, empty); f.Level != models.FreshGhost {
		t.Errorf("old + evergreen: %s", f.Level)
	}

	// Re-posted: first seen in the pool long before its posted date.
	r := board("https://www.linkedin.com/jobs/view/2")
	r.DedupeKey = "k"
	r.PostedAt = ptr(now.Add(-3 * 24 * time.Hour))
	fr := empty
	fr.firstSeen = map[string]time.Time{"k": now.Add(-40 * 24 * time.Hour)}
	if f := assess(r, now, fr); f.Level != models.FreshCaution || f.Signals[len(f.Signals)-1].Code != "reposted" {
		t.Errorf("reposted: %+v", f)
	}

	// A rarely answering employer adds a little.
	r.Replies = &models.ReplyStats{Enough: true, Applications: 20, Replies: 1}
	if f := assess(r, now, fr); f.Level != models.FreshCaution || len(f.Signals) != 3 {
		t.Errorf("reposted + rare replies: %+v", f)
	}

	// The board took it down: closed, whatever else.
	g := board("https://job-boards.greenhouse.io/acme/jobs/42")
	g.PostedAt = ptr(now.Add(-5 * 24 * time.Hour))
	fc := empty
	fc.openings = map[[3]string]models.BoardOpening{{"greenhouse", "acme", "42"}: {ClosedAt: ptr(now.Add(-24 * time.Hour)), LastSeen: now.Add(-25 * time.Hour)}}
	f = assess(g, now, fc)
	if f.Level != models.FreshClosed || f.Listed == nil || *f.Listed || f.Forecast != nil {
		t.Errorf("closed: %+v", f)
	}

	// Still listed, with a company forecast.
	fc.openings[[3]string{"greenhouse", "acme", "42"}] = models.BoardOpening{LastSeen: now.Add(-time.Hour)}
	fc.company = map[[2]string]*models.Forecast{{"greenhouse", "acme"}: {MedianDays: 30, Closed: 8, Scope: "company"}}
	fc.all = &models.Forecast{MedianDays: 50, Closed: 100, Scope: "all"}
	f = assess(g, now, fc)
	if f.Level != models.FreshOK || f.Listed == nil || !*f.Listed || f.Forecast == nil || f.Forecast.Scope != "company" || *f.Forecast.DaysLeft != 25 || f.Forecast.Soon {
		t.Errorf("listed: %+v forecast %+v", f, f.Forecast)
	}
	g.PostedAt = ptr(now.Add(-25 * 24 * time.Hour))
	if f := assess(g, now, fc); !f.Forecast.Soon || *f.Forecast.DaysLeft != 5 {
		t.Errorf("near the median: %+v", f.Forecast)
	}
	// Other jobs use every board's median.
	if f := assess(r, now, fc); f.Forecast == nil || f.Forecast.Scope != "all" {
		t.Errorf("all-board forecast: %+v", f.Forecast)
	}
}

type fakeBoards struct {
	jobs  []sources.Job
	err   error
	calls int
}

func (f *fakeBoards) Fetch(context.Context, string, string, string) ([]sources.Job, error) {
	f.calls++
	return f.jobs, f.err
}

func testDB(t *testing.T) *gorm.DB {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(models.All()...); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestRecordAndAttach(t *testing.T) {
	db := testDB(t)
	slug := "ghosttest"
	clean := func() {
		db.Where("slug LIKE ?", slug+"%").Delete(&models.BoardOpening{})
		db.Where("slug LIKE ?", slug+"%").Delete(&models.BoardCheck{})
	}
	clean()
	t.Cleanup(clean)
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	fb := &fakeBoards{}
	s := &Service{DB: db, Boards: fb, Now: func() time.Time { return now }}
	posted := now.Add(-10 * 24 * time.Hour)
	job := func(id string) sources.Job { return sources.Job{ExternalID: id, Title: "Engineer " + id, PostedAt: &posted} }

	if err := s.Record(ctx, "greenhouse", slug, []sources.Job{job("1"), job("2"), job("2")}, nil); err != nil {
		t.Fatal(err)
	}
	// An hour later, 2 is gone.
	now = now.Add(time.Hour)
	if err := s.Record(ctx, "greenhouse", slug, []sources.Job{job("1"), job("3")}, nil); err != nil {
		t.Fatal(err)
	}
	// A failed or empty read closes nothing.
	now = now.Add(time.Hour)
	if err := s.Record(ctx, "greenhouse", slug, nil, errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	if err := s.Record(ctx, "greenhouse", slug, []sources.Job{}, nil); err != nil {
		t.Fatal(err)
	}
	var rows []models.BoardOpening
	db.Where("slug = ?", slug).Order("external_id").Find(&rows)
	if len(rows) != 3 {
		t.Fatalf("rows = %d", len(rows))
	}
	if rows[0].ClosedAt != nil || rows[1].ClosedAt == nil || rows[2].ClosedAt != nil {
		t.Errorf("closed: %v %v %v", rows[0].ClosedAt, rows[1].ClosedAt, rows[2].ClosedAt)
	}
	if rows[0].PostedAt == nil || !rows[0].PostedAt.Equal(posted) {
		t.Errorf("posted_at = %v", rows[0].PostedAt)
	}
	var chk models.BoardCheck
	db.Where("slug = ?", slug).Take(&chk)
	if chk.OK || !chk.CheckedAt.Equal(now) {
		t.Errorf("check = %+v", chk)
	}

	link := func(id string) string { return "https://job-boards.greenhouse.io/" + slug + "/jobs/" + id }
	jobs := []models.Job{board(link("1")), board(link("2")), board(link("9"))}
	if err := s.Attach(ctx, jobs); err != nil {
		t.Fatal(err)
	}
	if l := jobs[0].Freshness.Listed; l == nil || !*l {
		t.Errorf("job 1 should be listed: %+v", jobs[0].Freshness)
	}
	if jobs[0].Freshness.DaysOpen == nil {
		t.Error("days open should come from the board's posted date")
	}
	if jobs[1].Freshness.Level != models.FreshClosed {
		t.Errorf("job 2: %+v", jobs[1].Freshness)
	}
	if jobs[2].Freshness.Listed != nil {
		t.Errorf("job 9 was never seen: %+v", jobs[2].Freshness)
	}

	// Forecast from a board with enough closed openings.
	fslug := slug + "-fc"
	var many []models.BoardOpening
	for i := range 6 {
		p := now.Add(-time.Duration(40+i) * 24 * time.Hour)
		c := p.Add(time.Duration(20+i) * 24 * time.Hour)
		many = append(many, models.BoardOpening{ATS: "lever", Slug: fslug, ExternalID: fmt.Sprintf("closed-%d-aaaa", i), PostedAt: &p, FirstSeen: p, LastSeen: c, ClosedAt: &c})
	}
	if err := db.Create(&many).Error; err != nil {
		t.Fatal(err)
	}
	lv := board("https://jobs.lever.co/" + fslug + "/open-0000-aaaa")
	lp := now.Add(-5 * 24 * time.Hour)
	lv.PostedAt = &lp
	one := []models.Job{lv}
	if err := s.Attach(ctx, one); err != nil {
		t.Fatal(err)
	}
	fc := one[0].Freshness.Forecast
	if fc == nil || fc.Scope != "company" || fc.Closed != 6 || fc.MedianDays < 22 || fc.MedianDays > 23 {
		t.Errorf("forecast = %+v", fc)
	}
}

func TestRefresh(t *testing.T) {
	db := testDB(t)
	slug := "ghostrefresh"
	clean := func() {
		db.Where("slug = ?", slug).Delete(&models.BoardOpening{})
		db.Where("slug = ?", slug).Delete(&models.BoardCheck{})
	}
	clean()
	t.Cleanup(clean)
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	fb := &fakeBoards{jobs: []sources.Job{{ExternalID: "7", Title: "Engineer"}}}
	s := &Service{DB: db, Boards: fb, Now: func() time.Time { return now }}
	j := board("https://job-boards.greenhouse.io/" + slug + "/jobs/7")
	for range 2 {
		if err := s.Refresh(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	if fb.calls != 1 {
		t.Errorf("calls = %d, want 1 (the second read is cached)", fb.calls)
	}
	now = now.Add(7 * time.Hour)
	if err := s.Refresh(ctx, j); err != nil {
		t.Fatal(err)
	}
	if fb.calls != 2 {
		t.Errorf("calls = %d after the cache expired", fb.calls)
	}
	// Jobs not on a readable board are never fetched.
	if err := s.Refresh(ctx, board("https://www.linkedin.com/jobs/view/1")); err != nil || fb.calls != 2 {
		t.Errorf("linkedin refresh: %v, calls %d", err, fb.calls)
	}
}
