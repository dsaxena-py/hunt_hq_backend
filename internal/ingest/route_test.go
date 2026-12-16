package ingest

import (
	"os"
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/jsearch"
)

func TestRoutePrefersMatchingATS(t *testing.T) {
	opts := toModelOptions(nil)
	opts = append(opts,
		models.ApplyOption{Publisher: "LinkedIn", Link: "https://www.linkedin.com/jobs/view/1", ATS: "linkedin"},
		models.ApplyOption{Publisher: "Lever", Link: "https://jobs.lever.co/fizz/abc", ATS: "lever"},
	)
	link, a, route := Route("Fizz", opts)
	if route != models.ApplyRouteAuto || a != "lever" || link != "https://jobs.lever.co/fizz/abc" {
		t.Errorf("got %s %s %s", link, a, route)
	}
}

func TestRouteIgnoresOtherCompanysBoard(t *testing.T) {
	// From the JSearch sample: a United Airlines job lists an unrelated Lever board.
	body, err := os.ReadFile("../sources/jsearch/testdata/search_v2.json")
	if err != nil {
		t.Fatal(err)
	}
	res, err := jsearch.ParseSearch(body)
	if err != nil {
		t.Fatal(err)
	}
	j := res.Jobs[0]
	opts := toModelOptions(j.ApplyOptions)
	hasLever := false
	for _, o := range opts {
		hasLever = hasLever || o.ATS == "lever"
	}
	if !hasLever {
		t.Fatal("fixture should contain a Lever option")
	}
	link, _, route := Route(j.Company, opts)
	if route != models.ApplyRouteManual {
		t.Errorf("United Airlines job must not auto-apply via another company's Lever board")
	}
	if link != j.ApplyLink {
		t.Errorf("expected the direct employer link, got %s", link)
	}
}

func TestDedupeKey(t *testing.T) {
	a := DedupeKey("Acme, Inc.", "Growth Engineer", "New York, NY")
	b := DedupeKey("ACME", "Growth  Engineer", "new york, ny")
	if a != b {
		t.Errorf("%q != %q", a, b)
	}
	if a == DedupeKey("Acme", "Growth Engineer II", "New York, NY") {
		t.Error("different titles must not collide")
	}
}
