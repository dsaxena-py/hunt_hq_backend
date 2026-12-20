package reminders

import (
	"context"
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

func TestStep(t *testing.T) {
	for days, want := range map[int]int{-1: 0, 0: 2, 2: 2, 3: 7, 7: 7, 8: 14, 14: 14, 15: 0} {
		if got := Step(days); got != want {
			t.Errorf("Step(%d) = %d, want %d", days, got, want)
		}
	}
}

func TestSendDue(t *testing.T) {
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
	// Nobody else in the shared test database should get these.
	db.Exec("UPDATE users SET deadline_email = false")
	mk := func(email, mode string) models.User {
		db.Where("email = ?", email).Delete(&models.User{})
		u := models.User{Email: email, PasswordHash: "x", Mode: mode, IPCountry: "US"}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return u
	}
	student := mk("deadlines@example.com", models.ModeCollege)
	jobs := mk("deadlines-jobs@example.com", models.ModeJobs)
	t.Cleanup(func() {
		for _, u := range []models.User{student, jobs} {
			db.Where("user_id = ?", u.ID).Delete(&models.CollegeProgram{})
			db.Where("user_id = ?", u.ID).Delete(&models.Scholarship{})
			db.Delete(&u)
		}
	})
	add := func(u models.User, uni, deadline, status string) models.CollegeProgram {
		p := models.CollegeProgram{UserID: u.ID, University: uni, Country: "US", Deadline: deadline, Status: status}
		if err := db.Create(&p).Error; err != nil {
			t.Fatal(err)
		}
		return p
	}
	soon := add(student, "Soon University", "2027-01-08", models.ProgramResearching)
	add(student, "Later University", "2027-01-20", models.ProgramApplying)
	add(student, "Sent University", "2027-01-03", models.ProgramSubmitted)
	add(jobs, "Jobs Mode University", "2027-01-08", models.ProgramResearching)

	box := &inbox{}
	s := &Service{DB: db, Mail: box, AppURL: "https://app.example"}
	morning := time.Date(2027, 1, 1, 14, 0, 0, 0, time.UTC) // 9am US Eastern

	if n, err := s.SendDue(ctx, morning.Add(-6*time.Hour)); err != nil || n != 0 {
		t.Fatalf("before 8am: %d, %v", n, err)
	}
	if n, err := s.SendDue(ctx, morning); err != nil || n != 1 {
		t.Fatalf("SendDue = %d, %v", n, err)
	}
	m := box.msgs[0]
	if m.To != student.Email || m.Subject != "Coming up: Soon University" || !strings.Contains(m.Text, "in 7 days") ||
		strings.Contains(m.Text, "Later University") || strings.Contains(m.Text, "Sent University") ||
		!strings.Contains(m.Headers["List-Unsubscribe"], "list=deadlines") {
		t.Fatalf("email: %q %v\n%s", m.Subject, m.Headers, m.Text)
	}
	// Once per step.
	if n, _ := s.SendDue(ctx, morning.Add(time.Hour)); n != 0 {
		t.Errorf("sent the same step twice")
	}
	// The 2-day step, five days later.
	if n, _ := s.SendDue(ctx, morning.AddDate(0, 0, 5)); n != 1 || !strings.Contains(box.msgs[1].Text, "in 2 days") {
		t.Errorf("2-day step: %d emails, %q", len(box.msgs), box.msgs[len(box.msgs)-1].Text)
	}
	// A new deadline counts afresh.
	db.Model(&soon).Update("deadline", "2027-01-10")
	if n, _ := s.SendDue(ctx, morning.AddDate(0, 0, 5)); n != 1 {
		t.Errorf("changed deadline: %d", n)
	}

	// Offers to answer and scholarship deadlines, in one email.
	offer := add(student, "Offer University", "", models.ProgramAdmitted)
	db.Model(&offer).Update("reply_by", "2027-01-15")
	db.Create(&models.Scholarship{UserID: student.ID, Name: "Merit Award", Provider: "Some Foundation", Deadline: "2027-01-14", Status: models.ScholarshipApplying})
	db.Create(&models.Scholarship{UserID: student.ID, Name: "Won Award", Deadline: "2027-01-14", Status: models.ScholarshipAwarded})
	if n, _ := s.SendDue(ctx, morning.AddDate(0, 0, 7)); n != 1 {
		t.Fatalf("offer and scholarship: %d", n)
	}
	m = box.msgs[len(box.msgs)-1]
	if !strings.Contains(m.Text, "Reply to the offer by Jan 15, 2027 (in 7 days)") || !strings.Contains(m.Text, "Some Foundation · Scholarship deadline Jan 14, 2027 (in 6 days)") ||
		strings.Contains(m.Text, "Won Award") || !strings.Contains(m.Text, "/college/scholarships") {
		t.Errorf("offer and scholarship email:\n%s", m.Text)
	}
	if n, _ := s.SendDue(ctx, morning.AddDate(0, 0, 7).Add(time.Hour)); n != 0 {
		t.Errorf("sent the offer step twice")
	}

	var token string
	db.Model(&models.User{}).Where("id = ?", student.ID).Pluck("email_token", &token)
	if ok, err := Unsubscribe(ctx, db, token); !ok || err != nil {
		t.Fatalf("unsubscribe: %v %v", ok, err)
	}
	db.Model(&soon).Update("deadline", "2027-01-12")
	if n, _ := s.SendDue(ctx, morning.AddDate(0, 0, 5)); n != 0 {
		t.Errorf("sent after unsubscribing")
	}
}
