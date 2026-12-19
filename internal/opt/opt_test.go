package opt

import (
	"testing"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func date(s string) time.Time { t, _ := time.Parse(layout, s); return t }

func TestCount(t *testing.T) {
	p := models.OPTPlan{Kind: models.OPTPost, StartDate: "2026-06-01", EndDate: "2027-05-31"}
	if err := Validate(&p); err != nil {
		t.Fatal(err)
	}
	// Before the start nothing counts.
	r := Count(p, date("2026-05-20"))
	if r.Used != 0 || r.Started || r.LastDay != nil || r.Left != 90 {
		t.Fatalf("before start: %+v", r)
	}
	// Ten days in, unemployed: days 1..10 count.
	r = Count(p, date("2026-06-10"))
	if r.Used != 10 || r.Left != 80 || r.Employed || r.LastDay == nil || *r.LastDay != "2026-08-29" {
		t.Fatalf("unemployed: %+v last=%v", r, r.LastDay)
	}
	// A job from June 5 that continues.
	p.Jobs = []models.OPTJob{{Employer: "Acme", Start: "2026-06-05"}}
	r = Count(p, date("2026-07-01"))
	if r.Used != 4 || !r.Employed || r.LastDay != nil {
		t.Fatalf("employed: %+v", r)
	}
	// It ended June 30; now July 10.
	p.Jobs[0].End = "2026-06-30"
	r = Count(p, date("2026-07-10"))
	if r.Used != 4+10 || r.Employed {
		t.Fatalf("after job: %+v", r)
	}
	// Over the limit.
	p.Jobs = nil
	r = Count(p, date("2026-09-15"))
	if !r.Over || r.Left != 0 || r.LastDay != nil {
		t.Fatalf("over: %+v", r)
	}
	// After the end, counting stops at the end date.
	r = Count(p, date("2028-01-01"))
	if !r.Ended || r.Used != 365 || r.DaysToEnd != 0 {
		t.Fatalf("ended: %+v", r)
	}
}

func TestSTEMAndLastDayCappedAtEnd(t *testing.T) {
	p := models.OPTPlan{Kind: models.OPTSTEM, StartDate: "2026-01-01", EndDate: "2026-03-01",
		Jobs: []models.OPTJob{{Employer: "Acme", Start: "2026-01-01", End: "2026-02-20"}}}
	if err := Validate(&p); err != nil {
		t.Fatal(err)
	}
	r := Count(p, date("2026-02-25"))
	if r.Allowed != 150 || r.Used != 5 || *r.LastDay != "2026-03-01" || r.DaysToEnd != 5 {
		t.Fatalf("stem: %+v last=%v", r, *r.LastDay)
	}
}

func TestValidate(t *testing.T) {
	bad := []models.OPTPlan{
		{Kind: "h1b", StartDate: "2026-01-01", EndDate: "2026-06-01"},
		{Kind: "opt", StartDate: "2026-06-01", EndDate: "2026-01-01"},
		{Kind: "opt", StartDate: "June 1", EndDate: "2026-01-01"},
		{Kind: "opt", StartDate: "2026-01-01", EndDate: "2026-06-01", Jobs: []models.OPTJob{{Start: "2026-03-01", End: "2026-02-01"}}},
	}
	for i, p := range bad {
		if Validate(&p) == nil {
			t.Errorf("%d: want an error", i)
		}
	}
	p := models.OPTPlan{Kind: "opt", StartDate: " 2026-01-01", EndDate: "2026-06-01", Jobs: []models.OPTJob{
		{Employer: " B ", Start: "2026-03-01", End: " "}, {Employer: "A", Start: "2026-02-01", End: "2026-02-10"}}}
	if err := Validate(&p); err != nil {
		t.Fatal(err)
	}
	if p.Jobs[0].Employer != "A" || p.Jobs[1].Employer != "B" || p.Jobs[1].End != "" || p.StartDate != "2026-01-01" {
		t.Fatalf("normalized: %+v", p)
	}
}
