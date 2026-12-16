// Package jsearch fetches jobs from the JSearch API (OpenWeb Ninja), which
// aggregates Google for Jobs: LinkedIn, Indeed, Glassdoor, Monster, ZipRecruiter
// and company career sites.
//
// Docs: https://www.openwebninja.com/api/jsearch
package jsearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
)

const DefaultBaseURL = "https://api.openwebninja.com/jsearch"

// ErrNoAPIKey is returned when the client has no API key configured.
var ErrNoAPIKey = errors.New("jsearch: JSEARCH_API_KEY is not set")

type Client struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
}

func New(apiKey string) *Client {
	return &Client{
		BaseURL: DefaultBaseURL,
		APIKey:  apiKey,
		// Responses can take several seconds per page.
		HTTP: &http.Client{Timeout: 60 * time.Second},
	}
}

// SearchParams maps to GET /search-v2. Zero values are omitted.
type SearchParams struct {
	Query           string // required, e.g. "growth engineer in new york"
	Country         string // ISO 3166-1 alpha-2, default "us"
	DatePosted      string // all, today, 3days, week, month
	RemoteOnly      bool
	EmploymentTypes string // comma list: FULLTIME,CONTRACTOR,PARTTIME,INTERN
	JobRequirements string // comma list
	NumPages        int    // 1-20; each page is up to 10 jobs and one credit
	Cursor          string
}

// SearchResult is one page set of results and the cursor for the next.
type SearchResult struct {
	Jobs       []sources.Job
	NextCursor string
}

// Search runs one JSearch query.
func (c *Client) Search(ctx context.Context, p SearchParams) (*SearchResult, error) {
	if c.APIKey == "" {
		return nil, ErrNoAPIKey
	}
	if p.Query == "" {
		return nil, errors.New("jsearch: query is required")
	}
	q := url.Values{}
	q.Set("query", p.Query)
	setIf(q, "country", p.Country)
	setIf(q, "date_posted", p.DatePosted)
	setIf(q, "employment_types", p.EmploymentTypes)
	setIf(q, "job_requirements", p.JobRequirements)
	setIf(q, "cursor", p.Cursor)
	if p.RemoteOnly {
		q.Set("work_from_home", "true")
	}
	if p.NumPages > 0 {
		q.Set("num_pages", strconv.Itoa(min(p.NumPages, 20)))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/search-v2?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", c.APIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jsearch: request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, fmt.Errorf("jsearch: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jsearch: HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
	}
	return ParseSearch(body)
}

// ParseSearch decodes a /search-v2 response body.
func ParseSearch(body []byte) (*SearchResult, error) {
	var r searchResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("jsearch: decode response: %w", err)
	}
	if r.Status != "" && r.Status != "OK" {
		msg := r.Status
		if r.Error != nil {
			msg += ": " + r.Error.Message
		}
		return nil, fmt.Errorf("jsearch: API status %s", msg)
	}
	out := &SearchResult{NextCursor: r.Data.Cursor}
	for _, j := range r.Data.Jobs {
		out.Jobs = append(out.Jobs, j.toJob())
	}
	return out, nil
}

type searchResponse struct {
	Status string `json:"status"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
	Data struct {
		Jobs   []apiJob `json:"jobs"`
		Cursor string   `json:"cursor"`
	} `json:"data"`
}

type apiJob struct {
	JobID                  string         `json:"job_id"`
	JobTitle               string         `json:"job_title"`
	EmployerName           string         `json:"employer_name"`
	EmployerLogo           *string        `json:"employer_logo"`
	EmployerWebsite        *string        `json:"employer_website"`
	JobPublisher           string         `json:"job_publisher"`
	JobEmploymentType      *string        `json:"job_employment_type"`
	JobApplyLink           string         `json:"job_apply_link"`
	JobApplyIsDirect       bool           `json:"job_apply_is_direct"`
	ApplyOptions           []apiApplyOpt  `json:"apply_options"`
	JobDescription         *string        `json:"job_description"`
	JobIsRemote            *bool          `json:"job_is_remote"`
	JobPostedAtDatetimeUTC *string        `json:"job_posted_at_datetime_utc"`
	JobPostedAtTimestamp   *int64         `json:"job_posted_at_timestamp"`
	JobLocation            *string        `json:"job_location"`
	JobCity                *string        `json:"job_city"`
	JobState               *string        `json:"job_state"`
	JobCountry             *string        `json:"job_country"`
	JobMinSalary           *float64       `json:"job_min_salary"`
	JobMaxSalary           *float64       `json:"job_max_salary"`
	JobSalaryPeriod        *string        `json:"job_salary_period"`
	JobHighlights          map[string]any `json:"job_highlights"`
}

type apiApplyOpt struct {
	Publisher string `json:"publisher"`
	ApplyLink string `json:"apply_link"`
	IsDirect  bool   `json:"is_direct"`
}

func (j apiJob) toJob() sources.Job {
	out := sources.Job{
		Source:         "jsearch",
		ExternalID:     j.JobID,
		Publisher:      j.JobPublisher,
		Title:          j.JobTitle,
		Company:        j.EmployerName,
		CompanyWebsite: deref(j.EmployerWebsite),
		CompanyLogo:    deref(j.EmployerLogo),
		Description:    deref(j.JobDescription),
		EmploymentType: deref(j.JobEmploymentType),
		Location:       deref(j.JobLocation),
		City:           deref(j.JobCity),
		State:          deref(j.JobState),
		Country:        deref(j.JobCountry),
		IsRemote:       j.JobIsRemote != nil && *j.JobIsRemote,
		SalaryMin:      j.JobMinSalary,
		SalaryMax:      j.JobMaxSalary,
		SalaryPeriod:   deref(j.JobSalaryPeriod),
		ApplyLink:      j.JobApplyLink,
		Highlights:     j.JobHighlights,
	}
	if j.JobPostedAtDatetimeUTC != nil {
		if t, err := time.Parse(time.RFC3339, *j.JobPostedAtDatetimeUTC); err == nil {
			out.PostedAt = &t
		}
	}
	if out.PostedAt == nil && j.JobPostedAtTimestamp != nil {
		t := time.Unix(*j.JobPostedAtTimestamp, 0).UTC()
		out.PostedAt = &t
	}
	seen := map[string]bool{}
	add := func(pub, link string, direct bool) {
		if link == "" || seen[link] {
			return
		}
		seen[link] = true
		out.ApplyOptions = append(out.ApplyOptions, sources.ApplyOption{Publisher: pub, Link: link, IsDirect: direct})
	}
	add(j.JobPublisher, j.JobApplyLink, j.JobApplyIsDirect)
	for _, o := range j.ApplyOptions {
		add(o.Publisher, o.ApplyLink, o.IsDirect)
	}
	return out
}

func setIf(q url.Values, k, v string) {
	if v != "" {
		q.Set(k, v)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
