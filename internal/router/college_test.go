package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/billing"
	"github.com/dsaxena-py/hunt_hq_backend/internal/colleges"
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// College hunt: profile, directory, shortlist, mode and College billing.
func TestCollegeRoutes(t *testing.T) {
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
	if _, err := colleges.Seed(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if n, _ := colleges.Seed(context.Background(), db); n != 0 {
		t.Errorf("seeding again added %d", n)
	}
	var users []models.User
	for i, country := range []string{"FR", "IN"} {
		email := fmt.Sprintf("college-%d@example.com", i)
		db.Where("email = ?", email).Delete(&models.User{})
		u := models.User{Email: email, PasswordHash: "x", Mode: models.ModeCollege, IPCountry: country}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		users = append(users, u)
	}
	t.Cleanup(func() {
		for _, u := range users {
			for _, m := range []any{&models.CollegeProgram{}, &models.CollegeProfile{}, &models.Profile{}} {
				db.Where("user_id = ?", u.ID).Delete(m)
			}
			db.Delete(&u)
		}
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	as := 0
	priv := r.Group("", func(c *gin.Context) {
		cur := users[as]
		db.First(&cur, cur.ID)
		handlers.SetUser(c, &cur)
	})
	col := &handlers.CollegeHandler{DB: db}
	priv.PATCH("/account/mode", col.SetMode)
	priv.GET("/college/profile", col.GetProfile)
	priv.PUT("/college/profile", col.SaveProfile)
	priv.GET("/universities", col.Universities)
	priv.GET("/college/programs", col.Programs)
	priv.POST("/college/programs", underCollegeLimit(db), col.AddProgram)
	priv.PATCH("/college/programs/:id", col.UpdateProgram)
	priv.DELETE("/college/programs/:id", col.DeleteProgram)
	bill := &handlers.BillingHandler{DB: db, Billing: &billing.Service{DB: db}}
	priv.GET("/billing", bill.Get)
	priv.POST("/billing/checkout", bill.Checkout)

	call := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	// Profile: empty, then saved and ready.
	code, out := call("GET", "/college/profile", "")
	if code != 200 || out["ready"] != false {
		t.Fatalf("empty profile: %d %v", code, out)
	}
	code, out = call("PUT", "/college/profile", `{"target_level":"master","target_countries":["us","DE"],"target_fields":["Data Science"],
		"tests":[{"test":"IELTS","score":"7"}],"budget":40000,"budget_currency":"usd","intake_term":"fall","intake_year":2027,"citizenship":"in"}`)
	if code != 200 || out["ready"] != true {
		t.Fatalf("save profile: %d %v", code, out)
	}
	if code, out = call("PUT", "/college/profile", `{"target_countries":["FR"]}`); code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "covers") {
		t.Errorf("France accepted: %d %v", code, out)
	}
	_, out = call("GET", "/college/profile", "")
	if p := out["profile"].(map[string]any); fmt.Sprint(p["target_countries"]) != "[US DE]" || p["budget_currency"] != "USD" || p["citizenship"] != "IN" {
		t.Errorf("saved profile: %v", p)
	}

	// Directory search: prefix matches first, country filter.
	_, out = call("GET", "/universities?q=stanford&country=US", "")
	list := out["universities"].([]any)
	if len(list) == 0 || !strings.HasPrefix(list[0].(map[string]any)["name"].(string), "Stanford") {
		t.Fatalf("stanford: %v", list)
	}
	stanford := list[0].(map[string]any)
	for _, q := range []string{"technical%20university%20of%20munich", "technische%20universit%C3%A4t%20m%C3%BCnchen", "tu%20munchen"} {
		_, out = call("GET", "/universities?q="+q, "")
		l := out["universities"].([]any)
		if len(l) == 0 {
			t.Errorf("%s: nothing found", q)
			continue
		}
		found := false
		for _, u := range l {
			found = found || u.(map[string]any)["name"] == "Technische Universität München"
		}
		if q != "tu%20munchen" && !found {
			t.Errorf("%s: TU Munich missing from %v", q, l)
		}
	}
	_, out = call("GET", "/universities?q=oxford%20university&country=GB", "")
	if l := out["universities"].([]any); len(l) == 0 {
		t.Error("oxford university finds University of Oxford")
	}
	if code, _ = call("GET", "/universities?q=a&country=FR", ""); code != 400 {
		t.Error("France isn't a College country")
	}
	_, out = call("GET", "/universities?q=100%25", "")
	if l := out["universities"].([]any); len(l) != 0 {
		t.Errorf("%% isn't a wildcard: %d results", len(l))
	}

	// Shortlist: from the directory and typed.
	code, out = call("POST", "/college/programs", fmt.Sprintf(`{"university_id":%v,"program":"MS Computer Science","level":"master","deadline":"2027-12-01","link":"cs.stanford.edu"}`, stanford["id"]))
	if code != 201 {
		t.Fatalf("add: %d %v", code, out)
	}
	p1 := out["program"].(map[string]any)
	if p1["country"] != "US" || p1["status"] != "researching" || p1["website"] == "" || p1["link"] != "https://cs.stanford.edu" {
		t.Errorf("added: %v", p1)
	}
	if code, out = call("POST", "/college/programs", `{"university":"Some New Institute","country":"gb","program":"MSc AI","deadline":"2027-01-15"}`); code != 201 {
		t.Fatalf("typed: %d %v", code, out)
	}
	if code, _ = call("POST", "/college/programs", `{"university":"X","country":"FR"}`); code != 400 {
		t.Error("a typed university outside the six countries")
	}
	code, out = call("PATCH", fmt.Sprintf("/college/programs/%v", p1["id"]), `{"status":"submitted","notes":"Sent Dec 1"}`)
	if code != 200 || out["program"].(map[string]any)["status"] != "submitted" {
		t.Errorf("update: %d %v", code, out)
	}
	_, out = call("GET", "/college/programs", "")
	if ps := out["programs"].([]any); len(ps) != 2 || ps[0].(map[string]any)["program"] != "MSc AI" {
		t.Errorf("list (soonest deadline first): %v", ps)
	}

	// Another student sees none of it.
	as = 1
	if _, out = call("GET", "/college/programs", ""); len(out["programs"].([]any)) != 0 {
		t.Error("shortlist leaked")
	}
	if code, _ = call("PATCH", fmt.Sprintf("/college/programs/%v", p1["id"]), `{"status":"accepted"}`); code != 404 {
		t.Errorf("other user's program: %d", code)
	}
	as = 0

	// The trial's limit (15 programs).
	for i := 0; i < 13; i++ {
		if code, out = call("POST", "/college/programs", `{"university":"Uni","country":"CA"}`); code != 201 {
			t.Fatalf("program %d: %d %v", i+3, code, out)
		}
	}
	if code, out = call("POST", "/college/programs", `{"university":"Uni","country":"CA"}`); code != 402 || out["code"] != "plan_limit" {
		t.Errorf("16th program: %d %v", code, out)
	}
	if code, _ = call("DELETE", fmt.Sprintf("/college/programs/%v", p1["id"]), ""); code != 204 {
		t.Error("delete")
	}

	// Billing in College mode: College plans in US dollars, even from France.
	_, out = call("GET", "/billing", "")
	if out["product"] != "college" || out["region"] != "us" || len(out["offers"].([]any)) != 6 || out["college_tiers"] == nil {
		t.Errorf("college billing: %v", out)
	}
	if u := out["college_usage"].(map[string]any); u["programs"] != float64(14) {
		t.Errorf("usage: %v", u)
	}
	for _, o := range out["offers"].([]any) {
		if !strings.HasPrefix(o.(map[string]any)["plan"].(string), "college_") {
			t.Errorf("offer %v", o)
		}
	}
	// Checkout: College plans aren't region-locked (Stripe is off here: 503);
	// Jobs plans are (403 in France).
	if code, _ = call("POST", "/billing/checkout", `{"plan":"college_pro","months":1}`); code != 503 {
		t.Errorf("college checkout from France: %d", code)
	}
	if code, out = call("POST", "/billing/checkout", `{"plan":"pro","months":1}`); code != 403 || out["code"] != "region_unavailable" {
		t.Errorf("jobs checkout from France: %d %v", code, out)
	}
	// An Indian student sees rupees.
	as = 1
	if _, out = call("GET", "/billing", ""); out["region"] != "in" || out["offers"].([]any)[0].(map[string]any)["currency"] != "inr" {
		t.Errorf("india college billing: %v", out)
	}

	// Switching modes: Jobs isn't onboarded without a resume.
	code, out = call("PATCH", "/account/mode", `{"mode":"jobs"}`)
	if code != 200 || out["mode"] != "jobs" || out["onboarded"] != false {
		t.Errorf("to jobs: %d %v", code, out)
	}
	if _, out = call("GET", "/billing", ""); out["product"] != "jobs" {
		t.Errorf("jobs billing after switching: %v", out["product"])
	}
	if code, _ = call("PATCH", "/account/mode", `{"mode":"school"}`); code != 400 {
		t.Error("unknown mode")
	}
	as = 0
	if _, out = call("PATCH", "/account/mode", `{"mode":"college"}`); out["onboarded"] != true {
		t.Errorf("college with a ready profile is onboarded: %v", out)
	}
}
