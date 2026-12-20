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
	Jobs            []JobRow
	More            string // under the job list, e.g. "and 4 more on your board"
	Unsubscribe     string // link in the footer
}

// JobRow is one job in a list email. Links are answer buttons under it.
type JobRow struct {
	Title, Meta, URL string
	Tags             []string
	Links            []Link
}

// Link is a labelled link in an email.
type Link struct{ Label, URL string }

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

// WelcomeEmail greets a new account and walks through the first steps of
// its mode (Jobs or College).
func WelcomeEmail(appURL, to, firstName string, trialDays int, trialEnds time.Time, mode string) (Message, error) {
	if mode == "college" {
		return collegeWelcome(appURL, to, firstName, trialDays, trialEnds)
	}
	start := appURL + "/welcome"
	ends := trialEnds.Format("Jan 2, 2006")
	e := email{
		AppURL:      appURL,
		Subject:     "Welcome to Hunt HQ",
		Preheader:   fmt.Sprintf("Your %d-day free trial has started. Here’s how to get your first jobs.", trialDays),
		Hero:        "hero-welcome.png",
		HeroAlt:     "A desk at sunrise with job cards on a laptop",
		Eyebrow:     "Welcome to Hunt HQ",
		Title:       "Wake up to jobs",
		TitleAccent: "already lined up.",
		Greeting:    greeting(firstName),
		Paragraphs: []template.HTML{
			"Thanks for joining. Hunt HQ gathers new jobs for you every 4 hours and gets the applications ready, so all you do is review them and say yes.",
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
			{"step-morning.png", "Open it with your coffee", "New jobs arrive every 4 hours, with applications prepared where we can. Review them and approve the ones you like."},
		},
		Note:   "Nothing is ever sent to an employer until you approve it.",
		Footer: "You’re getting this because you created a Hunt HQ account with this address.",
	}
	html, err := e.render()
	if err != nil {
		return Message{}, err
	}
	text := fmt.Sprintf(`%s

Welcome to Hunt HQ. Hunt HQ gathers new jobs for you every 4 hours and gets the applications ready, so all you do is review them and say yes.

Your %d-day free trial has started and runs until %s. No card needed.

Three steps to your first morning:

1. Upload your resume. Hunt HQ reads it once to fill in your profile and suggest your first search.
2. Add a search. Tell us the roles and places you want. We look on LinkedIn, Indeed, Glassdoor and Workday for you.
3. Open it with your coffee. New jobs arrive every 4 hours, with applications prepared where we can. Review them and approve the ones you like.

Get started: %s

Nothing is ever sent to an employer until you approve it.

Hunt HQ
%s
`, e.Greeting, trialDays, ends, start, SiteURL)
	return Message{To: to, Subject: e.Subject, Text: text, HTML: html}, nil
}

// DigestEmail is the daily email of new matches. jobs are the best ones
// (already cut to the most worth listing), total how many are new in all.
func DigestEmail(appURL, to, firstName string, jobs []JobRow, total int, unsubscribe, oneClick string) (Message, error) {
	noun := "jobs"
	if total == 1 {
		noun = "job"
	}
	subject := fmt.Sprintf("%d new %s for you today", total, noun)
	if len(jobs) > 0 {
		subject = fmt.Sprintf("%d new %s for you, including %s", total, noun, jobs[0].Title)
		if len([]rune(subject)) > 90 {
			subject = fmt.Sprintf("%d new %s for you today", total, noun)
		}
	}
	more := ""
	if extra := total - len(jobs); extra > 0 {
		more = fmt.Sprintf("And %d more on your board.", extra)
	}
	board := appURL + "/"
	e := email{
		AppURL:      appURL,
		Subject:     subject,
		Preheader:   "Your new matches, best first. Open your board to apply or skip.",
		Eyebrow:     "Your morning matches",
		Title:       fmt.Sprintf("%d new %s,", total, noun),
		TitleAccent: "best matches first.",
		Greeting:    greeting(firstName),
		Paragraphs: []template.HTML{
			"Here&rsquo;s what&rsquo;s new for your searches since your last email.",
		},
		Jobs:        jobs,
		More:        more,
		Button:      &button{Label: "Open your board", URL: board},
		Footer:      "You’re getting this daily email because you have searches on Hunt HQ. You can turn it off on the Searches page in Hunt HQ, or unsubscribe below.",
		Unsubscribe: unsubscribe,
	}
	html, err := e.render()
	if err != nil {
		return Message{}, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nHere's what's new for your searches since your last email: %d new %s, best matches first.\n\n", e.Greeting, total, noun)
	for _, j := range jobs {
		fmt.Fprintf(&b, "%s\n%s\n", j.Title, j.Meta)
		if len(j.Tags) > 0 {
			fmt.Fprintf(&b, "%s\n", strings.Join(j.Tags, " · "))
		}
		fmt.Fprintf(&b, "%s\n\n", j.URL)
	}
	if more != "" {
		fmt.Fprintf(&b, "%s\n\n", more)
	}
	fmt.Fprintf(&b, "Open your board: %s\n\nHunt HQ\n%s\n\nUnsubscribe from this daily email: %s\n", board, SiteURL, unsubscribe)
	return Message{To: to, Subject: subject, Text: b.String(), HTML: html, Headers: map[string]string{
		"List-Unsubscribe":      "<" + oneClick + ">",
		"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
	}}, nil
}

// CheckinEmail asks whether companies replied to applications sent about
// five days ago. Each job has answer buttons; they open a page that asks
// before saving anything (mail scanners open links).
func CheckinEmail(appURL, to, firstName string, jobs []JobRow, unsubscribe, oneClick string) (Message, error) {
	subject := "Did they reply?"
	if len(jobs) == 1 {
		subject = fmt.Sprintf("Did %s reply?", strings.SplitN(jobs[0].Meta, " · ", 2)[0])
		if len([]rune(subject)) > 80 {
			subject = "Did they reply?"
		}
	}
	noun := "these applications"
	if len(jobs) == 1 {
		noun = "this application"
	}
	e := email{
		AppURL:      appURL,
		Subject:     subject,
		Preheader:   "A quick check on your applications from last week. One tap each.",
		Eyebrow:     "Checking in",
		Title:       "Did they reply?",
		TitleAccent: "One tap each.",
		Greeting:    greeting(firstName),
		Paragraphs: []template.HTML{
			template.HTML("It&rsquo;s been about five days since you sent " + noun + ". Tell us where things stand and we&rsquo;ll keep your pipeline and weekly report up to date."),
			"No reply yet is normal. Hunt HQ will remind you when it&rsquo;s a good time to follow up, with a note you can send.",
		},
		Jobs:        jobs,
		Button:      &button{Label: "Open your pipeline", URL: appURL + "/pipeline"},
		Footer:      "You’re getting this because you applied to jobs through Hunt HQ. You can turn these emails off on the Searches page in Hunt HQ, or unsubscribe below.",
		Unsubscribe: unsubscribe,
	}
	html, err := e.render()
	if err != nil {
		return Message{}, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nIt's been about five days since you sent %s. Did they reply?\n\n", e.Greeting, noun)
	for _, j := range jobs {
		fmt.Fprintf(&b, "%s\n%s\n", j.Title, j.Meta)
		for _, l := range j.Links {
			fmt.Fprintf(&b, "  %s: %s\n", l.Label, l.URL)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "Open your pipeline: %s/pipeline\n\nHunt HQ\n%s\n\nUnsubscribe from these emails: %s\n", appURL, SiteURL, unsubscribe)
	return Message{To: to, Subject: subject, Text: b.String(), HTML: html, Headers: map[string]string{
		"List-Unsubscribe":      "<" + oneClick + ">",
		"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
	}}, nil
}

// collegeWelcome is the welcome email for College hunt. Its claims must
// match what College hunt does.
func collegeWelcome(appURL, to, firstName string, trialDays int, trialEnds time.Time) (Message, error) {
	start := appURL + "/college/welcome"
	ends := trialEnds.Format("Jan 2, 2006")
	e := email{
		AppURL:      appURL,
		Subject:     "Welcome to Hunt HQ College",
		Preheader:   fmt.Sprintf("Your %d-day free trial has started. Here’s how to set up your college shortlist.", trialDays),
		Hero:        "hero-welcome.png",
		HeroAlt:     "A desk at sunrise with cards on a laptop",
		Eyebrow:     "Welcome to Hunt HQ College",
		Title:       "Every application,",
		TitleAccent: "in one place.",
		Greeting:    greeting(firstName),
		Paragraphs: []template.HTML{
			"Thanks for joining. Hunt HQ keeps your college shortlist, deadlines and application progress together, for universities in the US, the UK, Canada, Australia, Germany and India.",
		},
		Facts: []fact{
			{"Free trial", fmt.Sprintf("%d days", trialDays)},
			{"Trial ends", ends},
			{"Card needed", "None"},
		},
		Button:     &button{Label: "Set up your profile", URL: start},
		StepsTitle: "Three steps to get going",
		Steps: []step{
			{"step-resume.png", "Tell us what you want to study", "Your level, fields, countries, intake and test scores."},
			{"step-search.png", "Shortlist programs", "Find universities in the six countries and add the programs you’re considering, with their deadlines."},
			{"step-morning.png", "Track each one", "Move programs from researching to applied to admitted, and see what’s due next."},
		},
		Note:   "Hunt HQ never applies to a university for you.",
		Footer: "You’re getting this because you created a Hunt HQ account with this address.",
	}
	html, err := e.render()
	if err != nil {
		return Message{}, err
	}
	text := fmt.Sprintf(`%s

Welcome to Hunt HQ College. Hunt HQ keeps your college shortlist, deadlines and application progress together, for universities in the US, the UK, Canada, Australia, Germany and India.

Your %d-day free trial has started and runs until %s. No card needed.

Three steps to get going:

1. Tell us what you want to study: your level, fields, countries, intake and test scores.
2. Shortlist programs. Find universities in the six countries and add the programs you’re considering, with their deadlines.
3. Track each one. Move programs from researching to applied to admitted, and see what’s due next.

Get started: %s

Hunt HQ never applies to a university for you.

Hunt HQ
%s
`, e.Greeting, trialDays, ends, start, SiteURL)
	return Message{To: to, Subject: e.Subject, Text: text, HTML: html}, nil
}

// DeadlineEmail reminds a College hunt student of dates coming up:
// application and scholarship deadlines, and dates to answer offers by.
func DeadlineEmail(appURL, to, firstName string, programs []JobRow, unsubscribe, oneClick string) (Message, error) {
	subject := "Dates coming up on your college list"
	if len(programs) == 1 {
		subject = "Coming up: " + programs[0].Title
		if len([]rune(subject)) > 90 {
			subject = "A date is coming up on your college list"
		}
	}
	e := email{
		AppURL:      appURL,
		Subject:     subject,
		Preheader:   "A reminder of what's due soon on your college list.",
		Eyebrow:     "Deadlines",
		Title:       "Coming up",
		TitleAccent: "on your college list.",
		Greeting:    greeting(firstName),
		Paragraphs: []template.HTML{
			"These dates are coming up, as you saved them in Hunt HQ. Check each university&rsquo;s or provider&rsquo;s site for the exact time and time zone.",
		},
		Jobs:        programs,
		Button:      &button{Label: "Open your deadlines", URL: appURL + "/college/deadlines"},
		Footer:      "You’re getting this because you track programs or scholarships in Hunt HQ College. You can turn these emails off on your profile in Hunt HQ, or unsubscribe below.",
		Unsubscribe: unsubscribe,
	}
	html, err := e.render()
	if err != nil {
		return Message{}, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nThese dates are coming up, as you saved them in Hunt HQ. Check each university's or provider's site for the exact time and time zone.\n\n", e.Greeting)
	for _, p := range programs {
		fmt.Fprintf(&b, "%s\n%s\n%s\n\n", p.Title, p.Meta, p.URL)
	}
	fmt.Fprintf(&b, "Open your deadlines: %s/college/deadlines\n\nHunt HQ\n%s\n\nUnsubscribe from these emails: %s\n", appURL, SiteURL, unsubscribe)
	return Message{To: to, Subject: subject, Text: b.String(), HTML: html, Headers: map[string]string{
		"List-Unsubscribe":      "<" + oneClick + ">",
		"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
	}}, nil
}
