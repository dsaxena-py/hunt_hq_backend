package apply

import (
	"strings"
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestQuestionKey(t *testing.T) {
	for in, want := range map[string]string{
		"Why do you want to work at Acme?*":      "why do you want to work at acme",
		"  What's your notice period (optional)": "whats your notice period",
		"Salary expectations — USD":              "salary expectations usd",
	} {
		if got := QuestionKey(in); got != want {
			t.Errorf("QuestionKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBankFill(t *testing.T) {
	b := &Bank{}
	for i, qa := range [][2]string{
		{"Why do you want to work here?", "I love the product."},
		{"Are you open to travel?", "Yes"},
		{"Describe a project you are proud of", "I rebuilt our billing system."},
		{"Name", "Should never fill a short, different question"},
	} {
		key := QuestionKey(qa[0])
		b.items = append(b.items, bankItem{uint(i + 1), qa[0], qa[1], key, contentWords(key)})
	}
	answers := []models.Answer{
		{ID: "a", Label: "Why do you want to work here?*", Type: models.FieldTextarea},
		{ID: "b", Label: "Are you open to travel", Type: models.FieldSelect, Options: []string{"Yes", "No"}},
		{ID: "c", Label: "Tell us about a project you're proud of", Type: models.FieldTextarea},
		{ID: "d", Label: "Gender", Type: models.FieldSelect, Sensitive: true, Options: []string{"Male", "Female"}},
		{ID: "e", Label: "I agree to the privacy policy", Type: models.FieldSelect, Options: []string{"I agree"}},
		{ID: "f", Label: "Company name", Type: models.FieldText},
		{ID: "g", Label: "Why do you want to work here?", Type: models.FieldText, Value: "already filled"},
	}
	used := b.Fill(answers)
	if answers[0].Value != "I love the product." || answers[0].Source != models.AnswerBank || answers[0].NeedsReview {
		t.Errorf("exact match: %+v", answers[0])
	}
	if answers[1].Value != "Yes" {
		t.Errorf("select: %+v", answers[1])
	}
	if answers[2].Value != "I rebuilt our billing system." || !answers[2].NeedsReview || !strings.Contains(answers[2].Note, "similar question") {
		t.Errorf("similar question: %+v", answers[2])
	}
	for _, i := range []int{3, 4, 5} {
		if answers[i].Value != "" {
			t.Errorf("answer %s should stay empty: %+v", answers[i].ID, answers[i])
		}
	}
	if answers[6].Value != "already filled" {
		t.Errorf("filled answers are kept: %+v", answers[6])
	}
	if len(used) != 3 {
		t.Errorf("used = %v", used)
	}
}
