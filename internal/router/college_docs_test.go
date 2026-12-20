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

	"github.com/dsaxena-py/hunt_hq_backend/internal/colleges"
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
)

// fakeEssayAI remembers what it was sent.
type fakeEssayAI struct{ last colleges.EssayInput }

func (f *fakeEssayAI) Review(_ context.Context, in colleges.EssayInput) (*models.EssayReview, error) {
	f.last = in
	return &models.EssayReview{Summary: "Good start.", Issues: []models.ReviewPoint{{Quote: "machine learning", Comment: "Why?"}}}, nil
}

func (f *fakeEssayAI) Draft(_ context.Context, in colleges.EssayInput) (*models.EssayDraft, error) {
	f.last = in
	return &models.EssayDraft{Paragraphs: []models.DraftParagraph{{Text: "I built a robot in 2 weeks with 9 friends.", Uses: []string{"F1"}}}}, nil
}

func TestCollegeEssaysAndLetters(t *testing.T) {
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
		u := models.User{Email: email, PasswordHash: "x", Mode: models.ModeCollege}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return u
	}
	u, other := mk("college-docs@example.com"), mk("college-docs-2@example.com")
	t.Cleanup(func() {
		for _, id := range []uint{u.ID, other.ID} {
			for _, m := range []any{&models.LetterRequest{}, &models.Recommender{}, &models.CollegeEssay{}, &models.CollegeProgram{}, &models.CollegeProfile{}, &models.QuotaUse{}} {
				db.Where("user_id = ?", id).Delete(m)
			}
		}
		db.Delete(&u)
		db.Delete(&other)
	})
	y := 2025
	db.Create(&models.CollegeProfile{UserID: u.ID, TargetLevel: "master", TargetCountries: []string{"DE"}, CurrentLevel: "bachelor",
		Field: "Mechanical Engineering", Institution: "IIT Madras", GraduationYear: &y})
	prog := models.CollegeProgram{UserID: u.ID, University: "RWTH Aachen", Country: "DE", Program: "MSc Robotics", Level: "master", Deadline: "2027-03-01", Status: "researching"}
	db.Create(&prog)

	ai := &fakeEssayAI{}
	essays := &colleges.Essays{DB: db, AI: ai}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	as := &u
	priv := r.Group("", func(c *gin.Context) {
		cur := *as
		db.First(&cur, cur.ID)
		handlers.SetUser(c, &cur)
	})
	col := &handlers.CollegeHandler{DB: db, Essays: essays}
	priv.GET("/college/essays", col.ListEssays)
	priv.POST("/college/essays", col.AddEssay)
	priv.GET("/college/essays/:id", col.GetEssay)
	priv.PATCH("/college/essays/:id", col.UpdateEssay)
	priv.DELETE("/college/essays/:id", col.DeleteEssay)
	priv.POST("/college/essays/:id/review", quota(db, plans.EssayReview), col.ReviewEssay)
	priv.POST("/college/essays/:id/draft", quota(db, plans.EssayReview), col.DraftEssay)
	priv.GET("/college/letters", col.Letters)
	priv.POST("/college/recommenders", col.AddRecommender)
	priv.PATCH("/college/recommenders/:id", col.UpdateRecommender)
	priv.DELETE("/college/recommenders/:id", col.DeleteRecommender)
	priv.POST("/college/letters", col.AddLetter)
	priv.PATCH("/college/letters/:id", col.UpdateLetter)
	priv.GET("/college/programs/:id", col.GetProgram)
	priv.DELETE("/college/programs/:id", col.DeleteProgram)

	call := func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	ess := func(out map[string]any) map[string]any { return out["essay"].(map[string]any) }
	wait := func(path, field string) map[string]any {
		var out map[string]any
		for i := 0; i < 100; i++ {
			_, out = call("GET", path, "")
			if ess(out)[field] != "working" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		return out
	}

	code, out := call("POST", "/college/essays", fmt.Sprintf(`{"kind":"motivation_letter","program_id":%d,"word_limit":600}`, prog.ID))
	if code != 201 || ess(out)["title"] != "Motivation letter" {
		t.Fatalf("add: %d %v", code, out)
	}
	id := int(ess(out)["id"].(float64))
	path := fmt.Sprintf("/college/essays/%d", id)
	if code, out = call("POST", "/college/essays", `{"kind":"sop","program_id":999999}`); code != 400 {
		t.Errorf("someone else's program: %d %v", code, out)
	}

	// A draft needs facts; it uses them and the profile, and numbers not in the facts become [number].
	if code, out = call("POST", path+"/draft", ""); code != 400 {
		t.Errorf("draft without facts: %d %v", code, out)
	}
	if code, out = call("PATCH", path, `{"facts":[{"topic":"project","text":"Built a line-following robot with 9 friends"}]}`); code != 200 {
		t.Fatalf("facts: %d %v", code, out)
	}
	if code, out = call("POST", path+"/draft", ""); code != 202 || ess(out)["draft_status"] != "working" {
		t.Fatalf("draft: %d %v", code, out)
	}
	out = wait(path, "draft_status")
	d := ess(out)["draft"].(map[string]any)
	if p := d["paragraphs"].([]any)[0].(map[string]any); p["text"] != "I built a robot in [number] weeks with 9 friends." {
		t.Errorf("draft: %v", d)
	}
	if ai.last.University != "RWTH Aachen" || ai.last.Program != "MSc Robotics" || len(ai.last.Facts) != 2 || ai.last.Facts[1].Key != "P1" {
		t.Errorf("draft input: %+v", ai.last)
	}

	// Review: needs enough words; reviews the current text; stale after edits.
	if code, out = call("PATCH", path, `{"text":"Too short."}`); code != 200 {
		t.Fatal(code, out)
	}
	if code, out = call("POST", path+"/review", ""); code != 400 {
		t.Errorf("short review: %d %v", code, out)
	}
	text := strings.Repeat("I want to study robotics and machine learning at RWTH. ", 6)
	call("PATCH", path, fmt.Sprintf(`{"text":%q}`, text))
	if code, out = call("POST", path+"/review", ""); code != 202 {
		t.Fatalf("review: %d %v", code, out)
	}
	out = wait(path, "review_status")
	if e := ess(out); e["review_status"] != "ready" || e["review_stale"] != false || len(e["review"].(map[string]any)["issues"].([]any)) != 1 {
		t.Errorf("review: %v", e)
	}
	if code, out = call("POST", path+"/review", ""); code != 400 {
		t.Errorf("same text twice: %d %v", code, out)
	}
	_, out = call("PATCH", path, fmt.Sprintf(`{"text":%q}`, text+" And more."))
	if ess(out)["review_stale"] != true || ess(out)["review_status"] != "ready" {
		t.Errorf("stale: %v", ess(out))
	}

	// Free plan: one review or draft a month (the trial is over).
	db.Model(&models.User{}).Where("id = ?", u.ID).Update("trial_ends_at", time.Now().AddDate(0, 0, -1))
	db.Where("user_id = ?", u.ID).Delete(&models.QuotaUse{})
	code, _ = call("POST", path+"/review", "")
	for j := 0; j < 100 && essays.Running(uint(id)); j++ {
		time.Sleep(20 * time.Millisecond)
	}
	if code != 202 {
		t.Errorf("first free review: %d", code)
	}
	call("PATCH", path, fmt.Sprintf(`{"text":%q}`, text+" Changed again."))
	if code, out = call("POST", path+"/review", ""); code != 402 {
		t.Errorf("over the limit: %d %v", code, out)
	}

	// Letters.
	code, out = call("POST", "/college/recommenders", `{"name":"Dr. Meera Iyer","email":"meera@example.edu","relation":"professor"}`)
	if code != 201 {
		t.Fatalf("recommender: %d %v", code, out)
	}
	rid := int(out["recommender"].(map[string]any)["id"].(float64))
	if code, _ = call("POST", "/college/recommenders", `{"name":"X","email":"not an email"}`); code != 400 {
		t.Errorf("bad email: %d", code)
	}
	code, out = call("POST", "/college/letters", fmt.Sprintf(`{"recommender_id":%d,"program_id":%d}`, rid, prog.ID))
	if code != 201 || out["letter"].(map[string]any)["university"] != "RWTH Aachen" || out["letter"].(map[string]any)["status"] != "to_ask" {
		t.Fatalf("letter: %d %v", code, out)
	}
	lid := int(out["letter"].(map[string]any)["id"].(float64))
	if code, _ = call("POST", "/college/letters", fmt.Sprintf(`{"recommender_id":%d,"program_id":%d}`, rid, prog.ID)); code != 400 {
		t.Errorf("duplicate letter: %d", code)
	}
	if code, out = call("PATCH", fmt.Sprintf("/college/letters/%d", lid), `{"status":"agreed","due":"2027-02-15"}`); code != 200 || out["letter"].(map[string]any)["status"] != "agreed" {
		t.Errorf("update letter: %d %v", code, out)
	}
	_, out = call("GET", "/college/letters", "")
	if rs := out["recommenders"].([]any); len(rs) != 1 || len(rs[0].(map[string]any)["letters"].([]any)) != 1 {
		t.Errorf("letters: %v", out)
	}
	_, out = call("GET", fmt.Sprintf("/college/programs/%d", prog.ID), "")
	if len(out["essays"].([]any)) != 1 || out["letters"].([]any)[0].(map[string]any)["name"] != "Dr. Meera Iyer" {
		t.Errorf("program docs: %v", out)
	}

	// Others see nothing.
	as = &other
	for _, p := range []string{path, fmt.Sprintf("/college/recommenders/%d", rid), fmt.Sprintf("/college/letters/%d", lid)} {
		method := "GET"
		if !strings.HasPrefix(p, "/college/essays") {
			method = "PATCH"
		}
		if code, _ = call(method, p, `{"notes":"x"}`); code != 404 {
			t.Errorf("other user %s %s: %d", method, p, code)
		}
	}
	as = &u

	// Removing the program removes its letters and unlinks its essays.
	if code, _ = call("DELETE", fmt.Sprintf("/college/programs/%d", prog.ID), ""); code != 204 {
		t.Fatalf("delete program: %d", code)
	}
	var n int64
	db.Model(&models.LetterRequest{}).Where("user_id = ?", u.ID).Count(&n)
	_, out = call("GET", path, "")
	if n != 0 || ess(out)["program_id"] != nil {
		t.Errorf("after delete: letters %d, essay %v", n, ess(out)["program_id"])
	}
	if code, _ = call("DELETE", fmt.Sprintf("/college/recommenders/%d", rid), ""); code != 204 {
		t.Errorf("delete recommender: %d", code)
	}
}
