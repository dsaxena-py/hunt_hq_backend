package mail

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"strings"
	"time"
)

//go:embed layout.html
var layoutHTML string

var layout = template.Must(template.New("layout").Funcs(template.FuncMap{
	"inc": func(i int) int { return i + 1 },
}).Parse(layoutHTML))

// SiteURL is the public website, linked from every email.
const SiteURL = "https://hunthq.tech"

// email is everything the shared layout can show. The illustrations are
// PNGs served by the dashboard at APP_URL/email/ (frontend repo: public/email,
// drawn in email-art/), because mail clients don't show SVG.
type email struct {
	AppURL, SiteURL string
	Subject         string
	Preheader       string // the preview line in the inbox
	Hero, HeroAlt   string
	Eyebrow         string
	Title           string
	TitleAccent     string // set in italics after Title
	Greeting        string
	Paragraphs      []template.HTML
	Facts           []fact
	Button          *button
	StepsTitle      string
	Steps           []step
	Note            template.HTML
	FallbackURL     string
	Footer          string
}

type fact struct{ Label, Value string }
type button struct{ Label, URL string }
type step struct{ Icon, Title, Text string }

func (e email) Asset(name string) string { return e.AppURL + "/email/" + name }

func (e email) render() (string, error) {
	e.SiteURL = SiteURL
	var buf bytes.Buffer
	if err := layout.Execute(&buf, e); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func greeting(firstName string) string {
	if n := strings.TrimSpace(firstName); n != "" {
		return "Hi " + n + ","
	}
	return "Hi there,"
}

// ResetEmail is the password reset email, with a link that works once
// within ttl.
func ResetEmail(appURL, to, firstName, link string, ttl time.Duration) (Message, error) {
	mins := int(ttl / time.Minute)
	e := email{
		AppURL:      appURL,
		Subject:     "Reset your Hunt HQ password",
		Preheader:   fmt.Sprintf("Use this link within %d minutes to choose a new password.", mins),
		Hero:        "hero-reset.png",
		HeroAlt:     "An open padlock and a key",
		Eyebrow:     "Password reset",
		Title:       "Choose a new",
		TitleAccent: "password.",
		Greeting:    greeting(firstName),
		Paragraphs: []template.HTML{template.HTML(fmt.Sprintf(
			"Someone asked to reset the password for your Hunt HQ account. The button below works once, for the next <strong style=\"color:#1f1c19;\">%d minutes</strong>.", mins))},
		Button:      &button{Label: "Choose a new password", URL: link},
		Note:        "Saving a new password signs you out everywhere, the browser extension included. Didn&rsquo;t ask for this? Ignore this email: your password stays the same.",
		FallbackURL: link,
		Footer:      "You’re getting this because a password reset was requested for this address on Hunt HQ.",
	}
	html, err := e.render()
	if err != nil {
		return Message{}, err
	}
	text := fmt.Sprintf(`%s

Someone asked to reset the password for your Hunt HQ account. To choose a new one, open this link within %d minutes. It works once.

%s

Saving a new password signs you out everywhere, the browser extension included.

Didn't ask for this? Ignore this email: your password stays the same.

Hunt HQ
%s
`, e.Greeting, mins, link, SiteURL)
	return Message{To: to, Subject: e.Subject, Text: text, HTML: html}, nil
}

// WelcomeEmail greets a new account and walks through the first steps.
func WelcomeEmail(appURL, to, firstName string, trialDays int, trialEnds time.Time) (Message, error) {
	start := appURL + "/welcome"
	ends := trialEnds.Format("Jan 2, 2006")
	e := email{
		AppURL:      appURL,
		Subject:     "Welcome to Hunt HQ",
		Preheader:   fmt.Sprintf("Your %d-day free trial has started. Here’s how to get your first morning of jobs.", trialDays),
		Hero:        "hero-welcome.png",
		HeroAlt:     "A desk at sunrise with job cards on a laptop",
		Eyebrow:     "Welcome to Hunt HQ",
		Title:       "Wake up to jobs",
		TitleAccent: "already lined up.",
		Greeting:    greeting(firstName),
		Paragraphs: []template.HTML{
			"Thanks for joining. Hunt HQ gathers new jobs for you every morning and gets the applications ready, so all you do is review them and say yes.",
		},
		Facts: []fact{
			{"Free trial", fmt.Sprintf("%d days", trialDays)},
			{"Trial ends", ends},
			{"Card needed", "None"},
		},
		Button:     &button{Label: "Upload your resume", URL: start},
		StepsTitle: "Three steps to your first morning",
		Steps: []step{
			{"step-resume.png", "Upload your resume", "Hunt HQ reads it once to fill in your profile and suggest your first search."},
			{"step-search.png", "Add a search", "Tell us the roles and places you want. We look on LinkedIn, Indeed, Glassdoor and Workday for you."},
			{"step-morning.png", "Open it with your coffee", "New jobs arrive every morning, with applications prepared where we can. Review them and approve the ones you like."},
		},
		Note:   "Nothing is ever sent to an employer until you approve it.",
		Footer: "You’re getting this because you created a Hunt HQ account with this address.",
	}
	html, err := e.render()
	if err != nil {
		return Message{}, err
	}
	text := fmt.Sprintf(`%s

Welcome to Hunt HQ. Hunt HQ gathers new jobs for you every morning and gets the applications ready, so all you do is review them and say yes.

Your %d-day free trial has started and runs until %s. No card needed.

Three steps to your first morning:

1. Upload your resume. Hunt HQ reads it once to fill in your profile and suggest your first search.
2. Add a search. Tell us the roles and places you want. We look on LinkedIn, Indeed, Glassdoor and Workday for you.
3. Open it with your coffee. New jobs arrive every morning, with applications prepared where we can. Review them and approve the ones you like.

Get started: %s

Nothing is ever sent to an employer until you approve it.

Hunt HQ
%s
`, e.Greeting, trialDays, ends, start, SiteURL)
	return Message{To: to, Subject: e.Subject, Text: text, HTML: html}, nil
}
