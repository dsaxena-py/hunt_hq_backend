// Package scheduler runs the scheduled job fetch.
package scheduler

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ingest"
	"github.com/robfig/cron/v3"
)

// Start schedules the fetch with a cron expression in the given time zone.
// The returned cron must be stopped on shutdown.
func Start(spec, timezone string, svc *ingest.Service) (*cron.Cron, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("FETCH_TIMEZONE %q: %w", timezone, err)
	}
	sched, err := cron.ParseStandard(spec)
	if err != nil {
		return nil, fmt.Errorf("FETCH_SCHEDULE %q: %w", spec, err)
	}
	svc.Loc = loc
	svc.RunsLeft = func(now time.Time) int { return RunsLeftToday(sched, now.In(loc)) }
	c := cron.New(cron.WithLocation(loc))
	id, err := c.AddFunc(spec, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		svc.RunScheduled(ctx)
	})
	if err != nil {
		return nil, fmt.Errorf("FETCH_SCHEDULE %q: %w", spec, err)
	}
	c.Start()
	svc.NextRun = func() time.Time { return c.Entry(id).Next }
	log.Printf("fetch scheduled (%q, %s), %d runs a day; next run %s",
		spec, timezone, RunsLeftToday(sched, time.Date(2000, 1, 1, 0, 0, 0, 0, loc)),
		c.Entry(id).Next.Format("Mon Jan 2 15:04 MST"))
	return c, nil
}

// RunsLeftToday counts the scheduled runs from now (included) to the end
// of now's day, at least 1.
func RunsLeftToday(sched cron.Schedule, now time.Time) int {
	end := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	n := 0
	for t := sched.Next(now.Add(-time.Second)); t.Before(end) && n < 1440; t = sched.Next(t) {
		n++
	}
	return max(1, n)
}

// Weekly runs fn on a cron schedule in the given time zone (used for the
// weekly report). The returned cron must be stopped on shutdown.
func Weekly(spec, timezone string, fn func(ctx context.Context, loc *time.Location)) (*cron.Cron, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("FETCH_TIMEZONE %q: %w", timezone, err)
	}
	c := cron.New(cron.WithLocation(loc))
	if _, err := c.AddFunc(spec, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		fn(ctx, loc)
	}); err != nil {
		return nil, fmt.Errorf("REPORT_SCHEDULE %q: %w", spec, err)
	}
	c.Start()
	return c, nil
}
