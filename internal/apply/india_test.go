package apply

import (
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestIndiaAnswers(t *testing.T) {
	notice, cur, exp := 60, 1_250_000, 1_800_000
	serving := true
	a := Applicant{Profile: models.Profile{
		NoticePeriodDays: &notice, CurrentCTC: &cur, ExpectedCTC: &exp, ServingNotice: &serving,
		LastWorkingDay: "2026-03-31", StartAvailability: models.Start1Month,
	}}
	cases := []struct {
		q    models.Answer
		want string
	}{
		{models.Answer{Label: "Current CTC (in LPA)", Type: models.FieldText}, "12.5"},
		{models.Answer{Label: "Expected CTC", Type: models.FieldText}, "1800000"},
		{models.Answer{Label: "Notice period (in days)", Type: models.FieldText}, "60"},
		{models.Answer{Label: "What is your notice period?", Type: models.FieldText}, "2 months"},
		{models.Answer{Label: "Notice period", Type: models.FieldSelect, Options: []string{"Immediate", "15 days or less", "1 month", "2 months", "3 months"}}, "2 months"},
		{models.Answer{Label: "Notice period", Type: models.FieldSelect, Options: []string{"Immediate", "Up to 30 days", "More than 30 days"}}, "More than 30 days"},
		{models.Answer{Label: "Are you currently serving notice?", Type: models.FieldSelect, Options: []string{"Yes", "No"}}, "Yes"},
		{models.Answer{Label: "Last working day", Type: models.FieldText}, "2026-03-31"},
		{models.Answer{Label: "Are you an immediate joiner?", Type: models.FieldSelect, Options: []string{"Yes", "No"}}, "No"},
		{models.Answer{Label: "I have read the privacy notice", Type: models.FieldText}, ""},
	}
	for _, c := range cases {
		answers := []models.Answer{c.q}
		FillFromProfile(answers, a)
		if answers[0].Value != c.want {
			t.Errorf("%q = %q, want %q", c.q.Label, answers[0].Value, c.want)
		}
	}
	// Without a notice period, the start availability answers.
	a.Profile.NoticePeriodDays = nil
	answers := []models.Answer{{Label: "Notice period", Type: models.FieldText}}
	FillFromProfile(answers, a)
	if answers[0].Value != "1 month" {
		t.Errorf("fallback = %q", answers[0].Value)
	}
}
