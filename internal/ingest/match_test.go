package ingest

import (
	"context"
	"os"
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/match"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
	"gorm.io/datatypes"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// New jobs are scored against the parsed resume and flagged when the
// employer is a staffing agency; a new resume rescores them.
func TestStoreScoresJobs(t *testing.T) {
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
	ctx := context.Background()
	u := models.User{Email: "scores@example.com", PasswordHash: "x"}
	db.Where("email = ?", u.Email).Delete(&models.User{})
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("user_id = ?", u.ID).Delete(&models.Job{})
		db.Where("user_id = ?", u.ID).Delete(&models.Resume{})
		db.Delete(&u)
	})
	s := &Service{DB: db}
	jobs := []sources.Job{
		{Source: "test", Title: "Frontend Engineer", Company: "Globex", Location: "Austin, TX", Description: "React, TypeScript and GraphQL."},
		{Source: "test", Title: "Data Engineer", Company: "Robert Half", Location: "Austin, TX", Description: "Spark and Airflow."},
	}
	// Without a resume: no score.
	if _, err := s.Store(ctx, u.ID, jobs[:1], nil); err != nil {
		t.Fatal(err)
	}
	var j models.Job
	db.Where("user_id = ? AND company = ?", u.ID, "Globex").First(&j)
	if j.MatchScore != nil || j.Staffing {
		t.Fatalf("no resume yet: score %v staffing %v", j.MatchScore, j.Staffing)
	}
	// With a parsed resume, new jobs get scored...
	doc := models.ResumeDoc{Headline: "Frontend Engineer", Skills: []string{"React", "TypeScript"}}
	r := models.Resume{UserID: u.ID, FileName: "r.pdf", ContentType: "application/pdf", Size: 1, Data: []byte("x"),
		ParseStatus: models.ResumeParsed, Parsed: datatypes.NewJSONType(doc)}
	if err := db.Create(&r).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store(ctx, u.ID, jobs[1:], nil); err != nil {
		t.Fatal(err)
	}
	var d models.Job
	db.Where("user_id = ? AND company = ?", u.ID, "Robert Half").First(&d)
	if d.MatchScore == nil || *d.MatchScore > 20 || !d.Staffing || len(d.MatchMissing) != 2 {
		t.Errorf("data job: score %v staffing %v missing %v", d.MatchScore, d.Staffing, d.MatchMissing)
	}
	// ...and a rescore catches up the older one.
	if err := match.RescoreUser(ctx, db, u.ID); err != nil {
		t.Fatal(err)
	}
	j = models.Job{}
	db.Where("user_id = ? AND company = ?", u.ID, "Globex").First(&j)
	if j.MatchScore == nil || *j.MatchScore < 60 || len(j.MatchHits) != 2 {
		t.Errorf("frontend job after rescore: score %v hits %v missing %v", j.MatchScore, j.MatchHits, j.MatchMissing)
	}
	// Without the resume, scores go away.
	db.Where("user_id = ?", u.ID).Delete(&models.Resume{})
	match.RescoreUser(ctx, db, u.ID)
	j = models.Job{}
	db.Where("user_id = ? AND company = ?", u.ID, "Globex").First(&j)
	if j.MatchScore != nil || len(j.MatchHits) != 0 {
		t.Errorf("after removing the resume: %v %v", j.MatchScore, j.MatchHits)
	}
}
