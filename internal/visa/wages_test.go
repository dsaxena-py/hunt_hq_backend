package visa

import (
	"encoding/csv"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnnual(t *testing.T) {
	cases := []struct {
		rate, unit string
		want       int
	}{
		{"$125,000.00", "Year", 125000},
		{"60", "Hour", 124800},
		{"10000", "Month", 120000},
		{"4000", "Bi-Weekly", 104000},
		{"2000", "Week", 104000},
		{"12", "Year", 0},       // a typo, not a salary
		{"abc", "Year", 0},      // unreadable
		{"100000", "Decade", 0}, // unknown unit
	}
	for _, c := range cases {
		if got := Annual(c.rate, c.unit); got != c.want {
			t.Errorf("Annual(%q, %q) = %d, want %d", c.rate, c.unit, got, c.want)
		}
	}
}

func TestSummarizeAndSimilarity(t *testing.T) {
	w := Summarize("k", "T", "FY2025", []int{100, 300, 200, 400, 500})
	if w.Min != 100 || w.P25 != 200 || w.Median != 300 || w.P75 != 400 || w.Max != 500 || w.Filings != 5 {
		t.Fatalf("summary = %+v", w)
	}
	if s := TitleSimilarity("Sr. Software Engineer", "SENIOR SOFTWARE ENGINEER"); s != 1 {
		t.Errorf("abbreviations: %v", s)
	}
	if s := TitleSimilarity("Software Engineer II", "SOFTWARE ENGINEER"); s < similarTitle {
		t.Errorf("level: %v", s)
	}
	if s := TitleSimilarity("Data Scientist", "SOFTWARE ENGINEER"); s != 0 {
		t.Errorf("different: %v", s)
	}
}

func TestReadWages(t *testing.T) {
	rows := [][]string{
		{"CASE_NUMBER", "CASE_STATUS", "VISA_CLASS", "JOB_TITLE", "EMPLOYER_NAME", "WAGE_RATE_OF_PAY_FROM", "WAGE_UNIT_OF_PAY"},
		{"1", "Certified", "H-1B", "Software Engineer", "Stripe, Inc.", "$150,000.00", "Year"},
		{"2", "Certified", "H-1B", "software  engineer", "STRIPE INC", "170000", "Year"},
		{"3", "Certified", "H-1B", "Data Scientist", "Stripe, Inc.", "80", "Hour"},
		{"4", "Certified", "H-1B", "Analyst", "Stripe, Inc.", "", ""},
	}
	var b strings.Builder
	_ = csv.NewWriter(&b).WriteAll(rows)
	path := filepath.Join(t.TempDir(), "lca.csv")
	if err := writeFile(path, b.String()); err != nil {
		t.Fatal(err)
	}
	c := Counts{}
	if _, err := c.ReadFile(path, nil); err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, r := range c.wageRows("FY2025") {
		got[r.Title] = r.Median
	}
	want := map[string]int{"": 166400, "SOFTWARE ENGINEER": 160000, "DATA SCIENTIST": 166400}
	if len(got) != len(want) {
		t.Fatalf("rows = %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%q median = %d, want %d", k, got[k], v)
		}
	}
	if c["stripe"].total != 4 {
		t.Errorf("filings = %d", c["stripe"].total)
	}
}
