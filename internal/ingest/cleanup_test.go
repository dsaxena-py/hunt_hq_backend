package ingest

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Needs a throwaway Postgres database (its tables are wiped):
// TEST_DATABASE_URL=postgres://postgres:postgres@localhost:5432/hunt_test?sslmode=disable
func TestDeleteOld(t *testing.T) {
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
	db.Exec("TRUNCATE users, jobs, expired_jobs RESTART IDENTITY CASCADE")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	u := models.User{Email: "old@example.com", PasswordHash: "x"}
	must(db.Create(&u).Error)
	ago := func(days int) *time.Time { t := time.Now().AddDate(0, 0, -days); return &t }

	job := func(title, status string, posted *time.Time) models.Job {
		j := models.Job{UserID: u.ID, Source: "test", DedupeKey: DedupeKey("Acme", title, "NYC"), Title: title,
			Company: "Acme", Location: "NYC", Status: status, PostedAt: posted}
		must(db.Create(&j).Error)
		return j
	}
	job("old new", models.JobStatusNew, ago(11))
	job("old skipped", models.JobStatusSkipped, ago(30))
	job("fresh", models.JobStatusNew, ago(9))
	job("old applied", models.JobStatusApplied, ago(40))
	job("old ready", models.JobStatusReady, ago(40))
	failed := job("old failed app", models.JobStatusNew, ago(12))
	must(db.Create(&models.Application{UserID: u.ID, JobID: failed.ID, Status: models.AppFailed}).Error)
	review := job("old needs review", models.JobStatusNew, ago(12))
	must(db.Create(&models.Application{UserID: u.ID, JobID: review.ID, Status: models.AppNeedsReview}).Error)
	undated := job("undated", models.JobStatusNew, nil)
	must(db.Model(&undated).UpdateColumn("created_at", *ago(15)).Error)
	job("undated fresh", models.JobStatusNew, nil)

	s := &Service{DB: db, JobMaxAgeDays: 10}
	n, err := s.DeleteOld(context.Background())
	must(err)
	if n != 4 {
		t.Errorf("deleted %d, want 4", n)
	}
	var left []string
	must(db.Model(&models.Job{}).Where("user_id = ?", u.ID).Order("id").Pluck("title", &left).Error)
	want := []string{"fresh", "old applied", "old ready", "old needs review", "undated fresh"}
	if len(left) != len(want) {
		t.Fatalf("left %v, want %v", left, want)
	}
	for i := range want {
		if left[i] != want[i] {
			t.Fatalf("left %v, want %v", left, want)
		}
	}

	// A deleted job isn't stored again, nor is a new one posted too long ago.
	posted := time.Now().AddDate(0, 0, -1)
	created, err := s.store(context.Background(), u.ID, []sources.Job{
		{Source: "test", Title: "old new", Company: "Acme", Location: "NYC", PostedAt: &posted},
		{Source: "test", Title: "stale", Company: "Acme", Location: "NYC", PostedAt: ago(20)},
		{Source: "test", Title: "brand new", Company: "Acme", Location: "NYC", PostedAt: &posted},
	}, Origin{}, nil)
	must(err)
	if len(created) != 1 || created[0].Title != "brand new" {
		t.Errorf("stored %+v, want only brand new", created)
	}

	// Off when the age is 0.
	if n, err := (&Service{DB: db}).DeleteOld(context.Background()); err != nil || n != 0 {
		t.Errorf("disabled: %d, %v", n, err)
	}
}
