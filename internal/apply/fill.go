package apply

import (
	"strconv"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// Applicant is what the form filler knows about the user.
type Applicant struct {
	Email     string
	Profile   models.Profile
	HasResume bool
}

func (a Applicant) FullName() string {
	return strings.TrimSpace(a.Profile.FirstName + " " + a.Profile.LastName)
}

func (a Applicant) Location() string {
	var parts []string
	for _, p := range []string{a.Profile.City, a.Profile.State, a.Profile.Country} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

// FillFromProfile answers the questions the profile covers. Questions it
// can't answer are left empty for Claude or the user.
func FillFromProfile(answers []models.Answer, a Applicant) {
	p := a.Profile
	for i := range answers {
		q := &answers[i]
		if q.Sensitive || q.Value != "" {
			continue
		}
		id := strings.ToLower(q.ID)
		label := strings.ToLower(q.Label)
		has := func(words ...string) bool {
			for _, w := range words {
				if strings.Contains(label, w) {
					return true
				}
			}
			return false
		}
		var v string
		switch {
		case q.Type == models.FieldFile:
			if id == "resume" || has("resume", "cv") {
				if a.HasResume {
					v = "(your uploaded resume)"
				}
			} else if id == "cover_letter" || has("cover letter") {
				continue // filled with the written cover letter
			}
		case id == "first_name" || label == "first name" || label == "preferred first name":
			v = p.FirstName
		case id == "last_name" || label == "last name":
			v = p.LastName
		case id == "name" || label == "full name" || label == "name":
			v = a.FullName()
		case id == "email" || label == "email" || label == "email address":
			v = a.Email
		case id == "phone" || strings.HasPrefix(label, "phone"):
			v = p.Phone
		case id == "location" || strings.HasPrefix(label, "location") || label == "current location":
			v = a.Location()
		case has("linkedin"):
			v = p.LinkedInURL
		case has("github"):
			v = p.GitHubURL
		case has("portfolio", "website", "personal site"):
			v = p.PortfolioURL
		case id == "current_company" || has("current company", "current employer", "most recent employer"):
			v = p.CurrentCompany
		case has("current title", "current job title", "current role"):
			v = p.CurrentTitle
		case has("years of experience", "years of professional experience") && q.Type == models.FieldText:
			if p.YearsExperience != nil {
				v = strconv.Itoa(*p.YearsExperience)
			}
		case has("sponsorship", "sponsor"):
			v = yesNo(p.NeedsSponsorship)
		case has("authorized to work", "authorised to work", "legally authorized", "eligible to work", "right to work"):
			switch p.WorkAuthorization {
			case models.WorkAuthCitizen, models.WorkAuthPermanent, models.WorkAuthVisa, models.WorkAuthStudent:
				v = "Yes"
			case models.WorkAuthNeedsPermit:
				v = "No"
			}
		case has("relocat"):
			v = yesNo(p.WillingToRelocate)
		}
		if v == "" {
			continue
		}
		if len(q.Options) > 0 {
			v = matchOption(q.Options, v)
			if v == "" {
				continue
			}
		}
		q.Value = v
		q.Source = models.AnswerProfile
	}
}

func yesNo(b *bool) string {
	if b == nil {
		return ""
	}
	if *b {
		return "Yes"
	}
	return "No"
}

// matchOption returns the option equal to v, or the only option starting
// with v (so "Yes" matches "Yes, I am authorized"). Empty if none fits.
func matchOption(options []string, v string) string {
	lv := strings.ToLower(v)
	var prefix []string
	for _, o := range options {
		lo := strings.ToLower(strings.TrimSpace(o))
		if lo == lv {
			return o
		}
		if strings.HasPrefix(lo, lv) {
			prefix = append(prefix, o)
		}
	}
	if len(prefix) == 1 {
		return prefix[0]
	}
	return ""
}

// ValidOption reports whether every value of a select answer is one of its options.
func ValidOption(q models.Answer, v string) bool {
	if len(q.Options) == 0 {
		return true
	}
	for _, part := range strings.Split(v, "\n") {
		found := false
		for _, o := range q.Options {
			if o == part {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Status works out where an application stands from its answers.
func Status(answers []models.Answer) string {
	for _, q := range answers {
		if q.NeedsReview || (q.Required && strings.TrimSpace(q.Value) == "") {
			return models.AppNeedsReview
		}
	}
	return models.AppReady
}

// IsCoverLetter reports whether a question asks for a cover letter.
func IsCoverLetter(q models.Answer) bool {
	return strings.ToLower(q.ID) == "cover_letter" || strings.Contains(strings.ToLower(q.Label), "cover letter")
}
