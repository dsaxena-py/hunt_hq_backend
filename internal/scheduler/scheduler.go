// Package scheduler runs the daily job fetch.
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
	log.Printf("daily fetch scheduled (%q, %s); next run %s",
		spec, timezone, c.Entry(id).Next.Format("Mon Jan 2 15:04 MST"))
	return c, nil
}
