package jsearch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestParseSearchFixture(t *testing.T) {
	body, err := os.ReadFile("testdata/search_v2.json")
	if err != nil {
		t.Fatal(err)
	}
	res, err := ParseSearch(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Jobs) != 10 {
		t.Fatalf("got %d jobs, want 10", len(res.Jobs))
	}
	if res.NextCursor == "" {
		t.Error("expected a next cursor")
	}
	j := res.Jobs[0]
	if j.Company != "United Airlines" || j.Title == "" || j.ApplyLink == "" {
		t.Errorf("unexpected first job: %+v", j)
	}
	if j.PostedAt == nil {
		t.Error("expected PostedAt to be parsed")
	}
	if len(j.ApplyOptions) < 2 {
		t.Errorf("expected apply options, got %d", len(j.ApplyOptions))
	}
	if j.ApplyOptions[0].Link != j.ApplyLink {
		t.Error("primary apply link should come first")
	}
}

func TestSearchSendsKeyAndParams(t *testing.T) {
	body, _ := os.ReadFile("testdata/search_v2.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search-v2" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "test-key" {
			t.Errorf("missing api key header")
		}
		q := r.URL.Query()
		if q.Get("query") != "growth engineer in new york" || q.Get("date_posted") != "today" ||
			q.Get("work_from_home") != "true" || q.Get("num_pages") != "2" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		w.Write(body)
	}))
	defer srv.Close()

	c := New("test-key")
	c.BaseURL = srv.URL
	res, err := c.Search(context.Background(), SearchParams{
		Query: "growth engineer in new york", DatePosted: "today", RemoteOnly: true, NumPages: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Jobs) != 10 {
		t.Errorf("got %d jobs", len(res.Jobs))
	}
}

func TestSearchErrors(t *testing.T) {
	if _, err := New("").Search(context.Background(), SearchParams{Query: "x"}); err != ErrNoAPIKey {
		t.Errorf("want ErrNoAPIKey, got %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Invalid API key"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	c := New("bad")
	c.BaseURL = srv.URL
	if _, err := c.Search(context.Background(), SearchParams{Query: "x"}); err == nil {
		t.Error("expected error on 401")
	}
}
