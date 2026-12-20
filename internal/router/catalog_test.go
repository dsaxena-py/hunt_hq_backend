package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/colleges"
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// fakeCatalogAI answers from the pages it gets, plus things the checks
// must drop.
type fakeCatalogAI struct{}

func linkTo(links []colleges.PageLink, text string) int {
	for i, l := range links {
		if l.Text == text {
			return i
		}
	}
	return -1
}

func (fakeCatalogAI) PickPages(_ context.Context, in colleges.LinksInput) ([]int, error) {
	return []int{linkTo(in.Links, "Programmes"), 999}, nil
}

func (fakeCatalogAI) ListCourses(_ context.Context, in colleges.ListInput) ([]colleges.FoundCourse, error) {
	return []colleges.FoundCourse{
		{Name: "MSc Artificial Intelligence", Level: "master", Subject: "Artificial Intelligence", Link: linkTo(in.Links, "MSc Artificial Intelligence")},
		{Name: "MSc Data Science", Level: "master", Subject: "Data Science", Link: linkTo(in.Links, "MSc Data Science")},
		{Name: "BSc Made Up Studies", Level: "bachelor", Subject: "Made Up", Link: -1}, // not on the page
	}, nil
}

func (fakeCatalogAI) ReadCourse(_ context.Context, in colleges.PageInput) (*models.CourseDetails, error) {
	return &models.CourseDetails{
		ProgramDetails: models.ProgramDetails{Program: models.Quoted{Value: "MSc Artificial Intelligence", Quote: "MSc Artificial Intelligence"}},
		Summary:        models.Quoted{Value: "A one-year course in machine learning.", Quote: "A one-year course in machine learning"},
		IntakeSize:     models.Quoted{Value: "60", Quote: "a cohort of 60 students"},
		LivingCost:     models.Quoted{Value: "£15,000", Quote: "Living costs are about £15,000"}, // not on the page
		Averages:       []models.PageTest{{Test: "GRE", Name: "GRE", MinScore: "320", Quote: "average GRE score of 320"}},
	}, nil
}

func TestCourseCatalog(t *testing.T) {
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
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<h1>Catalog Test University</h1><a href="/news">News</a><a href="/programmes">Programmes</a>`)
		case "/programmes":
			fmt.Fprint(w, `<h1>Our programmes</h1><ul><li><a href="/ai">MSc Artificial Intelligence</a></li><li><a href="/ds">MSc Data Science</a></li></ul>`)
		case "/ai":
			fmt.Fprint(w, `<h1>MSc Artificial Intelligence</h1><p>A one-year course in machine learning. We take a cohort of 60 students.</p><p>Our students have an average GRE score of 320.</p>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()

	users := []*models.User{}
	for _, e := range []string{"catalog-1@example.com", "catalog-2@example.com"} {
		db.Where("email = ?", e).Delete(&models.User{})
		u := &models.User{Email: e, PasswordHash: "x", Mode: models.ModeCollege}
		if err := db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
		users = append(users, u)
	}
	uni := models.University{Name: "Catalog Test University", Country: "GB", NameKey: "catalog test university", Website: site.URL + "/",
		SearchKey: "catalog test university"}
	db.Where("name_key = ? AND country = ?", uni.NameKey, uni.Country).Delete(&models.University{})
	if err := db.Create(&uni).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, u := range users {
			db.Where("user_id = ?", u.ID).Delete(&models.CollegeProgram{})
			db.Where("user_id = ?", u.ID).Delete(&models.CatalogRead{})
			db.Delete(u)
		}
		db.Where("university_id = ?", uni.ID).Delete(&models.Course{})
		db.Delete(&uni)
	})

	catalog := &colleges.Catalog{DB: db, Fetch: &colleges.Fetcher{AllowPrivate: true}, AI: fakeCatalogAI{}}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	as := users[0]
	priv := r.Group("", func(c *gin.Context) {
		cur := *as
		db.First(&cur, cur.ID)
		handlers.SetUser(c, &cur)
	})
	col := &handlers.CollegeHandler{DB: db, Catalog: catalog}
	priv.GET("/universities", col.Universities)
	priv.GET("/universities/:id", col.GetUniversity)
	priv.POST("/universities/:id/courses/read", col.ReadUniversity)
	priv.GET("/courses/:id", col.GetCourse)
	priv.POST("/courses/:id/read", col.ReadCourse)
	priv.POST("/courses/:id/add", underCollegeLimit(db), col.AddCourse)
	call := func(method, path string) (int, map[string]any) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	wait := func(path, key, field string) map[string]any {
		t.Helper()
		for range 100 {
			_, out := call("GET", path)
			if m, ok := out[key].(map[string]any); ok && m[field] != models.ReadReading {
				return out
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s still reading", path)
		return nil
	}
	upath := fmt.Sprintf("/universities/%d", uni.ID)

	// Opening the university starts reading its course list.
	code, out := call("GET", upath)
	if code != 200 || out["university"].(map[string]any)["courses_status"] != "reading" {
		t.Fatalf("open: %d %v", code, out)
	}
	out = wait(upath, "university", "courses_status")
	if out["university"].(map[string]any)["courses_status"] != "ready" || out["total"] != float64(2) {
		t.Fatalf("read: %v", out)
	}
	courses := out["courses"].([]any)
	ai := courses[0].(map[string]any)
	if ai["name"] != "MSc Artificial Intelligence" || ai["link"] != site.URL+"/ai" || ai["level"] != "master" {
		t.Errorf("courses: %v", courses)
	}
	// Reading again isn't due for a month.
	if code, out = call("POST", upath+"/courses/read"); code != 200 || out["university"].(map[string]any)["courses_status"] != "ready" || out["can_read"] != false {
		t.Errorf("read again: %d %v", code, out)
	}
	// Filters: field and words.
	if _, out = call("GET", upath+"?field=data+science"); len(out["courses"].([]any)) != 1 || out["total"] != float64(2) {
		t.Errorf("field filter: %v", out["courses"])
	}
	q := url.Values{"q": {"catalog test"}, "country": {"GB,US"}, "field": {"Artificial Intelligence"}}
	if code, out = call("GET", "/universities?"+q.Encode()); code != 200 {
		t.Fatalf("search: %d %v", code, out)
	}
	hits := out["universities"].([]any)
	if len(hits) == 0 || hits[0].(map[string]any)["field_courses"] != float64(1) || hits[0].(map[string]any)["courses"] != float64(2) {
		t.Errorf("search hits: %v", hits)
	}
	if code, _ = call("GET", "/universities?country=FR"); code != 400 {
		t.Errorf("unknown country: %d", code)
	}

	// A course: opening it reads its page; only checked details stay.
	cpath := fmt.Sprintf("/courses/%v", ai["id"])
	if code, out = call("GET", cpath); code != 200 || out["course"].(map[string]any)["detail_status"] != "reading" {
		t.Fatalf("course: %d %v", code, out)
	}
	out = wait(cpath, "course", "detail_status")
	d := out["details"].(map[string]any)
	if d["intake_size"].(map[string]any)["value"] != "60" || d["living_cost"].(map[string]any)["value"] != "" ||
		len(d["averages"].([]any)) != 1 || d["summary"].(map[string]any)["value"] == "" || out["university"].(map[string]any)["name"] != uni.Name {
		t.Errorf("details: %v", out)
	}

	// Adding the course: course + university, once.
	code, out = call("POST", cpath+"/add")
	p := out["program"].(map[string]any)
	if code != 201 || p["program"] != "MSc Artificial Intelligence" || p["university"] != uni.Name || p["course_id"] != ai["id"] || p["link"] != site.URL+"/ai" {
		t.Fatalf("add: %d %v", code, out)
	}
	if code, out = call("POST", cpath+"/add"); code != 200 || out["program"].(map[string]any)["id"] != p["id"] {
		t.Errorf("add twice: %d %v", code, out)
	}
	if _, out = call("GET", upath); out["courses"].([]any)[0].(map[string]any)["program_id"] != p["id"] {
		t.Errorf("on list: %v", out["courses"])
	}
	if _, out = call("GET", cpath); out["program_id"] != p["id"] {
		t.Errorf("course on list: %v", out["program_id"])
	}

	// Another student over the daily cap opens an unread course: no read.
	as = users[1]
	for range colleges.DailyCourseReads {
		db.Create(&models.CatalogRead{UserID: as.ID, Kind: "course", TargetID: 1})
	}
	ds := courses[1].(map[string]any)
	code, out = call("GET", fmt.Sprintf("/courses/%v", ds["id"]))
	if code != 200 || out["course"].(map[string]any)["detail_status"] != "" || !strings.Contains(out["note"].(string), "Try again tomorrow") {
		t.Errorf("daily cap: %d %v", code, out)
	}
	if code, out = call("POST", fmt.Sprintf("/courses/%v/read", ds["id"])); code != 400 {
		t.Errorf("read over the cap: %d %v", code, out)
	}
	// Others' programs stay theirs.
	if _, out = call("GET", cpath); out["program_id"] != nil {
		t.Errorf("other student's program shows: %v", out["program_id"])
	}
}
