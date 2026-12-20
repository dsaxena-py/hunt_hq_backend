package colleges

import (
	"strings"
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func ip(v int) *int { return &v }

func TestCompareOffer(t *testing.T) {
	pid := uint(7)
	p := models.CollegeProgram{ID: 7, TuitionYear: ip(30000), LivingYear: ip(18000), CostCurrency: "USD", DurationMonths: ip(18)}
	ss := []models.Scholarship{
		{ID: 1, ProgramID: &pid, Status: models.ScholarshipAwarded, Amount: ip(10000), Currency: "USD", Per: "year"},
		{ID: 2, ProgramID: &pid, Status: models.ScholarshipAwarded, Amount: ip(2000), Currency: "USD", Per: "total"},
		{ID: 3, ProgramID: &pid, Status: models.ScholarshipAwarded, Amount: ip(5000), Currency: "EUR", Per: "total"},
		{ID: 4, ProgramID: &pid, Status: models.ScholarshipApplying, Amount: ip(9000), Currency: "USD"},
		{ID: 5, Status: models.ScholarshipAwarded, Amount: ip(9000), Currency: "USD"},
		{ID: 6, ProgramID: &pid, Status: models.ScholarshipAwarded},
	}
	o := CompareOffer(p, ss)
	if *o.Tuition != 45000 || *o.Living != 27000 || o.Funding != 17000 || *o.Net != 55000 {
		t.Fatalf("offer: %+v tuition %d living %d net %d", o, *o.Tuition, *o.Living, *o.Net)
	}
	if len(o.Other) != 2 || o.Other[0] != 3 || o.Other[1] != 6 || len(o.Missing) != 0 {
		t.Errorf("other %v missing %v", o.Other, o.Missing)
	}

	// Missing pieces: no totals, no guessing.
	o = CompareOffer(models.CollegeProgram{ID: 7, TuitionYear: ip(30000), CostCurrency: "USD"}, ss)
	if o.Tuition != nil || o.Net != nil || strings.Join(o.Missing, ",") != "living,duration" {
		t.Errorf("missing: %+v", o)
	}
	// A yearly scholarship can't be counted without the length.
	if len(o.Other) != 3 {
		t.Errorf("other without length: %v", o.Other)
	}
	// Funding never makes the net negative.
	o = CompareOffer(models.CollegeProgram{ID: 7, TuitionYear: ip(1000), LivingYear: ip(0), CostCurrency: "USD", DurationMonths: ip(12)}, ss)
	if *o.Net != 0 {
		t.Errorf("net = %d", *o.Net)
	}
}

func TestScholarshipInput(t *testing.T) {
	s := models.Scholarship{}
	name := "  Chevening  "
	amt := 100
	if _, err := (ScholarshipInput{Name: &name, Amount: &amt}).Apply(&s); err == nil {
		t.Error("amount without currency accepted")
	}
	cur, per := "gbp", "year"
	if _, err := (ScholarshipInput{Name: &name, Amount: &amt, Currency: &cur, Per: &per}).Apply(&s); err != nil || s.Name != "Chevening" || s.Currency != "GBP" || s.Status != models.ScholarshipResearching {
		t.Fatalf("%v %+v", err, s)
	}
	bad := "won"
	if _, err := (ScholarshipInput{Status: &bad}).Apply(&s); err == nil {
		t.Error("bad status accepted")
	}
	if _, err := (ScholarshipInput{Clear: []string{"amount"}}).Apply(&s); err != nil || s.Amount != nil {
		t.Errorf("clear amount: %v %+v", err, s.Amount)
	}
	empty := " "
	if _, err := (ScholarshipInput{Name: &empty}).Apply(&s); err == nil {
		t.Error("empty name accepted")
	}
}

func TestProgramCosts(t *testing.T) {
	p := models.CollegeProgram{}
	tu := 20000
	if _, err := (ProgramInput{TuitionYear: &tu}).Apply(&p); err == nil {
		t.Error("cost without currency accepted")
	}
	cur, months, reply := "eur", 24, "2027-05-01"
	if _, err := (ProgramInput{TuitionYear: &tu, CostCurrency: &cur, DurationMonths: &months, ReplyBy: &reply}).Apply(&p); err != nil ||
		*p.TuitionYear != 20000 || p.CostCurrency != "EUR" || *p.DurationMonths != 24 || p.ReplyBy != reply {
		t.Fatalf("%v %+v", err, p)
	}
	neg, zero := -1, 0
	if _, err := (ProgramInput{LivingYear: &neg}).Apply(&p); err == nil {
		t.Error("negative cost accepted")
	}
	if _, err := (ProgramInput{DurationMonths: &zero}).Apply(&p); err == nil {
		t.Error("zero months accepted")
	}
	if _, err := (ProgramInput{Clear: []string{"tuition_year"}}).Apply(&p); err != nil || p.TuitionYear != nil {
		t.Errorf("clear: %v", err)
	}
}

func TestVisa(t *testing.T) {
	for _, c := range models.CollegeCountries {
		g, ok := VisaGuides[c]
		if !ok || g.Country != c || len(g.Steps) == 0 || len(g.Links) == 0 {
			t.Errorf("guide %s: %+v", c, g)
		}
		seen := map[string]bool{}
		for _, s := range g.Steps {
			if seen[s.Key] || s.Label == "" || strings.HasPrefix(s.Key, "you:") {
				t.Errorf("%s step %+v", c, s)
			}
			seen[s.Key] = true
		}
		for _, l := range g.Links {
			if !strings.HasPrefix(l.URL, "https://") {
				t.Errorf("%s link %s", c, l.URL)
			}
		}
	}
	for _, tc := range []struct {
		country, cit string
		want         bool
	}{{"US", "", true}, {"US", "US", false}, {"DE", "FR", false}, {"DE", "IN", true}, {"GB", "IE", false}, {"GB", "FR", true}, {"IN", "IN", false}} {
		if got, _ := VisaNeeded(tc.country, tc.cit); got != tc.want {
			t.Errorf("VisaNeeded(%s, %s) = %v", tc.country, tc.cit, got)
		}
	}

	g := VisaGuides["US"]
	items, err := CleanVisaItems(g, []models.ChecklistItem{
		{Key: "sevis", Done: true, Label: "renamed"},
		{Key: "made-up", Done: true},
		{Key: "anything", Label: "Book flights", Done: true, Source: "you"},
		{Label: "  ", Source: "you"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != len(g.Steps)+1 || items[1].Key != "sevis" || !items[1].Done || items[1].Label != "Pay the SEVIS I-901 fee" || items[0].Done {
		t.Fatalf("items: %+v", items)
	}
	last := items[len(items)-1]
	if last.Source != "you" || last.Label != "Book flights" || !strings.HasPrefix(last.Key, "you:") || !last.Done {
		t.Errorf("own item: %+v", last)
	}
	// Saved ticks survive a merge, and steps keep the guide's order.
	merged := VisaItems(g, items)
	if len(merged) != len(items) || !merged[1].Done {
		t.Errorf("merge: %+v", merged)
	}
	if _, err := Citizenship("usa"); err == nil {
		t.Error("bad citizenship accepted")
	}
	if c, err := Citizenship(" in "); err != nil || c != "IN" {
		t.Errorf("citizenship: %q %v", c, err)
	}
}
