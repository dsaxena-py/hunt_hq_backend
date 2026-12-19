package ingest

import (
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestKeyFor(t *testing.T) {
	same := [][2]models.SearchQuery{
		{{Role: "Sr. SWE", Location: "Brooklyn, NY", Country: "us"}, {Role: "software engineer", Location: "New York", Country: "us"}},
		{{Role: "Data Analyst", Location: "Whitefield, Bengaluru", Country: "in"}, {Role: "data analyst", Location: "Bangalore", Country: "in"}},
		{{Role: "Backend Dev", Location: "Gurugram", Country: "in"}, {Role: "back end developer", Location: "Noida, UP", Country: "in"}},
		{{Role: "Product Manager", Location: "anywhere", Country: "us", WorkSite: "remote"}, {Role: "PM", Location: "Austin", Country: "us", WorkSite: "remote"}},
		{{Role: "ML Engineer", Country: "in"}, {Role: "machine learning engineer II", Location: "India", Country: "in"}},
	}
	for _, p := range same {
		if a, b := KeyFor(p[0]).String(), KeyFor(p[1]).String(); a != b {
			t.Errorf("%q != %q", a, b)
		}
	}
	diff := [][2]models.SearchQuery{
		{{Role: "software engineer", Country: "us"}, {Role: "software engineer", Country: "in"}},
		{{Role: "software engineer", Location: "Pune", Country: "in"}, {Role: "software engineer", Location: "Chennai", Country: "in"}},
		{{Role: "software engineer", Location: "Pune", Country: "in"}, {Role: "software engineer", Location: "Pune", Country: "in", WorkSite: "remote"}},
	}
	for _, p := range diff {
		if a, b := KeyFor(p[0]).String(), KeyFor(p[1]).String(); a == b {
			t.Errorf("both %q", a)
		}
	}
	if got := KeyFor(models.SearchQuery{Role: "Senior Data Engineer", Location: "Bengaluru", Country: "in"}).Text(); got != "data engineer in Bangalore" {
		t.Errorf("text = %q", got)
	}
	if got := KeyFor(models.SearchQuery{Role: "Designer", Location: "Tulsa, OK", Country: "us"}).Text(); got != "designer in Tulsa, OK" {
		t.Errorf("unknown place text = %q", got)
	}
}

func TestTitleMatchesAndPlace(t *testing.T) {
	if !TitleMatches(NormalizeRole("Sr. Software Engineer, Payments"), "senior software engineer") {
		t.Error("senior title should match")
	}
	if TitleMatches(NormalizeRole("Software Engineer"), "senior software engineer") {
		t.Error("role words must all be in the title")
	}
	if !InPlace("in", "delhi ncr", models.Posting{Location: "Gurugram, Haryana"}) || InPlace("in", "delhi ncr", models.Posting{Location: "Pune"}) {
		t.Error("InPlace delhi ncr")
	}
	if !InPlace("us", "tulsa ok", models.Posting{City: "Tulsa", State: "OK"}) {
		t.Error("InPlace unknown place")
	}
}
