package colleges

import (
	"strings"
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

const essay = `I studied Computer Science at Pune University and finished with a CGPA of 8.4.
In my final year I built a tool that sorts hospital records, used by 3 clinics.
I want to study machine learning because it can help doctors.`

func TestVerifyReview(t *testing.T) {
	r := models.EssayReview{
		Summary: "Clear but generic.",
		Strengths: []models.ReviewPoint{
			{Quote: "used by 3 clinics", Comment: "Concrete result."},
			{Comment: "Good overall focus."},
		},
		Issues: []models.ReviewPoint{
			{Quote: "it can help doctors", Comment: "Vague.", Suggestion: "Say which problem you saw."},
			{Quote: "I won a national award", Comment: "Not in the text."},            // invented quote: dropped
			{Quote: "", Comment: "No quote."},                                          // issues need a quote
			{Quote: "built a tool", Comment: "Say more.", Suggestion: "Mention it served 500 patients."}, // invented number
		},
		Structure: []models.ReviewCheck{{Item: "Why this program", Status: "missing"}, {Item: "Bad", Status: "great"}},
	}
	v := VerifyReview(r, essay)
	if len(v.Strengths) != 2 || len(v.Issues) != 2 || len(v.Structure) != 1 {
		t.Fatalf("review: %+v", v)
	}
	if v.Issues[1].Suggestion != "" || v.Issues[0].Suggestion == "" {
		t.Errorf("suggestions: %+v", v.Issues)
	}
	if v.Words != WordCount(essay) {
		t.Errorf("words = %d", v.Words)
	}
}

func TestVerifyDraft(t *testing.T) {
	facts := []models.EssayFact{
		{Key: "F1", Text: "Built a tool that sorts hospital records, used by 3 clinics"},
		{Key: "P1", Text: "Bachelor's in Computer Science at Pune University"},
	}
	d := models.EssayDraft{
		Paragraphs: []models.DraftParagraph{
			{Text: "At Pune University I studied Computer Science.", Uses: []string{"P1", "P1", "X9"}},
			{Text: "My tool is used by 3 clinics and 40 doctors.", Uses: []string{"F1"}},
			{Text: "I have always dreamed of this.", Uses: nil}, // no facts: dropped
			{Text: "I scored 120 on the TOEFL.", Uses: []string{"X1"}},
		},
		Missing: []string{"Why this university"},
	}
	v := VerifyDraft(d, facts)
	if len(v.Paragraphs) != 2 {
		t.Fatalf("paragraphs: %+v", v.Paragraphs)
	}
	if strings.Join(v.Paragraphs[0].Uses, ",") != "P1" {
		t.Errorf("uses: %v", v.Paragraphs[0].Uses)
	}
	if v.Paragraphs[1].Text != "My tool is used by 3 clinics and [number] doctors." {
		t.Errorf("numbers: %q", v.Paragraphs[1].Text)
	}
	if v.Words == 0 || len(v.Missing) != 1 {
		t.Errorf("draft: %+v", v)
	}
}

func TestApplyEssay(t *testing.T) {
	kind, lang := models.EssayMotivationLetter, "de"
	facts := []models.EssayFact{{Topic: "goal", Text: " Work in robotics "}, {Text: "  "}, {Topic: "nope", Text: "Lived in Pune"}}
	var e models.CollegeEssay
	if err := ApplyEssay(&e, EssayFields{Kind: &kind, Language: &lang, Facts: &facts}); err != nil {
		t.Fatal(err)
	}
	if e.Title != "Motivation letter" || len(e.Facts) != 2 || e.Facts[1].Key != "F2" || e.Facts[1].Topic != "other" || e.Facts[0].Text != "Work in robotics" {
		t.Errorf("essay: %+v", e)
	}
	bad := "poem"
	if err := ApplyEssay(&e, EssayFields{Kind: &bad}); err == nil {
		t.Error("accepted a bad kind")
	}
	var empty models.CollegeEssay
	if err := ApplyEssay(&empty, EssayFields{}); err == nil {
		t.Error("accepted no kind")
	}
}

func TestProfileFacts(t *testing.T) {
	y, w := 2025, 2
	f := ProfileFacts(models.CollegeProfile{CurrentLevel: "bachelor", Field: "Computer Science", Institution: "Pune University", GraduationYear: &y,
		Grade: "8.4", GradeScale: "cgpa10", WorkYears: &w,
		Tests: []models.TestScore{{Test: "IELTS", Score: "7.5"}, {Test: "GRE", Planned: true}}})
	var all []string
	for _, x := range f {
		all = append(all, x.Key+": "+x.Text)
	}
	got := strings.Join(all, "\n")
	want := "P1: Bachelor's in Computer Science at Pune University (graduating or graduated 2025)\nP2: Grade: 8.4 (CGPA out of 10)\nP3: 2 years of work experience\nP4: IELTS score: 7.5"
	if got != want {
		t.Errorf("facts:\n%s", got)
	}
}
