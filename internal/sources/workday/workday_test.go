package workday

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseCareersURL(t *testing.T) {
	cases := []struct {
		in, origin, tenant, name string
	}{
		{"https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite", "https://nvidia.wd5.myworkdayjobs.com", "nvidia", "NVIDIAExternalCareerSite"},
		{"https://nvidia.wd5.myworkdayjobs.com/en-US/NVIDIAExternalCareerSite/", "https://nvidia.wd5.myworkdayjobs.com", "nvidia", "NVIDIAExternalCareerSite"},
		{"https://salesforce.wd12.myworkdayjobs.com/External_Career_Site/job/x", "https://salesforce.wd12.myworkdayjobs.com", "salesforce", "External_Career_Site"},
	}
	for _, c := range cases {
		s, err := ParseCareersURL(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if s.Origin != c.origin || s.Tenant != c.tenant || s.Name != c.name {
			t.Errorf("%s: got %+v", c.in, s)
		}
	}
	for _, bad := range []string{"https://example.com/jobs", "https://nvidia.wd5.myworkdayjobs.com/", "nope"} {
		if _, err := ParseCareersURL(bad); err == nil {
			t.Errorf("%s: expected error", bad)
		}
	}
}

func TestParsePostedOn(t *testing.T) {
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	cases := map[string]string{
		"Posted Today":        "2026-12-16",
		"Posted Yesterday":    "2026-12-15",
		"Posted 3 Days Ago":   "2026-12-13",
		"Posted 30+ Days Ago": "2026-11-16",
	}
	for in, want := range cases {
		got := ParsePostedOn(in, now)
		if got == nil || got.Format("2006-01-02") != want {
			t.Errorf("%q: got %v, want %s", in, got, want)
		}
	}
	if ParsePostedOn("", now) != nil {
		t.Error("empty should be nil")
	}
}

func TestFetchPaginatesAndFilters(t *testing.T) {
	// 25 postings: index i was posted i days ago.
	var all []map[string]any
	for i := 0; i < 25; i++ {
		posted := fmt.Sprintf("Posted %d Days Ago", i)
		if i == 0 {
			posted = "Posted Today"
		}
		all = append(all, map[string]any{
			"title":         fmt.Sprintf("Engineer %d", i),
			"externalPath":  fmt.Sprintf("/job/Remote/Engineer-%d_JR%d", i, i),
			"locationsText": "US, Remote",
			"postedOn":      posted,
			"bulletFields":  []string{fmt.Sprintf("JR%d", i)},
		})
	}
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/wday/cxs/acme/Careers/jobs" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			Limit, Offset int
			SearchText    string
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body.SearchText != "engineer" || body.Limit != 20 {
			t.Errorf("unexpected body %+v", body)
		}
		end := min(body.Offset+body.Limit, len(all))
		json.NewEncoder(w).Encode(map[string]any{"total": len(all), "jobPostings": all[body.Offset:end]})
	}))
	defer srv.Close()

	c := New()
	c.Now = func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }
	// Point the client at the test server by rewriting requests.
	c.HTTP = &http.Client{Transport: rewrite{srv.URL}}

	jobs, err := c.Fetch(context.Background(), FetchParams{
		Company:    "Acme",
		CareersURL: "https://acme.wd1.myworkdayjobs.com/en-US/Careers",
		SearchText: "engineer",
		MaxAgeDays: 7,
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Errorf("expected 2 page requests, got %d", calls)
	}
	if len(jobs) != 8 { // posted 0..7 days ago
		t.Fatalf("got %d jobs, want 8", len(jobs))
	}
	j := jobs[0]
	if j.Company != "Acme" || !j.IsRemote || j.ExternalID != "acme:JR0" ||
		j.ApplyLink != "https://acme.wd1.myworkdayjobs.com/Careers/job/Remote/Engineer-0_JR0" {
		t.Errorf("unexpected job %+v", j)
	}
}

// rewrite sends every request to the test server, keeping the path.
type rewrite struct{ target string }

func (rw rewrite) RoundTrip(r *http.Request) (*http.Response, error) {
	u := rw.target + r.URL.Path
	req, _ := http.NewRequestWithContext(r.Context(), r.Method, u, r.Body)
	req.Header = r.Header
	if !strings.HasPrefix(u, "http://127.0.0.1") {
		return nil, fmt.Errorf("unexpected target %s", u)
	}
	return http.DefaultTransport.RoundTrip(req)
}
