package capexempt

import (
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestClassify(t *testing.T) {
	cases := []struct{ company, text, want string }{
		{"Acme", "<p>This position is H-1B cap-exempt.</p>", models.CapExemptPosting},
		{"Acme", "We are exempt from the H-1B cap as a nonprofit research affiliate.", models.CapExemptPosting},
		{"Stanford University", "This role is not cap exempt.", ""},
		{"Stanford University", "Join our lab.", models.CapExemptUniversity},
		{"University of Michigan Health", "", models.CapExemptUniversity},
		{"Dartmouth College", "", models.CapExemptUniversity},
		{"Lawrence Livermore National Laboratory", "", models.CapExemptResearch},
		{"Fred Hutchinson Cancer Center", "", models.CapExemptResearch},
		{"University Health Technologies Inc", "", ""},
		{"College Board", "", ""},
		{"Globex", "Great benefits.", ""},
		{"Globex", "Cap subject H-1B only.", ""},
	}
	for _, c := range cases {
		got, quote := Classify(c.company, c.text)
		if got != c.want {
			t.Errorf("%q / %q: got %q, want %q", c.company, c.text, got, c.want)
		}
		if got == models.CapExemptPosting && quote == "" {
			t.Errorf("%q: no quote", c.text)
		}
	}
}
