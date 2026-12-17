package interview

import (
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestSanitize(t *testing.T) {
	entries := Entries(models.ResumeDoc{
		Experience: []models.ResumeRole{{Title: "Engineer", Company: "Acme", Bullets: []string{"Built X"}}},
		Projects:   []models.ResumeProject{{Name: "Side app", Bullets: []string{"Made Y"}}},
	})
	if len(entries) != 2 || entries[0].ID != "E0" || entries[1].ID != "P0" || entries[0].Label != "Engineer at Acme" {
		t.Fatalf("entries = %+v", entries)
	}
	p := Sanitize(models.InterviewPack{
		Stories: []models.PrepStory{
			{Title: "Made up", Source: "E9"},
			{Title: "Real", Source: "E0", Gaps: []string{"a", "b", "c", "d", "e"}},
			{Title: "Project", Source: "P0"},
		},
		Questions: []models.PrepQuestion{
			{Category: "behavioral", Question: "Tell me about X", Stories: []int{0, 1, 2}},
			{Category: "weird", Question: "Why us?"},
			{Question: "  "},
		},
	}, entries)
	if len(p.Stories) != 2 || p.Stories[0].Source != "Engineer at Acme" || p.Stories[1].Source != "Side app (project)" {
		t.Fatalf("stories = %+v", p.Stories)
	}
	if len(p.Stories[0].Gaps) != 4 {
		t.Errorf("gaps = %v", p.Stories[0].Gaps)
	}
	if len(p.Questions) != 2 || len(p.Questions[0].Stories) != 2 || p.Questions[0].Stories[0] != 0 || p.Questions[0].Stories[1] != 1 {
		t.Errorf("questions = %+v", p.Questions)
	}
	if p.Questions[1].Category != "role" {
		t.Errorf("category = %q", p.Questions[1].Category)
	}
}
