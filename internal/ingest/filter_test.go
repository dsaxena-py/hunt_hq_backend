package ingest

import (
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
)

func f(v float64) *float64 { return &v }
func n(v int) *int         { return &v }

func TestWorkSite(t *testing.T) {
	cases := []struct {
		job  sources.Job
		want string
	}{
		{sources.Job{Title: "Engineer", IsRemote: true}, "remote"},
		{sources.Job{Title: "Engineer (Remote)", Location: "Anywhere"}, "remote"},
		{sources.Job{Title: "Engineer - Hybrid", Location: "NYC", IsRemote: true}, "hybrid"},
		{sources.Job{Title: "Engineer", Location: "NYC", Description: "This is a hybrid role, 3 days a week in office."}, "hybrid"},
		{sources.Job{Title: "Engineer", Location: "NYC", Description: "You'll work 3 days per week in the office."}, "hybrid"},
		{sources.Job{Title: "Cloud Engineer", Location: "NYC", Description: "Experience with hybrid cloud and AWS."}, "onsite"},
		{sources.Job{Title: "Engineer"}, ""},
	}
	for _, c := range cases {
		if got := WorkSite(c.job); got != c.want {
			t.Errorf("WorkSite(%q / %q) = %q, want %q", c.job.Title, c.job.Description, got, c.want)
		}
	}
}

func TestMatches(t *testing.T) {
	q := models.SearchQuery{WorkSite: "any", SalaryMin: n(120000), SalaryMax: n(180000)}
	cases := []struct {
		name string
		q    models.SearchQuery
		job  sources.Job
		site string
		want bool
	}{
		{"overlapping range", q, sources.Job{SalaryMin: f(100000), SalaryMax: f(130000), SalaryPeriod: "YEAR"}, "", true},
		{"below range", q, sources.Job{SalaryMin: f(80000), SalaryMax: f(110000), SalaryPeriod: "YEAR"}, "", false},
		{"above range", q, sources.Job{SalaryMin: f(200000), SalaryMax: f(250000), SalaryPeriod: "YEAR"}, "", false},
		{"hourly converted", q, sources.Job{SalaryMin: f(70), SalaryPeriod: "HOUR"}, "", true},
		{"no salary kept", q, sources.Job{}, "", true},
		{"no salary dropped when required", models.SearchQuery{SalaryRequired: true}, sources.Job{}, "", false},
		{"remote wanted, onsite job", models.SearchQuery{WorkSite: "remote"}, sources.Job{}, "onsite", false},
		{"remote wanted, unknown site", models.SearchQuery{WorkSite: "remote"}, sources.Job{}, "", true},
		{"hybrid wanted, hybrid job", models.SearchQuery{WorkSite: "hybrid"}, sources.Job{}, "hybrid", true},
	}
	for _, c := range cases {
		if got := Matches(c.q, c.job, c.site); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSearchText(t *testing.T) {
	if got := SearchText(models.SearchQuery{Role: "growth engineer", Location: "New York, NY", WorkSite: "hybrid"}); got != "growth engineer hybrid in New York, NY" {
		t.Errorf("got %q", got)
	}
	if got := SearchText(models.SearchQuery{Role: "designer", WorkSite: "remote"}); got != "designer" {
		t.Errorf("got %q", got)
	}
}
