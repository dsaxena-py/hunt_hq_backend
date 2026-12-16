package apply

import (
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func fullProfile() models.Profile {
	yes, no, years, salary := true, false, 6, 150000
	return models.Profile{
		FirstName: "Ada", LastName: "Lovelace", PreferredName: "Ada", Phone: "555-0100",
		AddressLine1: "1 Main St", City: "New York", State: "NY", PostalCode: "10001", Country: "United States",
		DateOfBirth: "1990-04-21", Citizenship: "United States", LinkedInURL: "https://linkedin.com/in/ada",
		CurrentTitle: "Software Engineer", YearsExperience: &years, EducationLevel: models.EduBachelor,
		WorkAuthorization: models.WorkAuthCitizen, NeedsSponsorship: &no, WillingToRelocate: &yes,
		StartAvailability: models.Start2Weeks, MinSalary: &salary,
		Gender: models.GenderFemale, Ethnicity: models.SelfIDDecline, Veteran: models.VeteranNo, Disability: models.SelfIDDecline,
	}
}

func TestProfileCompletion(t *testing.T) {
	c := ProfileCompletion(fullProfile(), true)
	if !c.Complete() || c.Percent != 100 {
		t.Fatalf("full profile: %+v", c)
	}
	p := fullProfile()
	p.DateOfBirth, p.Gender = "", ""
	c = ProfileCompletion(p, false)
	if c.Complete() || len(c.Missing) != 3 || c.Percent >= 100 {
		t.Fatalf("missing: %+v", c)
	}
	if c.Missing[0].Field != "resume" {
		t.Errorf("resume should be listed first: %+v", c.Missing)
	}
}

func TestFillPersonalDetails(t *testing.T) {
	a := Applicant{Email: "ada@example.com", HasResume: true, Profile: fullProfile()}
	q := func(label string, opts ...string) models.Answer {
		typ := models.FieldText
		if len(opts) > 0 {
			typ = models.FieldSelect
		}
		return models.Answer{ID: label, Label: label, Type: typ, Options: opts, Sensitive: IsSensitive(label)}
	}
	answers := []models.Answer{
		q("Email address"),
		q("Date of birth"),
		q("Are you at least 18 years old?", "Yes", "No"),
		q("Street address"),
		q("ZIP / Postal code"),
		q("Country of citizenship"),
		q("Highest level of education", "High school", "Bachelor's Degree", "Master's Degree"),
		q("When can you start?"),
		q("Desired salary"),
		q("Will you now or in the future require sponsorship?", "Yes", "No"),
		q("Gender", "Male", "Female", "Decline To Self Identify"),
		q("Race", "White", "Asian", "Decline To Self Identify"),
		q("Veteran Status", "I am not a protected veteran", "I identify as one or more of the classifications of protected veteran", "I don't wish to answer"),
		q("Disability Status", "Yes, I have a disability, or have had one in the past", "No, I do not have a disability and have not had one in the past", "I do not want to answer"),
		q("Are you Hispanic/Latino?", "Yes", "No", "Decline to self-identify"),
		q("Sexual orientation", "Straight", "Gay", "Decline"),
	}
	FillFromProfile(answers, a)
	want := []string{
		"ada@example.com", "1990-04-21", "Yes", "1 Main St", "10001", "United States", "Bachelor's Degree",
		"2 weeks", "150000", "No", "Female", "Decline To Self Identify", "I am not a protected veteran",
		"I do not want to answer", "Decline to self-identify", "",
	}
	for i, w := range want {
		if answers[i].Value != w {
			t.Errorf("%s = %q, want %q", answers[i].Label, answers[i].Value, w)
		}
	}
	// Male must not match "Female".
	if v := selfIDOption([]string{"Female", "Male", "Non-binary"}, "Male"); v != "Male" {
		t.Errorf("male -> %q", v)
	}
	if v := selfIDOption([]string{"Woman", "Man", "Prefer not to say"}, "Male"); v != "Man" {
		t.Errorf("man -> %q", v)
	}
}
