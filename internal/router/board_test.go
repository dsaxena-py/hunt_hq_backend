package router

import (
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

	"github.com/dsaxena-py/hunt_hq_backend/internal/companies"
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
)

// Hidden companies, staffing agencies, the saved status, pipeline moves and
// sorting by match.
func TestBoard(t *testing.T) {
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
	u := models.User{Email: "board@example.com", PasswordHash: "x"}
	db.Where("email = ?", u.Email).Delete(&models.User{})
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	clean := func() {
		for _, m := range []any{&models.Job{}, &models.HiddenCompany{}} {
			db.Where("user_id = ?", u.ID).Delete(m)
		}
	}
	clean()
	t.Cleanup(func() { clean(); db.Delete(&u) })
	if !u.DigestEmail || u.HideStaffing {
		t.Fatalf("new user: digest %v, hide staffing %v", u.DigestEmail, u.HideStaffing)
	}

	score := func(i int) *int { return &i }
	job := func(title, company, status string, s *int) models.Job {
		j := models.Job{UserID: u.ID, DedupeKey: title + company, Source: "test", Title: title, Company: company,
			Status: status, CompanyKey: visa.Key(company), Staffing: companies.IsStaffing(company), MatchScore: s}
		if err := db.Create(&j).Error; err != nil {
			t.Fatal(err)
		}
		return j
	}
	acme := job("Engineer", "Acme Inc.", "new", score(40))
	job("Analyst", "Acme", "saved", nil)
	job("Designer", "Robert Half", "new", score(90))
	job("Writer", "Bright Talent Staffing LLC", "new", nil)
	best := job("Manager", "Globex", "new", score(75))
	applied := job("Lead", "Initech", "applied", nil)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	priv := r.Group("", func(c *gin.Context) {
		cur := u
		db.First(&cur, u.ID)
		handlers.SetUser(c, &cur)
	})
	prefs := &handlers.PreferencesHandler{DB: db}
	priv.GET("/preferences", prefs.Get)
	priv.PATCH("/preferences", prefs.Update)
	priv.POST("/hidden-companies", prefs.Hide)
	priv.DELETE("/hidden-companies/:id", prefs.Unhide)
	jobs := &handlers.JobsHandler{DB: db}
	priv.GET("/jobs", jobs.List)
	priv.PATCH("/jobs/:id", jobs.Update)

	call := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	titles := func(path string) []string {
		_, v := call("GET", path, "")
		var out []string
		for _, j := range v["jobs"].([]any) {
			out = append(out, j.(map[string]any)["title"].(string))
		}
		return out
	}
	eq := func(name string, got []string, want ...string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}

	eq("best match first", titles("/jobs?status=new&sort=match"), "Designer", "Manager", "Engineer", "Writer")
	eq("several statuses (unscored: newest first)", titles("/jobs?status=saved,applied&sort=match"), "Lead", "Analyst")

	// Hiding Acme by one of its jobs hides its new jobs, not the saved one.
	code, h := call("POST", "/hidden-companies", fmt.Sprintf(`{"job_id":%d}`, acme.ID))
	if code != 201 || h["name"] != "Acme Inc." {
		t.Fatalf("hide: %d %v", code, h)
	}
	eq("after hiding Acme", titles("/jobs?status=new&sort=match"), "Designer", "Manager", "Writer")
	eq("saved Acme job stays", titles("/jobs?status=saved"), "Analyst")
	// Hiding again is fine; the list has one entry.
	call("POST", "/hidden-companies", `{"name":"ACME"}`)
	_, p := call("GET", "/preferences", "")
	if hc := p["hidden_companies"].([]any); len(hc) != 1 || p["digest_email"] != true {
		t.Errorf("preferences: %v", p)
	}

	// Staffing agencies.
	if code, _ := call("PATCH", "/preferences", `{"hide_staffing":true,"digest_email":false}`); code != 200 {
		t.Fatal(code)
	}
	eq("staffing hidden", titles("/jobs?status=new&sort=match"), "Manager")
	_, p = call("GET", "/preferences", "")
	if p["hide_staffing"] != true || p["digest_email"] != false {
		t.Errorf("preferences after patch: %v", p)
	}

	// Showing Acme again.
	id := uint(h["id"].(float64))
	if code, _ := call("DELETE", fmt.Sprintf("/hidden-companies/%d", id), ""); code != 204 {
		t.Errorf("unhide: %d", code)
	}
	eq("Acme back", titles("/jobs?status=new&sort=match"), "Manager", "Engineer")

	// Pipeline moves: save, then applied with an outcome, then back.
	if code, v := call("PATCH", fmt.Sprintf("/jobs/%d", best.ID), `{"status":"saved"}`); code != 200 {
		t.Fatalf("save: %d %v", code, v)
	}
	call("PATCH", fmt.Sprintf("/jobs/%d", applied.ID), `{"outcome":"interview"}`)
	var a models.Job
	reload := func() { a = models.Job{}; db.First(&a, applied.ID) }
	reload()
	if a.Status != "applied" || a.Outcome != "interview" || a.AppliedAt == nil {
		t.Errorf("after interview: %+v", a)
	}
	call("PATCH", fmt.Sprintf("/jobs/%d", applied.ID), `{"status":"saved"}`)
	reload()
	if a.Status != "saved" || a.Outcome != "" || a.AppliedAt != nil || a.OutcomeAt != nil {
		t.Errorf("moved back to saved: %+v", a)
	}
	before := time.Now()
	call("PATCH", fmt.Sprintf("/jobs/%d", applied.ID), `{"status":"applied"}`)
	reload()
	if a.AppliedAt == nil || a.AppliedAt.Before(before.Add(-time.Second)) {
		t.Errorf("applied again: %+v", a.AppliedAt)
	}
}

func TestIsStaffing(t *testing.T) {
	for name, want := range map[string]bool{
		"Robert Half": true, "Ledgent Tech": true, "TEKsystems, Inc.": true, "Bright Talent Staffing LLC": true,
		"Apex Recruiting Partners": true, "TeamLease Services Limited": true,
		"Acme Inc.": false, "Google": false, "Duty Free Americas": false, "HDR": false, "Jacobs": false,
	} {
		if got := companies.IsStaffing(name); got != want {
			t.Errorf("IsStaffing(%q) = %v", name, got)
		}
	}
}
