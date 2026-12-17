package report

import (
	"testing"
	"time"
)

func TestWindow(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC) // Dec 16, 10pm in New York
	s, e := Window(now, ny, 0)
	if got := s.Format("2006-01-02 15:04 MST"); got != "2026-12-10 00:00 EST" {
		t.Errorf("start = %s", got)
	}
	if got := e.Format("2006-01-02"); got != "2026-12-17" {
		t.Errorf("end = %s", got)
	}
	s1, e1 := Window(now, ny, 1)
	if !e1.Equal(s) || !s1.Equal(s.AddDate(0, 0, -7)) {
		t.Errorf("previous week = %s - %s", s1, e1)
	}
}

func TestSummary(t *testing.T) {
	if got := Summary(Stats{Found: 12, Applied: 1, Interviews: 2, Responses: 3}); got != "12 new jobs, 1 application, 2 interviews" {
		t.Errorf("got %q", got)
	}
	if got := Summary(Stats{Found: 1, Applied: 0, Responses: 1}); got != "1 new job, 0 applications, 1 reply" {
		t.Errorf("got %q", got)
	}
}
