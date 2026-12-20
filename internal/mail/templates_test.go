package mail

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Set MAIL_PREVIEW_DIR to write the rendered emails there, to look at them
// in a browser (with MAIL_PREVIEW_APP_URL pointing at the frontend's public
// folder, e.g. file:///path/to/hunt_hq_frontend/public, for the images).
func preview(t *testing.T, name string, m Message) {
	dir := os.Getenv("MAIL_PREVIEW_DIR")
	if dir == "" {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(m.HTML), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appURL() string {
	if u := os.Getenv("MAIL_PREVIEW_APP_URL"); u != "" {
		return u
	}
	return "https://app.example.com"
}

func TestResetEmail(t *testing.T) {
	link := "https://app.example.com/reset-password?token=abc_123"
	m, err := ResetEmail(appURL(), "alex@example.com", "Alex", link, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	preview(t, "reset.html", m)
	for _, want := range []string{link, "60 minutes", "Hi Alex,", "/email/hero-reset.png", "/email/logo.png"} {
		if !strings.Contains(m.HTML, want) {
			t.Errorf("HTML lacks %q", want)
		}
	}
	if !strings.Contains(m.Text, link) || m.To != "alex@example.com" {
		t.Errorf("text or recipient wrong: %q", m.Text)
	}
}

func TestWelcomeEmail(t *testing.T) {
	m, err := WelcomeEmail(appURL(), "sam@example.com", "Sam", 14, time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC), "jobs")
	if err != nil {
		t.Fatal(err)
	}
	preview(t, "welcome.html", m)
	for _, want := range []string{"Hi Sam,", "14 days", "Jan 2, 2027", "/welcome", "Step 3", "step-morning.png"} {
		if !strings.Contains(m.HTML, want) {
			t.Errorf("HTML lacks %q", want)
		}
	}
	if !strings.Contains(m.Text, "Jan 2, 2027") {
		t.Errorf("text lacks the trial end: %q", m.Text)
	}
}

func TestNamesAreEscaped(t *testing.T) {
	m, err := WelcomeEmail(appURL(), "x@example.com", `<img src=x onerror=alert(1)>`, 14, time.Now(), "jobs")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.HTML, "<img src=x") {
		t.Error("first name was not escaped")
	}
	m, _ = WelcomeEmail(appURL(), "x@example.com", "  ", 14, time.Now(), "jobs")
	if !strings.Contains(m.HTML, "Hi there,") {
		t.Error("blank name should fall back to a plain greeting")
	}
}

func TestCollegeWelcomeEmail(t *testing.T) {
	m, err := WelcomeEmail(appURL(), "sam@example.com", "Sam", 14, time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC), "college")
	if err != nil {
		t.Fatal(err)
	}
	preview(t, "welcome-college.html", m)
	for _, want := range []string{"Hi Sam,", "Hunt HQ College", "/college/welcome", "Germany", "never applies to a university"} {
		if !strings.Contains(m.HTML, want) || !strings.Contains(m.Text, strings.ReplaceAll(want, "’", "’")) {
			t.Errorf("college welcome lacks %q", want)
		}
	}
	for _, jobsOnly := range []string{"employer", "LinkedIn", "every 4 hours"} {
		if strings.Contains(m.HTML, jobsOnly) {
			t.Errorf("college welcome mentions %q", jobsOnly)
		}
	}
}
