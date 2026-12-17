package models

import (
	"testing"
	"time"
)

func TestTrialAt(t *testing.T) {
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, TrialDays)
	u := User{CreatedAt: start, TrialEndsAt: &end}
	cases := []struct {
		now    time.Time
		left   int
		active bool
	}{
		{start, 14, true},
		{start.Add(time.Hour), 14, true}, // part of a day counts as a day
		{end.Add(-25 * time.Hour), 2, true},
		{end.Add(-time.Minute), 1, true},
		{end, 0, false},
		{end.AddDate(0, 0, 3), 0, false},
	}
	for _, c := range cases {
		got := u.TrialAt(c.now)
		if got.DaysLeft != c.left || got.Active != c.active || !got.EndsAt.Equal(end) {
			t.Errorf("at %v: got %+v, want %d days, active %v", c.now, got, c.left, c.active)
		}
	}
	// Without a stored end, the trial runs from sign-up.
	if got := (User{CreatedAt: start}).TrialAt(start); !got.EndsAt.Equal(end) {
		t.Errorf("default end = %v, want %v", got.EndsAt, end)
	}
}
