package colleges

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// Allowed values. The frontend's src/lib/college.ts lists the same.
var (
	CurrentLevels = []string{"", "school", models.LevelBachelor, models.LevelMaster, "other"}
	TargetLevels  = []string{"", models.LevelBachelor, models.LevelMaster, models.LevelPhD}
	GradeScales   = []string{"", "cgpa10", "percent", "gpa4", "uk_class", "other"}
	IntakeTerms   = []string{"", "fall", "spring", "winter", "summer"}
	Currencies    = []string{"", "USD", "GBP", "CAD", "AUD", "EUR", "INR"}
	Tests         = []string{"IELTS", "TOEFL", "PTE", "Duolingo", "GRE", "GMAT", "SAT", "ACT", "TestDaF", "Goethe"}
)

const (
	maxTests  = 10
	maxFields = 5
	maxText   = 200
	maxNotes  = 5000
)

// InputError is a validation message shown to the user as is.
type InputError struct{ Msg string }

func (e InputError) Error() string { return e.Msg }

func bad(format string, a ...any) error { return InputError{fmt.Sprintf(format, a...)} }

func text(s string, max int, what string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max {
		return "", bad("%s is too long (up to %d characters).", what, max)
	}
	return s, nil
}

func oneOf(v string, allowed []string, what string) error {
	if !slices.Contains(allowed, v) {
		return bad("Choose a valid %s.", what)
	}
	return nil
}

func yearIn(y *int, lo, hi int, what string) error {
	if y != nil && (*y < lo || *y > hi) {
		return bad("%s must be between %d and %d.", what, lo, hi)
	}
	return nil
}

// Date checks a YYYY-MM-DD date ("" allowed).
func Date(s, what string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if _, err := time.Parse("2006-01-02", s); err != nil {
		return "", bad("%s must be a date.", what)
	}
	return s, nil
}

// Link checks a web address ("" allowed).
func Link(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || !strings.Contains(u.Host, ".") || len(s) > 500 {
		return "", bad("Enter the program's web address, like https://university.edu/program.")
	}
	return u.String(), nil
}

// CleanProfile checks and tidies a College profile in place.
func CleanProfile(p *models.CollegeProfile, now time.Time) error {
	var err error
	if err = oneOf(p.CurrentLevel, CurrentLevels, "current level"); err != nil {
		return err
	}
	if err = oneOf(p.TargetLevel, TargetLevels, "level to study"); err != nil {
		return err
	}
	if err = oneOf(p.GradeScale, GradeScales, "grade scale"); err != nil {
		return err
	}
	if err = oneOf(p.IntakeTerm, IntakeTerms, "intake"); err != nil {
		return err
	}
	p.BudgetCurrency = strings.ToUpper(strings.TrimSpace(p.BudgetCurrency))
	if err = oneOf(p.BudgetCurrency, Currencies, "currency"); err != nil {
		return err
	}
	if p.Institution, err = text(p.Institution, maxText, "School or university"); err != nil {
		return err
	}
	if p.Field, err = text(p.Field, maxText, "Field of study"); err != nil {
		return err
	}
	if p.Grade, err = text(p.Grade, 20, "Grade"); err != nil {
		return err
	}
	y := now.Year()
	if err = yearIn(p.GraduationYear, 1960, y+8, "Graduation year"); err != nil {
		return err
	}
	if err = yearIn(p.IntakeYear, y, y+5, "Intake year"); err != nil {
		return err
	}
	if err = yearIn(p.WorkYears, 0, 50, "Years of work"); err != nil {
		return err
	}
	if p.Budget != nil && *p.Budget < 0 {
		return bad("Budget can't be negative.")
	}
	if p.Budget != nil && p.BudgetCurrency == "" {
		return bad("Choose the budget's currency.")
	}
	if p.Citizenship, err = Citizenship(p.Citizenship); err != nil {
		return err
	}

	fields := []string{}
	for _, f := range p.TargetFields {
		f, err := text(f, 80, "A field")
		if err != nil {
			return err
		}
		if f != "" && !slices.Contains(fields, f) {
			fields = append(fields, f)
		}
	}
	if len(fields) > maxFields {
		return bad("Choose up to %d fields.", maxFields)
	}
	p.TargetFields = fields

	countries := []string{}
	for _, c := range p.TargetCountries {
		c = strings.ToUpper(strings.TrimSpace(c))
		if !IsCountry(c) {
			return bad("College hunt covers the US, the UK, Canada, Australia, Germany and India.")
		}
		if !slices.Contains(countries, c) {
			countries = append(countries, c)
		}
	}
	p.TargetCountries = countries

	if len(p.Tests) > maxTests {
		return bad("Add up to %d test scores.", maxTests)
	}
	tests := []models.TestScore{}
	for _, t := range p.Tests {
		if err := oneOf(t.Test, Tests, "test"); err != nil {
			return err
		}
		if t.Score, err = text(t.Score, 20, t.Test+" score"); err != nil {
			return err
		}
		if t.Date, err = Date(t.Date, t.Test+" date"); err != nil {
			return err
		}
		if t.Score == "" && !t.Planned {
			return bad("Add your %s score, or mark it as planned.", t.Test)
		}
		tests = append(tests, t)
	}
	p.Tests = tests
	return nil
}

// ProgramInput is what the student can set on a shortlisted program. Nil
// fields are left as they are.
type ProgramInput struct {
	Program  *string `json:"program"`
	Level    *string `json:"level"`
	Link     *string `json:"link"`
	Deadline *string `json:"deadline"`
	Status   *string `json:"status"`
	Notes    *string `json:"notes"`

	// Costs and the offer. Send a field to change it; null clears a number
	// only with its Clear flag (JSON can't tell null from missing).
	TuitionYear    *int     `json:"tuition_year"`
	LivingYear     *int     `json:"living_year"`
	CostCurrency   *string  `json:"cost_currency"`
	DurationMonths *int     `json:"duration_months"`
	ReplyBy        *string  `json:"reply_by"`
	Clear          []string `json:"clear"`
}

// Apply checks the input and copies it onto p. It reports whether the
// status changed.
func (in ProgramInput) Apply(p *models.CollegeProgram) (bool, error) {
	var err error
	if in.Program != nil {
		if p.Program, err = text(*in.Program, maxText, "Program"); err != nil {
			return false, err
		}
	}
	if in.Level != nil {
		if err = oneOf(*in.Level, TargetLevels, "level"); err != nil {
			return false, err
		}
		p.Level = *in.Level
	}
	if in.Link != nil {
		if p.Link, err = Link(*in.Link); err != nil {
			return false, err
		}
	}
	if in.Deadline != nil {
		if p.Deadline, err = Date(*in.Deadline, "Deadline"); err != nil {
			return false, err
		}
	}
	if in.Notes != nil {
		if p.Notes, err = text(*in.Notes, maxNotes, "Notes"); err != nil {
			return false, err
		}
	}
	for _, f := range in.Clear {
		switch f {
		case "tuition_year":
			p.TuitionYear = nil
		case "living_year":
			p.LivingYear = nil
		case "duration_months":
			p.DurationMonths = nil
		}
	}
	if err = amount(in.TuitionYear, "Tuition"); err != nil {
		return false, err
	}
	if err = amount(in.LivingYear, "Living costs"); err != nil {
		return false, err
	}
	if in.TuitionYear != nil {
		p.TuitionYear = in.TuitionYear
	}
	if in.LivingYear != nil {
		p.LivingYear = in.LivingYear
	}
	if in.CostCurrency != nil {
		c := strings.ToUpper(strings.TrimSpace(*in.CostCurrency))
		if err = oneOf(c, Currencies, "currency"); err != nil {
			return false, err
		}
		p.CostCurrency = c
	}
	if (p.TuitionYear != nil || p.LivingYear != nil) && p.CostCurrency == "" {
		return false, bad("Choose the currency of the costs.")
	}
	if in.DurationMonths != nil {
		if *in.DurationMonths < 1 || *in.DurationMonths > 120 {
			return false, bad("Length must be between 1 and 120 months.")
		}
		p.DurationMonths = in.DurationMonths
	}
	if in.ReplyBy != nil {
		if p.ReplyBy, err = Date(*in.ReplyBy, "Reply-by date"); err != nil {
			return false, err
		}
	}
	changed := false
	if in.Status != nil && *in.Status != p.Status {
		if err = oneOf(*in.Status, models.ProgramStatuses, "status"); err != nil {
			return false, err
		}
		p.Status, changed = *in.Status, true
	}
	return changed, nil
}

// Citizenship checks an ISO 3166-1 alpha-2 code ("" allowed).
func Citizenship(s string) (string, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "" {
		return "", nil
	}
	if len(s) != 2 || s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' {
		return "", bad("Choose your citizenship from the list.")
	}
	return s, nil
}

// maxAmount caps money fields (whole units; 1 billion covers rupees).
const maxAmount = 1_000_000_000

func amount(v *int, what string) error {
	if v != nil && (*v < 0 || *v > maxAmount) {
		return bad("%s must be between 0 and %d.", what, maxAmount)
	}
	return nil
}
