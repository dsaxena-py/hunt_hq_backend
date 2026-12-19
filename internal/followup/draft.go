package followup

import (
	"fmt"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// Draft is a follow-up the user can copy and send themselves: an email and
// a short note for LinkedIn (which allows 300 characters).
type Draft struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
	Note    string `json:"note"`
}

// MaxNote is LinkedIn's limit for a connection note.
const MaxNote = 300

// Write drafts a follow-up for a job. It only uses facts the app knows:
// the job, when the user applied, their name and contact details, and the
// skills the posting asks for that are on their resume (the match hits).
func Write(j models.Job, p models.Profile) Draft {
	name := strings.TrimSpace(p.FirstName + " " + p.LastName)
	first := strings.TrimSpace(p.FirstName)
	when := "recently"
	if j.AppliedAt != nil {
		when = "on " + j.AppliedAt.Format("January 2")
	}
	skills := skillsPhrase(j.MatchHits)

	var body strings.Builder
	var d Draft
	if j.FollowUps == 0 {
		d.Subject = fmt.Sprintf("Following up on my application: %s", j.Title)
		fmt.Fprintf(&body, "Hello %s team,\n\n", j.Company)
		fmt.Fprintf(&body, "I applied for the %s role %s and wanted to follow up. I'm still very interested in the position", j.Title, when)
		if skills != "" {
			fmt.Fprintf(&body, ", and my experience with %s lines up well with what you're looking for", skills)
		}
		body.WriteString(".\n\nI'd be glad to share more about my background or answer any questions. Thank you for your time and consideration.\n\n")
	} else {
		d.Subject = fmt.Sprintf("Checking in: %s application", j.Title)
		fmt.Fprintf(&body, "Hello %s team,\n\n", j.Company)
		fmt.Fprintf(&body, "I wanted to check in once more about my application for the %s role, which I sent %s. I remain interested and would welcome the chance to talk.\n\n", j.Title, when)
		body.WriteString("If the role has been filled, I'd be grateful to know so I can plan accordingly. Thank you for your time.\n\n")
	}
	body.WriteString("Best regards,\n")
	if name != "" {
		body.WriteString(name + "\n")
	}
	for _, line := range []string{p.Phone, p.LinkedInURL} {
		if line = strings.TrimSpace(line); line != "" {
			body.WriteString(line + "\n")
		}
	}
	d.Body = strings.TrimRight(body.String(), "\n")

	note := fmt.Sprintf("Hi, I applied for the %s role at %s %s and wanted to say I'm very interested", j.Title, j.Company, when)
	if skills != "" && len(note)+len(skills)+40 < MaxNote {
		note += fmt.Sprintf(", especially given my experience with %s", skills)
	}
	note += ". Happy to share anything that helps. Thank you!"
	if first != "" {
		note += " " + first
	}
	if r := []rune(note); len(r) > MaxNote {
		note = string(r[:MaxNote-1]) + "…"
	}
	d.Note = note
	return d
}

// skillsPhrase joins up to two skills: "SQL and Tableau".
func skillsPhrase(hits []string) string {
	var s []string
	for _, h := range hits {
		if h = strings.TrimSpace(h); h != "" {
			s = append(s, h)
		}
		if len(s) == 2 {
			break
		}
	}
	return strings.Join(s, " and ")
}

// NextDue is when the next follow-up is due for an applied job without an
// outcome, or nil when no more are planned.
func NextDue(j models.Job) *time.Time {
	if j.Status != models.JobStatusApplied || j.Outcome != "" || j.AppliedAt == nil || j.FollowUps >= MaxFollowUps {
		return nil
	}
	from := *j.AppliedAt
	if j.FollowedUpAt != nil && j.FollowedUpAt.After(from) {
		from = *j.FollowedUpAt
	}
	t := from.Add(FollowUpAfter)
	if !j.AppliedAt.Add(FollowUpWithin).After(t) {
		return nil
	}
	return &t
}
