package digest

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
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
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

func (b *inbox) to(addr string) []mail.Message {
	var out []mail.Message
	for _, m := range b.msgs {
		if m.To == addr {
			out = append(out, m)
		}
	}
	return out
}

func TestDigest(t *testing.T) {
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
	var users []models.User
	user := func(email, country string) models.User {
		db.Where("email = ?", email).Delete(&models.User{})
		u := models.User{Email: email, PasswordHash: "x", IPCountry: country}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		db.Where("user_id = ?", u.ID).Delete(&models.Job{})
		db.Where("user_id = ?", u.ID).Delete(&models.HiddenCompany{})
		users = append(users, u)
		return u
	}
	us := user("digest-us@example.com", "US")
	in := user("digest-in@example.com", "IN")
	off := user("digest-off@example.com", "US")
	none := user("digest-none@example.com", "US")
	college := user("digest-college@example.com", "US")
	db.Model(&models.User{}).Where("id = ?", college.ID).Update("mode", models.ModeCollege)
	t.Cleanup(func() {
		for _, u := range users {
			db.Where("user_id = ?", u.ID).Delete(&models.Job{})
			db.Where("user_id = ?", u.ID).Delete(&models.HiddenCompany{})
			db.Delete(&u)
		}
	})
	db.Model(&models.User{}).Where("id = ?", off.ID).Update("digest_email", false)

	// Jobs found an hour before the US send time.
	ny := Zone("us")
	sendAt := time.Date(2026, 12, 21, 8, 5, 0, 0, ny) // Monday 8:05 New York
	found := sendAt.Add(-time.Hour)
	n := 0
	job := func(u models.User, title, company string, score int, status string) {
		n++
		s := score
		j := models.Job{UserID: u.ID, DedupeKey: title + company + u.Email, Source: "test", Title: title, Company: company,
			Status: status, CompanyKey: visa.Key(company), MatchScore: &s, Location: "Austin, TX"}
		min := 120000.0
		max := 150000.0
		if score == 90 {
			j.SalaryMin, j.SalaryMax, j.SalaryPeriod = &min, &max, "YEAR"
		}
		if err := db.Create(&j).Error; err != nil {
			t.Fatal(err)
		}
		db.Model(&j).Update("created_at", found)
	}
	for i := 0; i < 10; i++ {
		job(us, "Role "+string(rune('A'+i)), "Co "+string(rune('A'+i)), 10+i, "new")
	}
	job(us, "Top Role", "Globex", 90, "new")
	job(us, "Hidden Role", "Hooli", 99, "new")
	job(us, "Saved Role", "Initech", 95, "saved")
	db.Create(&models.HiddenCompany{UserID: us.ID, Name: "Hooli", Key: visa.Key("Hooli")})
	job(in, "India Role", "Infosys", 50, "new")
	job(off, "Off Role", "Acme", 50, "new")
	job(college, "College Role", "Acme", 50, "new") // saved searches from before switching to College

	box := &inbox{}
	svc := &Service{DB: db, Mail: box, AppURL: "https://app.test"}

	// 7:55 in New York: too early for the US; India (18:25) is past its window.
	if _, err := svc.SendDue(ctx, sendAt.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(box.to(us.Email)) != 0 || len(box.to(in.Email)) != 0 {
		t.Fatalf("sent too early: %d", len(box.msgs))
	}
	if _, err := svc.SendDue(ctx, sendAt); err != nil {
		t.Fatal(err)
	}
	got := box.to(us.Email)
	if len(got) != 1 {
		t.Fatalf("US emails at 8:05: %d", len(got))
	}
	m := got[0]
	if !strings.HasPrefix(m.Subject, "11 new jobs for you, including Top Role") {
		t.Errorf("subject %q", m.Subject)
	}
	for _, want := range []string{"Top Role", "90% match", "$120k–$150k/yr", "Globex · Austin, TX", "And 3 more on your board.", "https://app.test/unsubscribe?t="} {
		if !strings.Contains(m.HTML, want) || (!strings.Contains(m.Text, want) && want != "And 3 more on your board.") {
			t.Errorf("email lacks %q", want)
		}
	}
	for _, bad := range []string{"Hidden Role", "Saved Role", "Role A"} {
		if strings.Contains(m.HTML, bad+"<") || strings.Contains(m.Text, bad+"\n") {
			t.Errorf("email lists %q", bad)
		}
	}
	if !strings.HasPrefix(m.Headers["List-Unsubscribe"], "<https://app.test/unsubscribe/one-click?t=") ||
		m.Headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" {
		t.Errorf("headers %v", m.Headers)
	}
	if len(box.to(off.Email)) != 0 || len(box.to(none.Email)) != 0 || len(box.to(college.Email)) != 0 {
		t.Error("emailed a user who turned it off, has no jobs, or is in College mode")
	}

	// Once a day: a later check the same morning sends nothing.
	svc.SendDue(ctx, sendAt.Add(90*time.Minute))
	if len(box.to(us.Email)) != 1 {
		t.Errorf("second US email the same day")
	}

	// India's morning: 8:05 in Kolkata.
	kol := Zone("in")
	inAt := time.Date(2026, 12, 22, 8, 5, 0, 0, kol)
	db.Model(&models.Job{}).Where("user_id = ?", in.ID).Update("created_at", inAt.Add(-2*time.Hour))
	svc.SendDue(ctx, inAt)
	if got := box.to(in.Email); len(got) != 1 || !strings.Contains(got[0].Subject, "1 new job for you") {
		t.Errorf("India email: %+v", got)
	}

	// The next US morning, with nothing new since yesterday: no email.
	svc.SendDue(ctx, sendAt.Add(24*time.Hour))
	if len(box.to(us.Email)) != 1 {
		t.Errorf("emailed with nothing new")
	}

	// Unsubscribing with the token turns it off.
	var u models.User
	db.First(&u, us.ID)
	if ok, err := Unsubscribe(ctx, db, u.EmailToken); !ok || err != nil {
		t.Fatalf("unsubscribe: %v %v", ok, err)
	}
	db.First(&u, us.ID)
	if u.DigestEmail {
		t.Error("still subscribed")
	}
	if ok, _ := Unsubscribe(ctx, db, "nope"); ok {
		t.Error("a bad token unsubscribed someone")
	}
}

func TestSalary(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		j    models.Job
		want string
	}{
		{models.Job{SalaryMin: f(70000), SalaryMax: f(85000), SalaryPeriod: "YEAR"}, "$70k–$85k/yr"},
		{models.Job{SalaryMin: f(45), SalaryPeriod: "HOUR"}, "$45/hr"},
		{models.Job{SalaryMin: f(1200000), SalaryMax: f(1800000), SalaryPeriod: "YEAR", Country: "IN"}, "₹12–18 LPA"},
		{models.Job{SalaryMax: f(650000), Country: "in"}, "₹6.5 LPA"},
		{models.Job{}, ""},
	}
	for _, c := range cases {
		if got := Salary(c.j); got != c.want {
			t.Errorf("Salary(%v) = %q, want %q", c.want, got, c.want)
		}
	}
}
