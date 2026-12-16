// Package workday fetches postings from a company's Workday careers site.
//
// Workday career sites (https://{tenant}.wdN.myworkdayjobs.com/{site}) load
// their postings from a public JSON endpoint:
//
//	POST /wday/cxs/{tenant}/{site}/jobs
//
// No login is required. Each company has its own site, so companies are
// configured one by one.
package workday

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
)

// pageSize is the largest page Workday's endpoint accepts.
const pageSize = 20

type Client struct {
	HTTP *http.Client
	// Now is used to turn "Posted 3 Days Ago" into a date. Defaults to time.Now.
	Now func() time.Time
}

func New() *Client {
	return &Client{HTTP: &http.Client{Timeout: 30 * time.Second}, Now: time.Now}
}

// Site identifies one Workday careers site.
type Site struct {
	Origin string // https://nvidia.wd5.myworkdayjobs.com
	Tenant string // nvidia
	Name   string // NVIDIAExternalCareerSite
}

var localeRe = regexp.MustCompile(`^[a-z]{2}-[A-Z]{2}$`)

// ParseCareersURL extracts the site from a careers page URL such as
// https://nvidia.wd5.myworkdayjobs.com/en-US/NVIDIAExternalCareerSite.
func ParseCareersURL(raw string) (Site, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return Site{}, fmt.Errorf("workday: invalid careers URL %q", raw)
	}
	host := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(host, ".myworkdayjobs.com") && !strings.HasSuffix(host, ".myworkdaysite.com") {
		return Site{}, fmt.Errorf("workday: %q is not a myworkdayjobs.com URL", raw)
	}
	var parts []string
	for _, p := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if p != "" && !localeRe.MatchString(p) {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return Site{}, fmt.Errorf("workday: careers URL %q has no site name (expected https://{company}.wdN.myworkdayjobs.com/{site})", raw)
	}
	return Site{
		Origin: "https://" + host,
		Tenant: strings.Split(host, ".")[0],
		Name:   parts[0],
	}, nil
}

// FetchParams controls one company fetch.
type FetchParams struct {
	Company    string // display name stored on each job
	CareersURL string
	SearchText string
	MaxJobs    int // stop after this many postings (default 40)
	MaxAgeDays int // skip postings older than this (0 = no limit)
}

// Fetch returns the newest postings from one company's Workday site.
func (c *Client) Fetch(ctx context.Context, p FetchParams) ([]sources.Job, error) {
	site, err := ParseCareersURL(p.CareersURL)
	if err != nil {
		return nil, err
	}
	if p.MaxJobs <= 0 {
		p.MaxJobs = 40
	}
	var cutoff time.Time
	if p.MaxAgeDays > 0 {
		n := c.now()
		cutoff = time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, n.Location()).AddDate(0, 0, -p.MaxAgeDays)
	}
	var out []sources.Job
	for offset := 0; offset < p.MaxJobs; offset += pageSize {
		page, total, err := c.fetchPage(ctx, site, p.SearchText, offset)
		if err != nil {
			return out, err
		}
		for _, jp := range page {
			j := jp.toJob(site, p.Company, c.now())
			if !cutoff.IsZero() && j.PostedAt != nil && j.PostedAt.Before(cutoff) {
				continue
			}
			out = append(out, j)
			if len(out) >= p.MaxJobs {
				return out, nil
			}
		}
		if len(page) < pageSize || offset+pageSize >= total {
			break
		}
	}
	return out, nil
}

func (c *Client) fetchPage(ctx context.Context, site Site, search string, offset int) ([]posting, int, error) {
	reqBody, _ := json.Marshal(map[string]any{
		"appliedFacets": map[string]any{},
		"limit":         pageSize,
		"offset":        offset,
		"searchText":    search,
	})
	endpoint := fmt.Sprintf("%s/wday/cxs/%s/%s/jobs", site.Origin, site.Tenant, site.Name)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("workday %s: request failed: %w", site.Tenant, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, 0, fmt.Errorf("workday %s: read response: %w", site.Tenant, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("workday %s: HTTP %d", site.Tenant, resp.StatusCode)
	}
	var r struct {
		Total       int       `json:"total"`
		JobPostings []posting `json:"jobPostings"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, 0, fmt.Errorf("workday %s: decode response: %w", site.Tenant, err)
	}
	return r.JobPostings, r.Total, nil
}

type posting struct {
	Title         string   `json:"title"`
	ExternalPath  string   `json:"externalPath"`
	LocationsText string   `json:"locationsText"`
	PostedOn      string   `json:"postedOn"`
	BulletFields  []string `json:"bulletFields"`
	RemoteType    string   `json:"remoteType"`
}

func (p posting) toJob(site Site, company string, now time.Time) sources.Job {
	link := site.Origin + "/" + site.Name + p.ExternalPath
	id := p.ExternalPath
	if len(p.BulletFields) > 0 && p.BulletFields[0] != "" {
		id = p.BulletFields[0]
	}
	if company == "" {
		company = site.Tenant
	}
	remote := strings.Contains(strings.ToLower(p.RemoteType+" "+p.LocationsText), "remote")
	return sources.Job{
		Source:       "workday",
		ExternalID:   site.Tenant + ":" + id,
		Publisher:    "Workday",
		Title:        p.Title,
		Company:      company,
		Location:     p.LocationsText,
		IsRemote:     remote,
		PostedAt:     ParsePostedOn(p.PostedOn, now),
		ApplyLink:    link,
		ApplyOptions: []sources.ApplyOption{{Publisher: company + " (Workday)", Link: link, IsDirect: true}},
	}
}

var daysAgoRe = regexp.MustCompile(`(?i)(\d+)\+?\s+days?\s+ago`)

// ParsePostedOn converts Workday's "Posted Today", "Posted Yesterday",
// "Posted 3 Days Ago" or "Posted 30+ Days Ago" into a date. Nil if unknown.
func ParsePostedOn(s string, now time.Time) *time.Time {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	l := strings.ToLower(s)
	var t time.Time
	switch {
	case strings.Contains(l, "today"):
		t = day
	case strings.Contains(l, "yesterday"):
		t = day.AddDate(0, 0, -1)
	default:
		m := daysAgoRe.FindStringSubmatch(s)
		if m == nil {
			return nil
		}
		n, _ := strconv.Atoi(m[1])
		t = day.AddDate(0, 0, -n)
	}
	return &t
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}
