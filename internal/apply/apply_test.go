package apply

import (
	"archive/zip"
	"bytes"
	"os"
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestGreenhouseRef(t *testing.T) {
	cases := []struct{ link, slug, id string }{
		{"https://boards.greenhouse.io/fizz/jobs/4012345", "fizz", "4012345"},
		{"https://job-boards.greenhouse.io/fizz/jobs/4012345?gh_src=x", "fizz", "4012345"},
		{"https://boards.greenhouse.io/embed/job_app?for=fizz&token=4012345", "fizz", "4012345"},
		{"https://boards.greenhouse.io/fizz", "", ""},
		{"https://jobs.lever.co/fizz/abc", "", ""},
	}
	for _, c := range cases {
		slug, id, ok := GreenhouseRef(c.link)
		if slug != c.slug || id != c.id || ok != (c.id != "") {
			t.Errorf("%s: got %q %q %v", c.link, slug, id, ok)
		}
	}
}

func loadForm(t *testing.T) *GreenhouseForm {
	t.Helper()
	b, err := os.ReadFile("testdata/greenhouse_job.json")
	if err != nil {
		t.Fatal(err)
	}
	f, err := ParseGreenhouse(b)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func find(t *testing.T, as []models.Answer, id string) models.Answer {
	t.Helper()
	for _, a := range as {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("no question %s", id)
	return models.Answer{}
}

func TestParseGreenhouse(t *testing.T) {
	f := loadForm(t)
	if len(f.Answers) != 11 {
		t.Fatalf("got %d questions", len(f.Answers))
	}
	if r := find(t, f.Answers, "resume"); r.Type != models.FieldFile || !r.Required {
		t.Errorf("resume: %+v", r)
	}
	if s := find(t, f.Answers, "question_1002"); s.Type != models.FieldSelect || len(s.Options) != 2 {
		t.Errorf("sponsorship: %+v", s)
	}
	if g := find(t, f.Answers, "gender"); !g.Sensitive {
		t.Errorf("gender should be sensitive")
	}
	if f.Description != "We are hiring a Growth Engineer.\n\nShip experiments\n\nOwn the funnel" {
		t.Errorf("description: %q", f.Description)
	}
}

func TestFillFromProfile(t *testing.T) {
	f := loadForm(t)
	no := false
	a := Applicant{Email: "a@example.com", HasResume: true, Profile: models.Profile{
		FirstName: "Ada", LastName: "Lovelace", Phone: "555", LinkedInURL: "https://linkedin.com/in/ada",
		NeedsSponsorship: &no,
	}}
	FillFromProfile(f.Answers, a)
	want := map[string]string{
		"first_name": "Ada", "last_name": "Lovelace", "email": "a@example.com", "phone": "555",
		"question_1001": "https://linkedin.com/in/ada", "question_1002": "No",
		"question_1003": "", "gender": "", "cover_letter": "",
	}
	for id, v := range want {
		if got := find(t, f.Answers, id).Value; got != v {
			t.Errorf("%s = %q, want %q", id, got, v)
		}
	}
	if Status(f.Answers) != models.AppNeedsReview {
		t.Error("open required question should need review")
	}
}

func TestApplyWritten(t *testing.T) {
	as := []models.Answer{
		{ID: "why", Type: models.FieldTextarea, Required: true},
		{ID: "src", Type: models.FieldSelect, Options: []string{"LinkedIn", "Other"}},
		{ID: "start", Type: models.FieldText, Required: true},
		{ID: "gender", Type: models.FieldSelect, Sensitive: true, Options: []string{"Male"}},
	}
	applyWritten(as, []WrittenAnswer{
		{ID: "why", Value: "Because.", Confident: true},
		{ID: "src", Value: "Twitter", Confident: true},
		{ID: "start", Value: "", Confident: false, Note: "Needs your start date."},
		{ID: "gender", Value: "Male", Confident: true},
		{ID: "made_up", Value: "x", Confident: true},
	})
	if as[0].Value != "Because." || as[0].Source != models.AnswerAI || as[0].NeedsReview {
		t.Errorf("why: %+v", as[0])
	}
	if as[1].Value != "" || as[1].NeedsReview {
		t.Errorf("invalid option should be dropped, optional so no review: %+v", as[1])
	}
	if as[2].Value != "" || !as[2].NeedsReview || as[2].Note != "Needs your start date." {
		t.Errorf("start: %+v", as[2])
	}
	if as[3].Value != "" {
		t.Errorf("sensitive answers must not be filled: %+v", as[3])
	}
}

func TestDocxText(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("word/document.xml")
	w.Write([]byte(`<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		`<w:p><w:r><w:t>Ada Lovelace</w:t></w:r></w:p><w:p><w:r><w:t xml:space="preserve">Engineer </w:t></w:r><w:r><w:t>&amp; analyst</w:t></w:r></w:p></w:body></w:document>`))
	zw.Close()
	got, err := DocxText(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if got != "Ada Lovelace\nEngineer & analyst" {
		t.Errorf("got %q", got)
	}
	if _, err := DocxText([]byte("not a zip")); err == nil {
		t.Error("want error for bad file")
	}
}

func TestMatchOption(t *testing.T) {
	if v := matchOption([]string{"Yes, I am authorized", "No"}, "Yes"); v != "Yes, I am authorized" {
		t.Errorf("got %q", v)
	}
	if v := matchOption([]string{"Yes - citizen", "Yes - visa"}, "Yes"); v != "" {
		t.Errorf("ambiguous should be empty, got %q", v)
	}
}
