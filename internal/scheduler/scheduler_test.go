package scheduler

import (
	"testing"
	"time"

	"github.com/robfig/cron/v3"
)

func TestRunsLeftToday(t *testing.T) {
	sched, err := cron.ParseStandard("45 0,4,8,12,16,20 * * *")
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation("Asia/Kolkata")
	at := func(h, m int) time.Time { return time.Date(2026, 12, 19, h, m, 0, 0, loc) }
	cases := []struct {
		now  time.Time
		want int
	}{{at(0, 0), 6}, {at(0, 45), 6}, {at(8, 45), 4}, {at(9, 0), 3}, {at(20, 45), 1}, {at(23, 0), 1}}
	for _, c := range cases {
		if got := RunsLeftToday(sched, c.now); got != c.want {
			t.Errorf("%s: %d, want %d", c.now.Format("15:04"), got, c.want)
		}
	}
}
