package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/jsearch"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// standIn answers JSearch searches: "software engineer in New York, NY"
// has two full pages, "data analyst in Bangalore" (country in) three jobs,
// anything else one job. It records each request.
type standIn struct {
	mu   sync.Mutex
	reqs []string
}

func (s *standIn) handler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.mu.Lock()
	s.reqs = append(s.reqs, q.Get("country")+"|"+q.Get("query")+"|"+q.Get("cursor")+"|"+q.Get("date_posted"))
	s.mu.Unlock()
	posted := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	job := func(id, title, city, country string, salary float64) map[string]any {
		return map[string]any{
			"job_id": id, "job_title": title, "employer_name": "Co " + id, "job_publisher": "LinkedIn",
			"job_apply_link": "https://www.linkedin.com/jobs/" + id, "job_city": city, "job_location": city,
			"job_country": country, "job_posted_at_datetime_utc": posted,
			"job_min_salary": salary, "job_max_salary": salary, "job_salary_period": "YEAR",
			"job_employment_type": "Full-time",
		}
	}
	var jobs []map[string]any
	cursor := ""
	switch {
	case q.Get("query") == "software engineer in New York, NY" && q.Get("cursor") == "":
		for i := range 10 {
			jobs = append(jobs, job(fmt.Sprintf("ny1-%d", i), "Software Engineer", "New York", "US", float64(100000+i*10000)))
		}
		cursor = "page2"
	case q.Get("query") == "software engineer in New York, NY" && q.Get("cursor") == "page2":
		for i := range 10 {
			title := "Backend Engineer"
			if i == 0 {
				title = "Senior Data Analyst"
			}
			jobs = append(jobs, job(fmt.Sprintf("ny2-%d", i), title, "Brooklyn", "US", 120000))
		}
		cursor = "page3"
	case q.Get("query") == "data analyst in Bangalore" && q.Get("country") == "in":
		for i := range 3 {
			jobs = append(jobs, job(fmt.Sprintf("blr-%d", i), "Data Analyst", "Bengaluru", "IN", 1200000))
		}
	default:
		jobs = append(jobs, job("x-"+strings.ReplaceAll(q.Get("query"), " ", "-"), "Product Designer", "Tulsa", "US", 90000))
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "OK", "data": map[string]any{"jobs": jobs, "cursor": cursor}})
}

func poolDB(t *testing.T) *gorm.DB {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := gorm.Open(postgres.Open(url), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(models.All()...); err != nil {
		t.Fatal(err)
	}
	db.Exec("TRUNCATE users, jobs, search_queries, workday_companies, expired_jobs, postings, pool_queries, posting_hits, jsearch_usages, fetch_runs RESTART IDENTITY CASCADE")
	return db
}

func TestPoolRun(t *testing.T) {
	db := poolDB(t)
	api := &standIn{}
	srv := httptest.NewServer(http.HandlerFunc(api.handler))
	defer srv.Close()
	js := jsearch.New("test")
	js.BaseURL = srv.URL
	s := &Service{DB: db, JSearch: js, JobMaxAgeDays: 10, Budget: Budget{Daily: 100, Monthly: 1000, Reserve: 10, MaxPages: 2}}
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	user := func(email string, trialEnds time.Time, searches ...models.SearchQuery) uint {
		u := models.User{Email: email, PasswordHash: "x", TrialEndsAt: &trialEnds}
		must(db.Create(&u).Error)
		for _, q := range searches {
			q.UserID, q.Enabled = u.ID, true
			if q.Country == "" {
				q.Country = "us"
			}
			if q.WorkSite == "" {
				q.WorkSite = models.WorkSiteAny
			}
			q.Query, q.DatePosted, q.NumPages = q.Role, "3days", 1
			must(db.Create(&q).Error)
		}
		return u.ID
	}
	soon := time.Now().Add(48 * time.Hour)
	a := user("a@example.com", soon, models.SearchQuery{Role: "Software Engineer", Location: "New York"})
	min := 150000
	b := user("b@example.com", soon, models.SearchQuery{Role: "Sr. SWE", Location: "Brooklyn, NY", SalaryMin: &min})
	c := user("c@example.com", soon, models.SearchQuery{Role: "Data Analyst", Location: "Bengaluru", Country: "in"})
	// Trial over: the Free plan covers one search, so the second waits.
	free := user("ended@example.com", time.Now().Add(-time.Hour),
		models.SearchQuery{Role: "Software Engineer", Location: "New York"},
		models.SearchQuery{Role: "Plumber", Location: "Austin"})

	count := func(userID uint) int64 {
		var n int64
		must(db.Model(&models.Job{}).Where("user_id = ?", userID).Count(&n).Error)
		return n
	}

	s.RunScheduled(ctx)
	// One shared NYC search (2 pages: page 1 was all new) and one Bangalore search.
	if len(api.reqs) != 3 {
		t.Fatalf("requests = %v, want 3", api.reqs)
	}
	if count(free) == 0 {
		t.Error("a Free user's first search should still be matched from the pool")
	}
	if !strings.HasSuffix(api.reqs[0], "|week") {
		t.Errorf("a first run looks back a week: %v", api.reqs[0])
	}
	if n := count(a); n != 20 {
		t.Errorf("user a has %d jobs, want 20", n)
	}
	// b wants $150k+: ny1-5..9 (150k-190k).
	if n := count(b); n != 5 {
		t.Errorf("user b has %d jobs, want 5", n)
	}
	if n := count(c); n != 3 {
		t.Errorf("user c has %d jobs, want 3", n)
	}
	var used models.JSearchUsage
	must(db.First(&used).Error)
	if used.Requests != 3 || used.Reserve != 0 {
		t.Errorf("usage = %+v", used)
	}

	// Straight away again: nothing is due, nothing new.
	s.RunScheduled(ctx)
	if len(api.reqs) != 3 || count(a) != 20 {
		t.Errorf("second run: %d requests, a has %d jobs", len(api.reqs), count(a))
	}

	// A new user's search shares the NYC postings without a request.
	d := user("d@example.com", soon)
	q := models.SearchQuery{UserID: d, Role: "Software Engineer", Location: "Manhattan", Country: "us", WorkSite: "any", Query: "x", DatePosted: "week", NumPages: 1, Enabled: true}
	must(db.Create(&q).Error)
	s.MatchNow(d, q.ID)
	if len(api.reqs) != 3 || count(d) != 20 {
		t.Errorf("shared search: %d requests, d has %d jobs", len(api.reqs), count(d))
	}
	// A brand-new search gets up to three pages from the reserve; Tulsa has
	// one short page, so it stops after one request.
	q2 := models.SearchQuery{UserID: d, Role: "Product Designer", Location: "Tulsa, OK", Country: "us", WorkSite: "any", Query: "x", DatePosted: "week", NumPages: 1, Enabled: true}
	must(db.Create(&q2).Error)
	s.MatchNow(d, q2.ID)
	if len(api.reqs) != 4 || count(d) != 21 {
		t.Errorf("new search: %d requests, d has %d jobs", len(api.reqs), count(d))
	}
	must(db.First(&used).Error)
	if used.Requests != 4 || used.Reserve != 1 {
		t.Errorf("usage after reserve = %+v", used)
	}
	// A search whose title words match a posting found by another search,
	// in the same place, gets it without any request (reserve off).
	s.Budget.Reserve = 0
	q3 := models.SearchQuery{UserID: d, Role: "Data Analyst", Location: "New York", Country: "us", WorkSite: "any", Query: "x", DatePosted: "week", NumPages: 1, Enabled: true}
	must(db.Create(&q3).Error)
	s.MatchNow(d, q3.ID)
	if len(api.reqs) != 4 || count(d) != 21 {
		// "Senior Data Analyst" in Brooklyn is already on d's board from the NYC search.
		t.Errorf("title match: %d requests, d has %d jobs", len(api.reqs), count(d))
	}
	var analyst models.Job
	must(db.Where("user_id = ? AND title = ?", d, "Senior Data Analyst").First(&analyst).Error)

	// Budget: with the day's budget spent, a due search waits.
	s.Budget = Budget{Daily: 4, Monthly: 1000, Reserve: 0, MaxPages: 2}
	must(db.Model(&models.PoolQuery{}).Where("1 = 1").Update("last_run_at", time.Now().Add(-5*time.Hour)).Error)
	s.RunScheduled(ctx)
	if len(api.reqs) != 4 {
		t.Errorf("over budget: %d requests", len(api.reqs))
	}

	// Old postings are deleted.
	must(db.Model(&models.Posting{}).Where("external_id LIKE 'blr-%'").Update("posted_at", time.Now().AddDate(0, 0, -11)).Error)
	n, err := s.DeleteOldPostings(ctx)
	must(err)
	if n != 3 {
		t.Errorf("deleted %d old postings, want 3", n)
	}
	var hits int64
	must(db.Model(&models.PostingHit{}).Count(&hits).Error)
	if hits != 21 { // 20 NYC + 1 Tulsa
		t.Errorf("hits left = %d", hits)
	}
}
