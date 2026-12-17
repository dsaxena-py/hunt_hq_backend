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

func TestCanAskForTrial(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) User { e := now.Add(d); return User{TrialEndsAt: &e} }
	req := func(status string) TrialExtensionRequest { return TrialExtensionRequest{Status: status} }
	cases := []struct {
		name string
		u    User
		reqs []TrialExtensionRequest
		ok   bool
	}{
		{"plenty of trial left", at(10 * 24 * time.Hour), nil, false},
		{"last 3 days", at(2 * 24 * time.Hour), nil, true},
		{"exactly 3 days", at(TrialAskWindow), nil, true},
		{"ended", at(-time.Hour), nil, true},
		{"waiting for a reply", at(-time.Hour), []TrialExtensionRequest{req(TrialRequestPending)}, false},
		{"declined before", at(-time.Hour), []TrialExtensionRequest{req(TrialRequestDeclined)}, true},
		{"asked too often", at(-time.Hour), []TrialExtensionRequest{req(TrialRequestApproved), req(TrialRequestDeclined), req(TrialRequestApproved)}, false},
	}
	for _, c := range cases {
		ok, why := CanAskForTrial(c.u, c.reqs, now)
		if ok != c.ok || (!ok && why == "") {
			t.Errorf("%s: got %v %q, want %v", c.name, ok, why, c.ok)
		}
	}
}
