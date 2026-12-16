package apply

import (
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// MissingField is a profile detail auto apply still needs.
type MissingField struct {
	Field   string `json:"field"`   // profile JSON field, or "resume"
	Label   string `json:"label"`   // what to show the user
	Section string `json:"section"` // profile section it's in
}

// Completion is how much of the profile auto apply needs is filled in.
type Completion struct {
	Percent int            `json:"percent"`
	Done    int            `json:"done"`
	Total   int            `json:"total"`
	Missing []MissingField `json:"missing"`
}

// Complete reports whether every required detail is filled in.
func (c Completion) Complete() bool { return len(c.Missing) == 0 }

// ProfileCompletion checks the details applications ask for. Auto apply is
// only allowed once all of them are filled in, so forms never go out with
// guessed personal details.
func ProfileCompletion(p models.Profile, hasResume bool) Completion {
	set := func(s string) bool { return strings.TrimSpace(s) != "" }
	checks := []struct {
		ok bool
		f  MissingField
	}{
		{hasResume, MissingField{"resume", "Resume", "resume"}},
		{set(p.FirstName), MissingField{"first_name", "First name", "contact"}},
		{set(p.LastName), MissingField{"last_name", "Last name", "contact"}},
		{set(p.Phone), MissingField{"phone", "Phone", "contact"}},
		{set(p.AddressLine1), MissingField{"address_line1", "Street address", "contact"}},
		{set(p.City), MissingField{"city", "City", "contact"}},
		{set(p.State), MissingField{"state", "State / region", "contact"}},
		{set(p.PostalCode), MissingField{"postal_code", "ZIP / postal code", "contact"}},
		{set(p.Country), MissingField{"country", "Country", "contact"}},
		{set(p.DateOfBirth), MissingField{"date_of_birth", "Date of birth", "personal"}},
		{set(p.Citizenship), MissingField{"citizenship", "Citizenship", "personal"}},
		{set(p.LinkedInURL), MissingField{"linkedin_url", "LinkedIn", "links"}},
		{set(p.CurrentTitle), MissingField{"current_title", "Current or most recent title", "experience"}},
		{p.YearsExperience != nil, MissingField{"years_experience", "Years of experience", "experience"}},
		{set(p.EducationLevel), MissingField{"education_level", "Highest education", "experience"}},
		{set(p.WorkAuthorization), MissingField{"work_authorization", "Work authorization", "work"}},
		{p.NeedsSponsorship != nil, MissingField{"needs_sponsorship", "Visa sponsorship needed?", "work"}},
		{p.WillingToRelocate != nil, MissingField{"willing_to_relocate", "Willing to relocate?", "work"}},
		{set(p.StartAvailability), MissingField{"start_availability", "When you can start", "work"}},
		{p.MinSalary != nil, MissingField{"min_salary", "Expected salary", "work"}},
		{set(p.Gender), MissingField{"gender", "Gender (or prefer not to say)", "self_id"}},
		{set(p.Ethnicity), MissingField{"ethnicity", "Race / ethnicity (or prefer not to say)", "self_id"}},
		{set(p.Veteran), MissingField{"veteran", "Veteran status (or prefer not to say)", "self_id"}},
		{set(p.Disability), MissingField{"disability", "Disability (or prefer not to say)", "self_id"}},
	}
	c := Completion{Total: len(checks), Missing: []MissingField{}}
	for _, ch := range checks {
		if ch.ok {
			c.Done++
		} else {
			c.Missing = append(c.Missing, ch.f)
		}
	}
	c.Percent = c.Done * 100 / c.Total
	return c
}
