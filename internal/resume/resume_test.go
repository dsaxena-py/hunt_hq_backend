package resume

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func doc() models.ResumeDoc {
	return clean(models.ResumeDoc{
		Name: "Ada Lovelace", Headline: "Software Engineer", Email: "ada@example.com", Location: "New York, NY",
		Summary: "Engineer.", Skills: []string{"Go", "React", "go"},
		Experience: []models.ResumeRole{
			{Title: "Engineer", Company: "Acme", Start: "2021", End: "Present", Bullets: []string{"Built the billing service in Go.", "Led a team of 3 — shipped weekly → faster."}},
		},
		Education: []models.ResumeSchool{{School: "State University", Degree: "BS", Field: "Computer Science"}},
	})
}

func TestSanitize(t *testing.T) {
	d := doc()
	if len(d.Skills) != 2 {
		t.Fatalf("clean should dedupe skills: %v", d.Skills)
	}
	a := models.ReviewAnalysis{
		Score: 140,
		Missing: []models.MissingSkill{
			{Skill: "Kubernetes", Importance: "required"}, {Skill: "react", Importance: "x"}, {Skill: "SQL", Importance: "nice"},
		},
		BulletEdits: []models.BulletEdit{
			{Experience: 0, Bullet: 0, Original: "wrong text", Suggested: "Built a Go billing service handling payments."},
			{Experience: 0, Bullet: 0, Suggested: "duplicate"},
			{Experience: 0, Bullet: 5, Suggested: "out of range"},
			{Experience: 3, Bullet: 0, Suggested: "out of range"},
			{Experience: 0, Bullet: 1, Suggested: "led a team of 3 — shipped weekly → faster."},
		},
	}
	Sanitize(&a, d)
	if a.Score != 100 {
		t.Errorf("score = %d", a.Score)
	}
	if len(a.Missing) != 2 || a.Missing[0].Skill != "Kubernetes" || a.Missing[1].Importance != "preferred" {
		t.Errorf("missing = %+v", a.Missing)
	}
	if len(a.BulletEdits) != 1 || a.BulletEdits[0].ID != "b0-0" || a.BulletEdits[0].Original != d.Experience[0].Bullets[0] {
		t.Errorf("edits = %+v", a.BulletEdits)
	}

	if _, msg := CleanSelection(models.ReviewSelection{BulletIDs: []string{"b9-9"}}, a, d); msg == "" {
		t.Error("unknown bullet id should be rejected")
	}
	a.SummarySuggested = "Go engineer focused on payments."
	sel, msg := CleanSelection(models.ReviewSelection{AddSkills: []string{" Kubernetes ", "kubernetes", "GO"}, BulletIDs: []string{"b0-0"}, UseSummary: true}, a, d)
	if msg != "" {
		t.Fatal(msg)
	}
	out := Tailor(d, a, sel)
	if got := len(out.Skills); got != 3 { // Go, React, Kubernetes ("GO" is already there)
		t.Errorf("skills = %v", out.Skills)
	}
	if out.Experience[0].Bullets[0] != "Built a Go billing service handling payments." || out.Summary != a.SummarySuggested {
		t.Errorf("tailored = %+v", out)
	}
	if d.Experience[0].Bullets[0] != "Built the billing service in Go." || len(d.Skills) != 2 {
		t.Error("Tailor must not change the original resume")
	}
}

func TestSkillLimit(t *testing.T) {
	d := doc()
	d.Skills = nil
	for i := range 24 {
		d.Skills = append(d.Skills, fmt.Sprintf("Skill %d", i))
	}
	a := models.ReviewAnalysis{SkillRanks: []models.SkillRank{
		{Skill: "skill 3", Relevance: "low", Reason: "Not used here"},
		{Skill: "Skill 3", Relevance: "high"}, // duplicate: first wins
		{Skill: "Made Up", Relevance: "high"}, // not on the resume
		{Skill: "Skill 5", Relevance: "weird"},
	}}
	Sanitize(&a, d)
	if len(a.SkillRanks) != 24 || a.SkillRanks[3] != (models.SkillRank{Skill: "Skill 3", Relevance: "low", Reason: "Not used here"}) ||
		a.SkillRanks[5].Relevance != "medium" || a.SkillRanks[0].Relevance != "medium" {
		t.Errorf("ranks = %+v", a.SkillRanks)
	}

	// 24 + 3 = 27: two too many.
	add := []string{"Kubernetes", "Terraform", "Rust"}
	if _, msg := CleanSelection(models.ReviewSelection{AddSkills: add}, a, d); !strings.Contains(msg, "remove 2 more") {
		t.Errorf("msg = %q", msg)
	}
	if _, msg := CleanSelection(models.ReviewSelection{AddSkills: add, RemoveSkills: []string{"Nope"}}, a, d); msg == "" {
		t.Error("removing a skill that isn't on the resume should fail")
	}
	sel, msg := CleanSelection(models.ReviewSelection{AddSkills: add, RemoveSkills: []string{"skill 3", "Skill 7"}}, a, d)
	if msg != "" {
		t.Fatal(msg)
	}
	if sel.RemoveSkills[0] != "Skill 3" {
		t.Errorf("removals should use the resume's spelling: %v", sel.RemoveSkills)
	}
	out := Tailor(d, a, sel).Skills
	if len(out) != models.MaxSkills || slices.Contains(out, "Skill 3") || out[len(out)-1] != "Rust" {
		t.Errorf("skills = %v", out)
	}
}

func TestPDF(t *testing.T) {
	b, err := PDF(doc())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("%PDF")) || len(b) < 1000 {
		t.Errorf("not a PDF (%d bytes)", len(b))
	}
}
