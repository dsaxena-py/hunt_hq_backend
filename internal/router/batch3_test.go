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
	"gorm.io/datatypes"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/interview"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
)

type fakeMockAI struct{}

func (fakeMockAI) MockQuestions(context.Context, interview.MockInput) ([]models.MockTurn, error) {
	out := []models.MockTurn{}
	for i := 0; i < 6; i++ {
		out = append(out, models.MockTurn{Category: "role", Question: fmt.Sprintf("Question %d?", i+1)})
	}
	return out, nil
}

func (fakeMockAI) MockFeedback(_ context.Context, _ interview.MockInput, q, a string) (*models.MockFeedback, error) {
	return &models.MockFeedback{Score: 9, Summary: "ok", Strengths: []string{"a", "b", "c", "d"}, Stronger: "Better."}, nil
}

// OPT counter, H-1B lookups, the cap-exempt filter and mock interviews.
func TestBatch3Routes(t *testing.T) {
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
	mk := func(email string) models.User {
		db.Where("email = ?", email).Delete(&models.User{})
		u := models.User{Email: email, PasswordHash: "x"}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return u
	}
	u, other := mk("batch3@example.com"), mk("batch3-other@example.com")
	clean := func() {
		for _, id := range []uint{u.ID, other.ID} {
			for _, m := range []any{&models.MockInterview{}, &models.InterviewPrep{}, &models.Job{}, &models.OPTPlan{}} {
				db.Where("user_id = ?", id).Delete(m)
			}
		}
		db.Where("name_key = ?", "batch3corp").Delete(&models.SponsorEmployer{})
		db.Where("name_key = ?", "batch3corp").Delete(&models.H1BWage{})
	}
	clean()
	t.Cleanup(func() { clean(); db.Delete(&u); db.Delete(&other) })

	gin.SetMode(gin.TestMode)
	r := gin.New()
	priv := r.Group("", func(c *gin.Context) {
		cur := u
		db.First(&cur, u.ID)
		handlers.SetUser(c, &cur)
	})
	optH := &handlers.OPTHandler{DB: db, Now: func() time.Time { return time.Date(2026, 6, 10, 15, 0, 0, 0, time.UTC) }}
	priv.GET("/opt", optH.Get)
	priv.PUT("/opt", optH.Save)
	priv.DELETE("/opt", optH.Delete)
	h1b := &handlers.H1BHandler{DB: db}
	priv.GET("/h1b/employers", h1b.Employers)
	priv.GET("/h1b/wages", h1b.Wages)
	jobs := &handlers.JobsHandler{DB: db}
	priv.GET("/jobs", jobs.List)
	priv.GET("/jobs/:id", jobs.Get)
	mock := &interview.MockService{DB: db, AI: fakeMockAI{}}
	mockH := &handlers.MockHandler{DB: db, Mock: mock}
	priv.GET("/jobs/:id/mock-interviews", mockH.List)
	priv.POST("/jobs/:id/mock-interviews", mockH.Start)
	priv.GET("/mock-interviews/:id", mockH.Get)
	priv.POST("/mock-interviews/:id/answer", mockH.Answer)

	call := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	// OPT: nothing saved, then a plan and its count.
	if code, o := call("GET", "/opt", ""); code != 200 || o["plan"] != nil {
		t.Fatalf("empty opt: %d %v", code, o)
	}
	if code, o := call("PUT", "/opt", `{"kind":"opt","start_date":"2026-06-01","end_date":"2026-05-01"}`); code != 400 {
		t.Fatalf("bad dates: %d %v", code, o)
	}
	code, o := call("PUT", "/opt", `{"kind":"opt","start_date":"2026-06-01","end_date":"2027-05-31","jobs":[{"employer":"Acme","start":"2026-06-08","end":""}]}`)
	if code != 200 {
		t.Fatalf("save opt: %d %v", code, o)
	}
	res := o["result"].(map[string]any)
	if res["used"] != float64(7) || res["employed"] != true || res["left"] != float64(83) {
		t.Fatalf("opt result: %v", res)
	}
	if _, o := call("GET", "/opt", ""); o["plan"].(map[string]any)["start_date"] != "2026-06-01" {
		t.Fatalf("opt reload: %v", o)
	}

	// H-1B: an employer's pay for titles like the job's.
	db.Create(&models.SponsorEmployer{NameKey: "batch3corp", Name: "Batch3 Corp", FiscalYear: "FY2025", Filings: 12, TopTitles: datatypes.JSONSlice[models.TitleCount]{}})
	for _, w := range []models.H1BWage{
		visa.Summarize("batch3corp", "", "FY2025", []int{100000, 150000, 200000}),
		visa.Summarize("batch3corp", "SOFTWARE ENGINEER", "FY2025", []int{140000, 160000}),
		visa.Summarize("batch3corp", "SENIOR SOFTWARE ENGINEER", "FY2025", []int{190000}),
		visa.Summarize("batch3corp", "ACCOUNTANT", "FY2025", []int{90000}),
	} {
		if err := db.Create(&w).Error; err != nil {
			t.Fatal(err)
		}
	}
	if _, e := call("GET", "/h1b/employers?q=batch3", ""); e["loaded"] != true || len(e["employers"].([]any)) != 1 {
		t.Fatalf("employers: %v", e)
	}
	if code, w := call("GET", "/h1b/wages?key=batch3corp&title=Software+Engineer", ""); code != 200 || len(w["titles"].([]any)) != 2 || w["all"] == nil {
		t.Fatalf("wages: %d %v", code, w)
	}

	// Jobs: cap-exempt filter, and H-1B pay on the job page.
	job := models.Job{UserID: u.ID, DedupeKey: "b3-1", Source: "jsearch", Title: "Sr. Software Engineer", Company: "Batch3 Corp",
		CompanyKey: "batch3corp", Status: models.JobStatusNew, ApplyRoute: "manual", Country: "us"}
	uni := models.Job{UserID: u.ID, DedupeKey: "b3-2", Source: "jsearch", Title: "Research Engineer", Company: "Stanford University",
		Status: models.JobStatusNew, ApplyRoute: "manual", CapExempt: models.CapExemptUniversity}
	theirs := models.Job{UserID: other.ID, DedupeKey: "b3-3", Source: "jsearch", Title: "X", Company: "Y", Status: models.JobStatusNew, ApplyRoute: "manual"}
	for _, j := range []*models.Job{&job, &uni, &theirs} {
		if err := db.Create(j).Error; err != nil {
			t.Fatal(err)
		}
	}
	if _, l := call("GET", "/jobs?cap_exempt=1", ""); len(l["jobs"].([]any)) != 1 {
		t.Fatalf("cap-exempt filter: %v", l)
	}
	_, j := call("GET", fmt.Sprintf("/jobs/%d", job.ID), "")
	wages, _ := j["h1b_wages"].([]any)
	if len(wages) != 3 || wages[0].(map[string]any)["title"] != "SENIOR SOFTWARE ENGINEER" || wages[2].(map[string]any)["title"] != "" {
		t.Fatalf("job wages: %v", j["h1b_wages"])
	}

	// Mock interview: questions from the prep, answers graded in order.
	if code, _ := call("POST", fmt.Sprintf("/jobs/%d/mock-interviews", theirs.ID), ""); code != 404 {
		t.Fatalf("someone else's job: %d", code)
	}
	pack := models.InterviewPack{}
	for _, c := range []string{"behavioral", "technical", "motivation", "behavioral", "role", "role"} {
		pack.Questions = append(pack.Questions, models.PrepQuestion{Category: c, Question: c + " question?"})
	}
	db.Create(&models.InterviewPrep{UserID: u.ID, JobID: job.ID, Status: models.PrepReady, Pack: datatypes.NewJSONType(pack)})
	code, m := call("POST", fmt.Sprintf("/jobs/%d/mock-interviews", job.ID), "")
	if code != 202 || m["status"] != models.MockActive {
		t.Fatalf("start: %d %v", code, m)
	}
	turns := m["turns"].([]any)
	if len(turns) != 5 || turns[0].(map[string]any)["category"] != "motivation" {
		t.Fatalf("questions: %v", turns)
	}
	id := uint(m["id"].(float64))
	path := fmt.Sprintf("/mock-interviews/%d", id)
	if code, _ := call("POST", path+"/answer", `{"index":1,"answer":"Out of order"}`); code != 409 {
		t.Fatalf("out of order: %d", code)
	}
	if code, _ := call("POST", path+"/answer", `{"index":0,"answer":"  "}`); code != 400 {
		t.Fatalf("empty answer: %d", code)
	}
	if code, _ := call("POST", path+"/answer", `{"index":0,"answer":"Because of the product."}`); code != 202 {
		t.Fatalf("answer: %d", code)
	}
	wait := func(index int) map[string]any {
		for i := 0; i < 100; i++ {
			_, m := call("GET", path, "")
			if tn := m["turns"].([]any)[index].(map[string]any); tn["status"] != models.TurnGrading {
				return m
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("feedback never came")
		return nil
	}
	m = wait(0)
	fb := m["turns"].([]any)[0].(map[string]any)["feedback"].(map[string]any)
	if fb["score"] != float64(5) || len(fb["strengths"].([]any)) != 3 || fb["improve"] == nil {
		t.Fatalf("feedback: %v", fb)
	}
	for i := 1; i < 4; i++ {
		if code, _ := call("POST", path+"/answer", fmt.Sprintf(`{"index":%d,"skip":true}`, i)); code != 202 {
			t.Fatalf("skip %d: %d", i, code)
		}
	}
	call("POST", path+"/answer", `{"index":4,"answer":"I'd start by listening."}`)
	m = wait(4)
	if m["status"] != models.MockDone || m["score"] != float64(5) {
		t.Fatalf("done: %v %v", m["status"], m["score"])
	}
	if code, _ := call("POST", path+"/answer", `{"index":4,"answer":"again"}`); code != 409 {
		t.Fatalf("answer after done: %d", code)
	}
	if _, l := call("GET", fmt.Sprintf("/jobs/%d/mock-interviews", job.ID), ""); len(l["sessions"].([]any)) != 1 || l["ai_enabled"] != true {
		t.Fatalf("list: %v", l)
	}
}
