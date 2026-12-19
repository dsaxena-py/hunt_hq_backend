package router

import (
	"encoding/json"
	"fmt"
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

	"github.com/dsaxena-py/hunt_hq_backend/internal/digest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/followup"
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume"
)

// The answer bank, several resumes, follow-ups and the reply check's links.
func TestBatch2Routes(t *testing.T) {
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
	u, other := mk("batch2@example.com"), mk("batch2-other@example.com")
	clean := func() {
		for _, id := range []uint{u.ID, other.ID} {
			for _, m := range []any{&models.Job{}, &models.SavedAnswer{}, &models.SearchQuery{}, &models.Resume{}, &models.Profile{}} {
				db.Where("user_id = ?", id).Delete(m)
			}
		}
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
	answers := &handlers.AnswersHandler{DB: db}
	priv.GET("/answers", answers.List)
	priv.POST("/answers", answers.Save)
	priv.PATCH("/answers/:id", answers.Update)
	priv.DELETE("/answers/:id", answers.Delete)
	profile := &handlers.ProfileHandler{DB: db, Resume: &resume.Service{DB: db}}
	priv.GET("/resumes", profile.ListResumes)
	priv.PATCH("/resumes/:id", profile.UpdateResume)
	priv.DELETE("/resumes/:id", profile.DeleteResume)
	src := &handlers.SourcesHandler{DB: db}
	priv.POST("/search-queries", src.CreateSearchQuery)
	priv.PATCH("/search-queries/:id", src.UpdateSearchQuery)
	follow := &handlers.FollowUpHandler{DB: db}
	priv.GET("/followups", follow.Due)
	priv.GET("/jobs/:id/follow-up", follow.Get)
	priv.POST("/jobs/:id/follow-up", follow.Sent)
	r.GET("/email/reply", follow.ReplyInfo)
	r.POST("/email/reply", follow.Reply)

	call := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	// Answer bank: saving the same question again replaces the answer.
	if code, a := call("POST", "/answers", `{"question":"Why do you want to work here?","answer":"The mission."}`); code != 200 || a["answer"] != "The mission." {
		t.Fatalf("save: %d %v", code, a)
	}
	code, a := call("POST", "/answers", `{"question":"why do you want to work here","answer":"The team."}`)
	if code != 200 || a["answer"] != "The team." {
		t.Fatalf("replace: %d %v", code, a)
	}
	if _, l := call("GET", "/answers", ""); len(l["answers"].([]any)) != 1 {
		t.Fatalf("list: %v", l)
	}
	if code, _ := call("POST", "/answers", `{"question":"What is your gender?","answer":"x"}`); code != 400 {
		t.Fatalf("self-ID question saved: %d", code)
	}
	id := uint(a["id"].(float64))
	if code, a := call("PATCH", fmt.Sprintf("/answers/%d", id), `{"answer":"The people."}`); code != 200 || a["answer"] != "The people." {
		t.Fatalf("update: %d %v", code, a)
	}

	// Resumes: a search can use another resume, but not someone else's.
	mine := []models.Resume{
		{UserID: u.ID, FileName: "pm.pdf", ContentType: "application/pdf", Data: []byte("%PDF"), Name: "PM", CreatedAt: time.Now()},
		{UserID: u.ID, FileName: "data.pdf", ContentType: "application/pdf", Data: []byte("%PDF"), Name: "Data", CreatedAt: time.Now()},
	}
	theirs := models.Resume{UserID: other.ID, FileName: "x.pdf", ContentType: "application/pdf", Data: []byte("%PDF"), CreatedAt: time.Now()}
	for _, r := range []*models.Resume{&mine[0], &mine[1], &theirs} {
		if err := db.Create(r).Error; err != nil {
			t.Fatal(err)
		}
	}
	db.Model(&mine[0]).Update("is_default", true)
	if code, q := call("POST", "/search-queries", fmt.Sprintf(`{"role":"analyst","resume_id":%d}`, theirs.ID)); code != 400 {
		t.Fatalf("someone else's resume: %d %v", code, q)
	}
	code, q := call("POST", "/search-queries", fmt.Sprintf(`{"role":"analyst","resume_id":%d}`, mine[1].ID))
	if code != 201 || q["resume_id"] != float64(mine[1].ID) {
		t.Fatalf("search with resume: %d %v", code, q)
	}
	if code, q := call("PATCH", fmt.Sprintf("/search-queries/%v", q["id"]), `{"resume_id":0}`); code != 200 || q["resume_id"] != nil {
		t.Fatalf("back to default: %d %v", code, q)
	}
	if code, l := call("PATCH", fmt.Sprintf("/resumes/%d", mine[1].ID), `{"name":"Analytics","is_default":true}`); code != 200 {
		t.Fatalf("rename: %d %v", code, l)
	} else if rs := l["resumes"].([]any); rs[0].(map[string]any)["name"] != "Analytics" || rs[0].(map[string]any)["is_default"] != true {
		t.Fatalf("after rename: %v", rs)
	}
	if code, _ := call("PATCH", fmt.Sprintf("/resumes/%d", theirs.ID), `{"name":"mine now"}`); code != 404 {
		t.Fatalf("renamed someone else's resume: %d", code)
	}

	// Follow-ups.
	applied := time.Now().Add(-8 * 24 * time.Hour)
	j := models.Job{UserID: u.ID, DedupeKey: "b2-1", Title: "Analyst", Company: "Globex", Status: models.JobStatusApplied, AppliedAt: &applied}
	db.Create(&j)
	db.Create(&models.Profile{UserID: u.ID, FirstName: "Ada", LastName: "L"})
	if _, f := call("GET", "/followups", ""); len(f["followups"].([]any)) != 1 {
		t.Fatalf("followups: %v", f)
	}
	code, f := call("GET", fmt.Sprintf("/jobs/%d/follow-up", j.ID), "")
	if code != 200 || f["due"] != true || f["draft"] == nil {
		t.Fatalf("follow-up: %d %v", code, f)
	}
	if code, f := call("POST", fmt.Sprintf("/jobs/%d/follow-up", j.ID), ""); code != 200 || f["due"] != false || f["follow_ups"] != float64(1) {
		t.Fatalf("sent: %d %v", code, f)
	}

	// The reply check's signed links.
	token, err := digest.EnsureToken(t.Context(), db, u.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	link, _ := url.Parse(followup.AnswerURL("https://app", u.ID, j.ID, token, "replied"))
	qs := link.Query()
	if code, info := call("GET", "/email/reply?"+qs.Encode(), ""); code != 200 || info["company"] != "Globex" {
		t.Fatalf("reply info: %d %v", code, info)
	}
	body := fmt.Sprintf(`{"u":%q,"j":%q,"t":%q,"answer":"rejected"}`, qs.Get("u"), qs.Get("j"), qs.Get("t"))
	if code, info := call("POST", "/email/reply", body); code != 200 || info["outcome"] != "rejected" {
		t.Fatalf("reply: %d %v", code, info)
	}
	bad := fmt.Sprintf(`{"u":%q,"j":"%d","t":%q,"answer":"rejected"}`, qs.Get("u"), j.ID+1, qs.Get("t"))
	if code, _ := call("POST", "/email/reply", bad); code != 404 {
		t.Fatalf("token for another job: %d", code)
	}
}
