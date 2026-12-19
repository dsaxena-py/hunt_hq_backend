package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ghost"
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/offer"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
)

type fakeOfferAI struct{ got chan offer.PlanInput }

func (f fakeOfferAI) OfferPlan(_ context.Context, in offer.PlanInput) (*models.OfferPlan, error) {
	f.got <- in
	return &models.OfferPlan{Summary: "Ask for more base.", Asks: []models.OfferAsk{{Item: "Base", Ask: "USD 180,000", Why: "The H-1B median."}}, Email: "Hi [Recruiter],"}, nil
}

type fakeBoard struct{ jobs []sources.Job }

func (f fakeBoard) Fetch(context.Context, string, string, string) ([]sources.Job, error) {
	return f.jobs, nil
}

// Reply rates, freshness, "no reply yet" and the offer copilot.
func TestBatch4Routes(t *testing.T) {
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
	var users []models.User
	for i := range 4 {
		email := fmt.Sprintf("batch4-%d@example.com", i)
		db.Where("email = ?", email).Delete(&models.User{})
		u := models.User{Email: email, PasswordHash: "x"}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		users = append(users, u)
	}
	u := users[0]
	slug := "batch4board"
	clean := func() {
		for _, x := range users {
			for _, m := range []any{&models.Offer{}, &models.Job{}, &models.Profile{}} {
				db.Where("user_id = ?", x.ID).Delete(m)
			}
		}
		db.Where("slug = ?", slug).Delete(&models.BoardOpening{})
		db.Where("slug = ?", slug).Delete(&models.BoardCheck{})
		db.Where("name_key = ?", "batch4corp").Delete(&models.H1BWage{})
	}
	clean()
	t.Cleanup(func() {
		clean()
		for _, x := range users {
			db.Delete(&x)
		}
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	priv := r.Group("", func(c *gin.Context) {
		cur := u
		db.First(&cur, u.ID)
		handlers.SetUser(c, &cur)
	})
	gh := &ghost.Service{DB: db, Boards: fakeBoard{jobs: []sources.Job{{ExternalID: "77", Title: "Backend Engineer"}}}}
	jobs := &handlers.JobsHandler{DB: db, Ghost: gh}
	priv.GET("/jobs", jobs.List)
	priv.GET("/jobs/:id", jobs.Get)
	priv.PATCH("/jobs/:id", jobs.Update)
	priv.GET("/jobs/:id/freshness", jobs.Freshness)
	priv.GET("/companies/replies", jobs.Replies)
	got := make(chan offer.PlanInput, 1)
	offH := &handlers.OfferHandler{DB: db, Offer: &offer.Service{DB: db, AI: fakeOfferAI{got: got}}}
	priv.GET("/jobs/:id/offer", offH.Get)
	priv.PUT("/jobs/:id/offer", offH.Save)
	priv.PATCH("/jobs/:id/offer", offH.Result)
	priv.DELETE("/jobs/:id/offer", offH.Delete)
	priv.POST("/jobs/:id/offer/plan", offH.Plan)

	call := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	// Applications to Batch4 Corp: 3 people, 5 counted (one too new to count).
	now := time.Now()
	ago := func(d int) *time.Time { t := now.Add(-time.Duration(d) * 24 * time.Hour); return &t }
	mkJob := func(owner models.User, key, outcome string, applied, outcomeAt *time.Time) models.Job {
		status := models.JobStatusApplied
		if applied == nil {
			status = models.JobStatusNew
		}
		j := models.Job{
			UserID: owner.ID, DedupeKey: fmt.Sprintf("b4-%s-%d", key, time.Now().UnixNano()), Source: "jsearch",
			Title: "Backend Engineer", Company: "Batch4 Corp", CompanyKey: "batch4corp", Country: "US",
			Status: status, AppliedAt: applied, Outcome: outcome, OutcomeAt: outcomeAt,
			ApplyLink: "https://example.com", ApplyRoute: models.ApplyRouteManual,
		}
		if err := db.Create(&j).Error; err != nil {
			t.Fatal(err)
		}
		return j
	}
	mkJob(users[1], "a", "interview", ago(30), ago(26))
	mkJob(users[1], "b", "", ago(40), nil)
	mkJob(users[2], "c", "rejected", ago(25), ago(15))
	mkJob(users[3], "d", "", ago(60), nil)
	mine := mkJob(u, "e", "", ago(30), nil)
	mkJob(users[3], "f", "", ago(3), nil) // too new to count as unanswered

	code, l := call("GET", "/companies/replies?q=batch4", "")
	if code != 200 || len(l["companies"].([]any)) != 1 {
		t.Fatalf("companies: %d %v", code, l)
	}
	c := l["companies"].([]any)[0].(map[string]any)
	if c["applications"] != float64(5) || c["replies"] != float64(2) || c["interviews"] != float64(1) || c["median_days"] != float64(7) || c["enough"] != true {
		t.Fatalf("company stats: %v", c)
	}

	// The job page carries them, with the user's own record.
	_, j := call("GET", fmt.Sprintf("/jobs/%d", mine.ID), "")
	rp := j["replies"].(map[string]any)
	if rp["applications"] != float64(5) || rp["mine"].(map[string]any)["applications"] != float64(1) {
		t.Fatalf("job replies: %v", rp)
	}
	if j["freshness"] == nil {
		t.Fatalf("job freshness missing: %v", j)
	}

	// Too few people: no numbers, only the user's own record.
	solo := mkJob(u, "g", "", nil, nil)
	db.Model(&solo).Updates(map[string]any{"company": "Lonely Inc", "company_key": "batch4lonely"})
	_, j = call("GET", fmt.Sprintf("/jobs/%d", solo.ID), "")
	if j["replies"] != nil {
		t.Fatalf("no applications, no replies block: %v", j["replies"])
	}

	// "No reply yet" only on waiting applications.
	if code, _ := call("PATCH", fmt.Sprintf("/jobs/%d", mine.ID), `{"no_reply":true}`); code != 200 {
		t.Fatalf("no reply: %d", code)
	}
	var reloaded models.Job
	db.First(&reloaded, mine.ID)
	if reloaded.NoReplyAt == nil {
		t.Fatal("no_reply_at should be set")
	}
	if code, _ := call("PATCH", fmt.Sprintf("/jobs/%d", solo.ID), `{"no_reply":true}`); code != 409 {
		t.Fatalf("no reply on a job not applied to: %d", code)
	}

	// Freshness: reads the board once, then the job is listed.
	board := mkJob(u, "h", "", nil, nil)
	db.Model(&board).Updates(map[string]any{"apply_link": "https://job-boards.greenhouse.io/" + slug + "/jobs/77", "apply_route": models.ApplyRouteAuto, "apply_ats": "greenhouse"})
	code, f := call("GET", fmt.Sprintf("/jobs/%d/freshness", board.ID), "")
	if code != 200 {
		t.Fatalf("freshness: %d %v", code, f)
	}
	fr := f["freshness"].(map[string]any)
	if fr["listed"] != true || fr["level"] != "ok" {
		t.Fatalf("freshness: %v", fr)
	}
	// The list shows it too, from what's stored.
	_, list := call("GET", "/jobs?status=new&q=Backend", "")
	found := false
	for _, x := range list["jobs"].([]any) {
		m := x.(map[string]any)
		if m["id"] == float64(board.ID) {
			found = m["freshness"].(map[string]any)["listed"] == true
		}
	}
	if !found {
		t.Fatalf("list freshness: %v", list)
	}
	if code, _ := call("GET", "/jobs/999999999/freshness", ""); code != 404 {
		t.Fatalf("someone else's job: %d", code)
	}

	// Offer copilot.
	db.Create(&models.Profile{UserID: u.ID, SalaryCurrency: "USD", MinSalary: ptrInt(170000)})
	db.Model(&mine).Updates(map[string]any{"salary_min": 150000, "salary_max": 190000, "salary_period": "YEAR"})
	db.Create(&models.SponsorEmployer{NameKey: "batch4corp", Name: "BATCH4 CORP", FiscalYear: "FY2025", Filings: 3})
	t.Cleanup(func() { db.Where("name_key = ?", "batch4corp").Delete(&models.SponsorEmployer{}) })
	w := visa.Summarize("batch4corp", "BACKEND ENGINEER", "FY2025", []int{160000, 175000, 190000})
	db.Create(&w)
	path := fmt.Sprintf("/jobs/%d/offer", mine.ID)
	code, o := call("GET", path, "")
	if code != 200 || o["offer"] != nil || o["currency"] != "USD" || len(o["benchmarks"].([]any)) != 3 {
		t.Fatalf("empty offer: %d %v", code, o)
	}
	if code, o := call("POST", path+"/plan", ""); code != 409 {
		t.Fatalf("plan before the offer: %d %v", code, o)
	}
	if code, o := call("PUT", path, `{"currency":"USD","base":-5}`); code != 400 {
		t.Fatalf("bad offer: %d %v", code, o)
	}
	code, o = call("PUT", path, `{"currency":"USD","base":160000,"bonus":10000,"priorities":["base"],"notes":"I'd love to join."}`)
	if code != 200 || o["offer"].(map[string]any)["base"] != float64(160000) {
		t.Fatalf("save offer: %d %v", code, o)
	}
	code, o = call("POST", path+"/plan", "")
	if code != 202 {
		t.Fatalf("plan: %d %v", code, o)
	}
	in := <-got
	if in.Offer.Base != 160000 || len(in.Benchmarks) != 3 || in.CurrentCTC != nil {
		t.Fatalf("plan input: %+v", in)
	}
	var off models.Offer
	for range 50 {
		db.Where("job_id = ?", mine.ID).Take(&off)
		if off.Status == models.OfferReady {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if off.Status != models.OfferReady || off.Plan.Data().Summary != "Ask for more base." || off.Plan.Data().Avoid == nil {
		t.Fatalf("plan not saved: %+v", off)
	}
	if code, o := call("PATCH", path, `{"result":"won"}`); code != 400 {
		t.Fatalf("bad result: %d %v", code, o)
	}
	if code, o := call("PATCH", path, `{"result":"accepted","final_base":172000}`); code != 200 || o["offer"].(map[string]any)["final_base"] != float64(172000) {
		t.Fatalf("result: %d %v", code, o)
	}
	// Other users can't see it.
	if code, _ := call("GET", fmt.Sprintf("/jobs/%d/offer", 999999999), ""); code != 404 {
		t.Fatalf("missing job offer: %d", code)
	}
	if code, _ := call("DELETE", path, ""); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if _, o := call("GET", path, ""); o["offer"] != nil {
		t.Fatalf("offer after delete: %v", o)
	}
}

func ptrInt(n int) *int { return &n }
