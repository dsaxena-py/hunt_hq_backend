package colleges

import (
	"strings"
	"testing"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestDirectory(t *testing.T) {
	us, err := Directory()
	if err != nil {
		t.Fatal(err)
	}
	if len(us) < 3000 {
		t.Fatalf("only %d universities", len(us))
	}
	seen := map[string]bool{}
	per := map[string]int{}
	for _, u := range us {
		if !IsCountry(u.Country) || u.Name == "" || u.NameKey != Key(u.Name) {
			t.Fatalf("bad entry %+v", u)
		}
		if !strings.HasPrefix(u.Website, "http") {
			t.Errorf("%s: website %q", u.Name, u.Website)
		}
		k := u.Country + "|" + u.NameKey
		if seen[k] {
			t.Errorf("duplicate %s", k)
		}
		seen[k] = true
		per[u.Country]++
	}
	for _, c := range models.CollegeCountries {
		if per[c] == 0 {
			t.Errorf("no universities in %s", c)
		}
	}
}

func intp(n int) *int { return &n }

func TestCleanProfile(t *testing.T) {
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	p := models.CollegeProfile{
		CurrentLevel: "bachelor", Institution: "  IIT Delhi ", Grade: "8.4", GradeScale: "cgpa10", GraduationYear: intp(2026),
		TargetLevel: "master", TargetFields: []string{"Computer Science", " computer science", "Computer Science", ""},
		TargetCountries: []string{"us", "DE", "US"}, IntakeTerm: "fall", IntakeYear: intp(2027),
		Budget: intp(30000), BudgetCurrency: "usd",
		Tests: []models.TestScore{{Test: "IELTS", Score: "7.5"}, {Test: "GRE", Planned: true, Date: "2027-01-10"}},
	}
	if err := CleanProfile(&p, now); err != nil {
		t.Fatal(err)
	}
	if p.Institution != "IIT Delhi" || p.BudgetCurrency != "USD" || len(p.TargetCountries) != 2 || p.TargetCountries[0] != "US" {
		t.Errorf("cleaned: %+v", p)
	}
	if len(p.TargetFields) != 2 { // "computer science" differs in case, kept as typed
		t.Errorf("fields: %v", p.TargetFields)
	}
	if !p.Ready() {
		t.Error("a level and countries make the profile ready")
	}

	bads := map[string]func(*models.CollegeProfile){
		"covers the US":     func(p *models.CollegeProfile) { p.TargetCountries = []string{"FR"} },
		"level to study":    func(p *models.CollegeProfile) { p.TargetLevel = "diploma" },
		"valid test":        func(p *models.CollegeProfile) { p.Tests = []models.TestScore{{Test: "MCAT", Score: "500"}} },
		"or mark it":        func(p *models.CollegeProfile) { p.Tests = []models.TestScore{{Test: "TOEFL"}} },
		"Intake year":       func(p *models.CollegeProfile) { p.IntakeYear = intp(2040) },
		"budget's currency": func(p *models.CollegeProfile) { p.BudgetCurrency = "" },
		"must be a date": func(p *models.CollegeProfile) {
			p.Tests = []models.TestScore{{Test: "GRE", Score: "320", Date: "soon"}}
		},
		"up to 5 fields": func(p *models.CollegeProfile) {
			p.TargetFields = []string{"a", "b", "c", "d", "e", "f"}
		},
	}
	for want, mut := range bads {
		q := p
		mut(&q)
		err := CleanProfile(&q, now)
		var ie InputError
		if err == nil || !strings.Contains(err.Error(), want) || !asInput(err, &ie) {
			t.Errorf("%s: got %v", want, err)
		}
	}
	empty := models.CollegeProfile{}
	if err := CleanProfile(&empty, now); err != nil || empty.Ready() {
		t.Errorf("an empty profile is valid but not ready: %v", err)
	}
}

func asInput(err error, ie *InputError) bool {
	v, ok := err.(InputError)
	*ie = v
	return ok
}

func str(s string) *string { return &s }

func TestProgramInput(t *testing.T) {
	p := models.CollegeProgram{Status: models.ProgramResearching}
	changed, err := ProgramInput{Program: str(" MS CS "), Level: str("master"), Link: str("cs.stanford.edu/admissions"),
		Deadline: str("2027-01-05"), Status: str("applying")}.Apply(&p)
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	if p.Program != "MS CS" || p.Link != "https://cs.stanford.edu/admissions" || p.Status != "applying" || p.Deadline != "2027-01-05" {
		t.Errorf("applied: %+v", p)
	}
	if changed, _ := (ProgramInput{Status: str("applying")}).Apply(&p); changed {
		t.Error("same status isn't a change")
	}
	for _, in := range []ProgramInput{
		{Status: str("enrolled")}, {Link: str("javascript:alert(1)")}, {Link: str("ftp://x.edu")},
		{Deadline: str("next week")}, {Level: str("diploma")}, {Link: str("localhost")},
	} {
		if _, err := in.Apply(&p); err == nil {
			t.Errorf("accepted %+v", in)
		}
	}
	if _, err := (ProgramInput{Link: str(""), Deadline: str("")}).Apply(&p); err != nil || p.Link != "" || p.Deadline != "" {
		t.Errorf("clearing: %v %+v", err, p)
	}
}

func TestSearchKey(t *testing.T) {
	k := SearchKey("Technische Universität München", "DE")
	for _, w := range []string{"technische universitat munchen", "technical university munich"} {
		if !strings.Contains(k, w) {
			t.Errorf("%q lacks %q", k, w)
		}
	}
	if k := SearchKey("Indian Institute of Technology, Delhi", "IN"); k != "indian institute of technology delhi" {
		t.Errorf("india: %q", k)
	}
	if k := SearchKey("Universität Hamburg", "AT"); strings.Contains(k, "university") {
		t.Error("English names only for Germany")
	}
}
