package boards

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/boards/acme/jobs":
			w.Write([]byte(`{"jobs":[{"id":11,"title":"Backend Engineer","first_published":"2026-12-01T10:00:00Z","location":{"name":"Remote - US"},"content":"&lt;p&gt;We will sponsor visas.&lt;/p&gt;","company_name":"Acme"}]}`))
		case "/v0/postings/acme":
			w.Write([]byte(`[{"id":"abc","text":"Data Engineer","hostedUrl":"https://jobs.lever.co/acme/abc","createdAt":1764583200000,"categories":{"location":"New York","commitment":"Full-time"},"workplaceType":"onsite","descriptionPlain":"Build pipelines.","lists":[{"text":"Requirements","content":"<li>SQL</li>"}]}]`))
		case "/posting-api/job-board/acme":
			w.Write([]byte(`{"jobs":[{"id":"x1","title":"Designer","location":"Remote","isRemote":true,"publishedAt":"2026-12-02T00:00:00Z","jobUrl":"https://jobs.ashbyhq.com/acme/x1","descriptionPlain":"Design things."},{"id":"x2","title":"Hidden","isListed":false}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New().WithBaseURL(srv.URL)
	ctx := context.Background()

	gh, err := c.Fetch(ctx, "greenhouse", "acme", "Acme Inc")
	if err != nil || len(gh) != 1 {
		t.Fatalf("greenhouse: %v %+v", err, gh)
	}
	if gh[0].ApplyLink != "https://job-boards.greenhouse.io/acme/jobs/11" || gh[0].Company != "Acme Inc" ||
		!gh[0].IsRemote || gh[0].Description != "We will sponsor visas." || gh[0].PostedAt == nil {
		t.Errorf("greenhouse job = %+v", gh[0])
	}
	lv, err := c.Fetch(ctx, "lever", "acme", "Acme")
	if err != nil || len(lv) != 1 || lv[0].Title != "Data Engineer" || lv[0].IsRemote || lv[0].PostedAt == nil {
		t.Fatalf("lever: %v %+v", err, lv)
	}
	ab, err := c.Fetch(ctx, "ashby", "acme", "Acme")
	if err != nil || len(ab) != 1 || !ab[0].IsRemote {
		t.Fatalf("ashby: %v %+v", err, ab)
	}
	if _, err := c.Fetch(ctx, "lever", "nobody", "X"); err != ErrNotFound {
		t.Errorf("missing board: %v", err)
	}
}

func TestParseBoard(t *testing.T) {
	for _, tc := range []struct{ in, ats, slug string }{
		{"https://boards.greenhouse.io/stripe", "greenhouse", "stripe"},
		{"job-boards.greenhouse.io/stripe/jobs/123", "greenhouse", "stripe"},
		{"https://jobs.lever.co/netflix/abc-123", "lever", "netflix"},
		{"https://jobs.ashbyhq.com/openai", "ashby", "openai"},
		{"https://www.linkedin.com/company/x", "", ""},
	} {
		a, s, ok := ParseBoard(tc.in)
		if a != tc.ats || s != tc.slug || ok != (tc.ats != "") {
			t.Errorf("ParseBoard(%q) = %q %q %v", tc.in, a, s, ok)
		}
	}
}
