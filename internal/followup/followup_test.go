package followup

import (
	"context"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/mail"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

type inbox struct {
	mu   sync.Mutex
	msgs []mail.Message
}

func (b *inbox) Send(_ context.Context, m mail.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.msgs = append(b.msgs, m)
	return nil
}

func TestCheckin(t *testing.T) {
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
	ctx := context.Background()
	db.Where("email = ?", "checkin@example.com").Delete(&models.User{})
	u := models.User{Email: "checkin@example.com", PasswordHash: "x", IPCountry: "US"}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("user_id = ?", u.ID).Delete(&models.Job{})
		db.Where("user_id = ?", u.ID).Delete(&models.Profile{})
		db.Delete(&u)
	})
	db.Create(&models.Profile{UserID: u.ID, FirstName: "Ada", LastName: "Lovelace", Phone: "555-0100"})

	// 10am in New York.
	now := time.Date(2026, 5, 12, 14, 0, 0, 0, time.UTC)
	ago := func(d int) *time.Time { t := now.Add(-time.Duration(d) * 24 * time.Hour); return &t }
	job := func(key, title string, applied *time.Time, outcome string) models.Job {
		j := models.Job{UserID: u.ID, DedupeKey: "checkin-" + key, Title: title, Company: "Acme " + key,
			Status: models.JobStatusApplied, AppliedAt: applied, Outcome: outcome,
			MatchHits: []string{"SQL", "Tableau", "Python"}}
		if err := db.Create(&j).Error; err != nil {
			t.Fatal(err)
		}
		return j
	}
	due1 := job("a", "Data Analyst", ago(6), "")
	job("b", "Too new", ago(2), "")
	job("c", "Already replied", ago(8), models.OutcomeReplied)
	job("d", "Too old", ago(50), "")

	box := &inbox{}
	s := &Service{DB: db, Mail: box, AppURL: "https://app.example"}
	if n, err := s.SendDue(ctx, now); err != nil || n != 1 {
		t.Fatalf("SendDue = %d, %v", n, err)
	}
	if len(box.msgs) != 1 {
		t.Fatalf("emails = %d", len(box.msgs))
	}
	m := box.msgs[0]
	if m.Subject != "Did Acme a reply?" || !strings.Contains(m.HTML, "Data Analyst") || strings.Contains(m.HTML, "Too new") ||
		strings.Contains(m.HTML, "Already replied") || strings.Contains(m.HTML, "Too old") {
		t.Fatalf("email: %q\n%s", m.Subject, m.Text)
	}
	if !strings.Contains(m.Headers["List-Unsubscribe"], "list=checkin") {
		t.Errorf("unsubscribe header = %q", m.Headers["List-Unsubscribe"])
	}
	// Once a day, and each job is asked about once.
	if n, _ := s.SendDue(ctx, now.Add(time.Hour)); n != 0 {
		t.Fatalf("second send = %d", n)
	}
	if n, _ := s.SendDue(ctx, now.Add(24*time.Hour)); n != 0 {
		t.Fatalf("next day = %d", n)
	}

	// The answer links work for their job only.
	var link string
	for _, line := range strings.Split(m.Text, "\n") {
		if strings.Contains(line, "Interview: ") {
			link = strings.TrimSpace(strings.SplitN(line, ": ", 2)[1])
		}
	}
	lu, err := url.Parse(link)
	if err != nil || lu.Path != "/reply" {
		t.Fatalf("link = %q", link)
	}
	q := lu.Query()
	if q.Get("a") != models.OutcomeInterview || q.Get("j") == "" {
		t.Fatalf("link query = %v", q)
	}
	var stored models.User
	db.First(&stored, u.ID)
	j, err := Verify(ctx, db, u.ID, due1.ID, q.Get("t"))
	if err != nil || j.ID != due1.ID {
		t.Fatalf("Verify = %v, %v", j, err)
	}
	if _, err := Verify(ctx, db, u.ID, due1.ID+1, q.Get("t")); err == nil {
		t.Fatal("a token works for another job")
	}
	if _, err := Verify(ctx, db, u.ID, due1.ID, strings.Repeat("0", 40)); err == nil {
		t.Fatal("a made-up token works")
	}
	if err := Record(ctx, db, j, AnswerNoReply, now); err != nil {
		t.Fatal(err)
	}
	db.First(j, j.ID)
	if j.NoReplyAt == nil || j.Outcome != "" {
		t.Fatalf("no reply: %+v", j)
	}
	if err := Record(ctx, db, j, models.OutcomeInterview, now); err != nil {
		t.Fatal(err)
	}
	db.First(j, j.ID)
	if j.Outcome != models.OutcomeInterview || j.OutcomeAt == nil {
		t.Fatalf("interview: %+v", j)
	}

	// Follow-ups: due a week after applying, without an outcome.
	f := job("e", "Product Analyst", ago(8), "")
	jobs, err := Due(ctx, db, u.ID, now)
	if err != nil || len(jobs) != 1 || jobs[0].ID != f.ID {
		t.Fatalf("Due = %v, %v", jobs, err)
	}
	if !IsDue(jobs[0], now) {
		t.Fatal("IsDue = false")
	}
	d := Write(jobs[0], models.Profile{FirstName: "Ada", LastName: "Lovelace", Phone: "555-0100"})
	if !strings.Contains(d.Body, "Product Analyst") || !strings.Contains(d.Body, "SQL and Tableau") ||
		!strings.Contains(d.Body, "Ada Lovelace") || len([]rune(d.Note)) > MaxNote || strings.Contains(d.Body, "Python") {
		t.Fatalf("draft = %+v", d)
	}
	// After a follow-up, the next is due a week later.
	db.Model(&models.Job{}).Where("id = ?", f.ID).Updates(map[string]any{"follow_ups": 1, "followed_up_at": now})
	if jobs, _ := Due(ctx, db, u.ID, now.Add(24*time.Hour)); len(jobs) != 0 {
		t.Fatalf("due right after a follow-up: %v", jobs)
	}
	found := false
	jobs, _ = Due(ctx, db, u.ID, now.Add(8*24*time.Hour))
	for _, j := range jobs {
		found = found || j.ID == f.ID
	}
	if !found {
		t.Fatalf("second follow-up not due: %v", jobs)
	}
	db.First(&f, f.ID)
	if second := Write(f, models.Profile{FirstName: "Ada"}); !strings.Contains(second.Subject, "Checking in") {
		t.Fatalf("second draft = %+v", second)
	}

	// Unsubscribing from check-ins leaves the daily email on.
	if ok, err := Unsubscribe(ctx, db, stored.EmailToken); err != nil || !ok {
		t.Fatalf("Unsubscribe = %v, %v", ok, err)
	}
	db.First(&stored, u.ID)
	if stored.CheckinEmail || !stored.DigestEmail {
		t.Fatalf("after unsubscribe: checkin %v digest %v", stored.CheckinEmail, stored.DigestEmail)
	}
}
