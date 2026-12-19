// Package opt counts unemployment days on F-1 OPT. Post-completion OPT
// allows 90 days of unemployment; with the STEM extension the limit is 150
// days in total, counting both periods. Days are counted from the start of
// OPT up to today (or the end of the authorization), and a day counts as
// unemployment unless one of the user's work periods covers it. It is an
// estimate from what the user enters: the SEVP Portal and their DSO hold
// the official count.
package opt

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

const layout = "2006-01-02"

// Allowed is the unemployment limit for a kind of OPT.
func Allowed(kind string) int {
	if kind == models.OPTSTEM {
		return 150
	}
	return 90
}

// MaxJobs caps how many work periods a plan holds.
const MaxJobs = 30

// Result is where a user stands today.
type Result struct {
	Allowed int `json:"allowed"`
	Used    int `json:"used"`
	Left    int `json:"left"`
	// Employed: a work period covers today.
	Employed bool `json:"employed"`
	// Started/Ended: today is after the start / past the end of the
	// authorization.
	Started bool `json:"started"`
	Ended   bool `json:"ended"`
	// LastDay: if unemployed from today on, the last day before the limit
	// is passed (nil when employed, before the start or after the end).
	LastDay *string `json:"last_day"`
	// Over: the limit has been passed.
	Over bool `json:"over"`
	// DaysToEnd is how many days of authorization are left, today included.
	DaysToEnd int `json:"days_to_end"`
}

func parse(s string) (time.Time, error) {
	return time.Parse(layout, strings.TrimSpace(s))
}

// day is a date with no time zone, so day arithmetic is exact.
func day(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }

// Validate checks a plan and normalizes its dates and work periods.
func Validate(p *models.OPTPlan) error {
	if p.Kind != models.OPTPost && p.Kind != models.OPTSTEM {
		return errors.New("kind must be opt or stem")
	}
	start, err := parse(p.StartDate)
	if err != nil {
		return errors.New("start_date must be a date like 2026-06-01")
	}
	end, err := parse(p.EndDate)
	if err != nil {
		return errors.New("end_date must be a date like 2027-05-31")
	}
	if !end.After(start) {
		return errors.New("the end date must be after the start date")
	}
	if end.Sub(start) > 4*366*24*time.Hour {
		return errors.New("OPT with the STEM extension lasts at most 3 years: check the dates")
	}
	p.StartDate, p.EndDate = start.Format(layout), end.Format(layout)
	if len(p.Jobs) > MaxJobs {
		return fmt.Errorf("add at most %d work periods", MaxJobs)
	}
	for i := range p.Jobs {
		j := &p.Jobs[i]
		j.Employer = strings.TrimSpace(j.Employer)
		if len(j.Employer) > 120 {
			return errors.New("employer names can be at most 120 characters")
		}
		js, err := parse(j.Start)
		if err != nil {
			return fmt.Errorf("work period %d: the start must be a date", i+1)
		}
		j.Start = js.Format(layout)
		if strings.TrimSpace(j.End) == "" {
			j.End = ""
			continue
		}
		je, err := parse(j.End)
		if err != nil {
			return fmt.Errorf("work period %d: the end must be a date, or empty while it continues", i+1)
		}
		if je.Before(js) {
			return fmt.Errorf("work period %d ends before it starts", i+1)
		}
		j.End = je.Format(layout)
	}
	sort.SliceStable(p.Jobs, func(a, b int) bool { return p.Jobs[a].Start < p.Jobs[b].Start })
	return nil
}

type span struct{ from, to time.Time } // inclusive; to is far away when open

// Count works out the plan's standing on today (the user's local date).
// The plan must have passed Validate.
func Count(p models.OPTPlan, today time.Time) Result {
	today = day(today)
	start, _ := parse(p.StartDate)
	end, _ := parse(p.EndDate)
	r := Result{Allowed: Allowed(p.Kind)}
	var spans []span
	for _, j := range p.Jobs {
		from, err := parse(j.Start)
		if err != nil {
			continue
		}
		to := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
		if j.End != "" {
			if t, err := parse(j.End); err == nil {
				to = t
			}
		}
		spans = append(spans, span{from, to})
	}
	covered := func(d time.Time) bool {
		for _, s := range spans {
			if !d.Before(s.from) && !d.After(s.to) {
				return true
			}
		}
		return false
	}
	r.Started = !today.Before(start)
	r.Ended = today.After(end)
	last := today
	if last.After(end) {
		last = end
	}
	for d := start; !d.After(last); d = d.AddDate(0, 0, 1) {
		if !covered(d) {
			r.Used++
		}
	}
	r.Left = r.Allowed - r.Used
	if r.Left < 0 {
		r.Left = 0
	}
	r.Over = r.Used > r.Allowed
	r.Employed = r.Started && !r.Ended && covered(today)
	if !r.Ended {
		from := today
		if from.Before(start) {
			from = start
		}
		r.DaysToEnd = int(end.Sub(from).Hours()/24) + 1
	}
	if r.Started && !r.Ended && !r.Employed && !r.Over {
		// Today is already counted, so the remaining days run from tomorrow.
		d := today.AddDate(0, 0, r.Left)
		if d.After(end) {
			d = end
		}
		s := d.Format(layout)
		r.LastDay = &s
	}
	return r
}
