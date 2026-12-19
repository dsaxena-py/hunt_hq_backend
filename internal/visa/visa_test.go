package visa

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

func TestKey(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Amazon.com Services LLC", "amazon"},
		{"AMAZON", "amazon"},
		{"Google LLC", "google"},
		{"The Goldman Sachs Group, Inc.", "goldmansachs"},
		{"Meta Platforms, Inc.", "metaplatforms"},
		{"Stripe, Inc.", "stripe"},
		{"Bank of America N.A.", "bankofamerica"},
		{"", ""},
	} {
		if got := Key(tc.in); got != tc.want {
			t.Errorf("Key(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestScan(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"Great team. We are unable to sponsor visas for this role. Apply now.", "no"},
		{"Candidates must be authorized to work in the US without the need for current or future sponsorship.", "no"},
		{"This position does not offer visa sponsorship.", "no"},
		{"No sponsorship available.", "no"},
		{"Must be a U.S. citizen.", "no"},
		{"Requires an active Top Secret clearance.", "no"},
		{"<p>We will not sponsor H-1B visas.</p>", "no"},
		{"Visa sponsorship is available for this role.", "yes"},
		{"We will sponsor the right candidate.", "yes"},
		{"We offer H-1B sponsorship and relocation.", "yes"},
		{"H1B transfers welcome.", "yes"},
		{"&lt;p&gt;Visa sponsorship is available.&lt;/p&gt;", "yes"},
		{"We build payments software. Benefits include health insurance.", ""},
		{"Our sponsors include big names.", ""},
		{"", ""},
	} {
		got, quote := Scan(tc.text)
		if got != tc.want {
			t.Errorf("Scan(%q) = %q (%q), want %q", tc.text, got, quote, tc.want)
		}
		if got != "" && (quote == "" || strings.Contains(quote, "<")) {
			t.Errorf("Scan(%q) quote = %q", tc.text, quote)
		}
	}
	if _, q := Scan("• Remote friendly • We will not sponsor visas • Equity"); q != "We will not sponsor visas" || !utf8.ValidString(q) {
		t.Errorf("bullet quote = %q", q)
	}
	if _, q := Scan("Great team. We are unable to sponsor visas for this role. Apply now."); q != "We are unable to sponsor visas for this role." {
		t.Errorf("quote = %q", q)
	}
}

func TestReadFile(t *testing.T) {
	dir := t.TempDir()
	rows := [][]string{
		{"CASE_NUMBER", "CASE_STATUS", "VISA_CLASS", "JOB_TITLE", "EMPLOYER_NAME"},
		{"1", "Certified", "H-1B", "Software Engineer", "Stripe, Inc."},
		{"2", "Certified", "H-1B", "software engineer", "STRIPE INC"},
		{"3", "Certified - Withdrawn", "H-1B", "Data Scientist", "Stripe, Inc."},
		{"4", "Denied", "H-1B", "Engineer", "Stripe, Inc."},
		{"5", "Certified", "E-3 Australian", "Engineer", "Stripe, Inc."},
		{"6", "Certified", "H-1B", "Analyst", "Acme Corp"},
	}
	var csvText strings.Builder
	w := csv.NewWriter(&csvText)
	_ = w.WriteAll(rows)
	csvPath := filepath.Join(dir, "lca.csv")
	if err := writeFile(csvPath, csvText.String()); err != nil {
		t.Fatal(err)
	}
	xlsxPath := filepath.Join(dir, "lca.xlsx")
	f := excelize.NewFile()
	for i, r := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		row := make([]any, len(r))
		for j, v := range r {
			row[j] = v
		}
		if err := f.SetSheetRow("Sheet1", cell, &row); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.SaveAs(xlsxPath); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{csvPath, xlsxPath} {
		c := Counts{}
		n, err := c.ReadFile(path, map[string]bool{})
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if n != 4 {
			t.Errorf("%s: counted %d, want 4", path, n)
		}
		s := c["stripe"]
		if s == nil || s.total != 3 {
			t.Fatalf("%s: stripe = %+v", path, s)
		}
		if top := topTitles(s.titles, 5); top[0].Title != "SOFTWARE ENGINEER" || top[0].Count != 2 {
			t.Errorf("%s: top titles = %+v", path, top)
		}
		if mostCommon(s.names) != "STRIPE INC" && mostCommon(s.names) != "Stripe, Inc." {
			t.Errorf("%s: name = %q", path, mostCommon(s.names))
		}
	}
	// The same filings in two files count once.
	c, seen := Counts{}, map[string]bool{}
	for _, path := range []string{csvPath, xlsxPath} {
		if _, err := c.ReadFile(path, seen); err != nil {
			t.Fatal(err)
		}
	}
	if c["stripe"].total != 3 {
		t.Errorf("overlapping files: stripe counted %d, want 3", c["stripe"].total)
	}
	if _, err := (Counts{}).ReadFile(filepath.Join(dir, "x.txt"), nil); err == nil {
		t.Error("want an error for .txt")
	}
}

func writeFile(path, s string) error { return os.WriteFile(path, []byte(s), 0o600) }
