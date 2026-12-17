// Package boards reads the public job boards of Greenhouse, Lever and Ashby,
// used to watch companies for new openings.
package boards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ats"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
)

// ErrNotFound means the board doesn't exist.
var ErrNotFound = errors.New("job board not found")

type Client struct {
	HTTP *http.Client
	// Base URLs of each board API; tests point them at a stand-in server.
	GreenhouseURL, LeverURL, AshbyURL string
}

func New() *Client {
	return &Client{
		HTTP:          &http.Client{Timeout: 30 * time.Second},
		GreenhouseURL: "https://boards-api.greenhouse.io",
		LeverURL:      "https://api.lever.co",
		AshbyURL:      "https://api.ashbyhq.com",
	}
}

// WithBaseURL points every board API at one server (for tests).
func (c *Client) WithBaseURL(base string) *Client {
	base = strings.TrimRight(base, "/")
	c.GreenhouseURL, c.LeverURL, c.AshbyURL = base, base, base
	return c
}

// Fetch returns every open posting on a company's board.
func (c *Client) Fetch(ctx context.Context, atsName, slug, company string) ([]sources.Job, error) {
	slug = url.PathEscape(strings.ToLower(strings.TrimSpace(slug)))
	if slug == "" {
		return nil, errors.New("missing board name")
	}
	switch atsName {
	case ats.Greenhouse:
		return c.greenhouse(ctx, slug, company)
	case ats.Lever:
		return c.lever(ctx, slug, company)
	case ats.Ashby:
		return c.ashby(ctx, slug, company)
	}
	return nil, fmt.Errorf("can't watch %s boards", atsName)
}

func (c *Client) get(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("board answered %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(out)
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func option(link string) []sources.ApplyOption {
	return []sources.ApplyOption{{Publisher: "Company careers page", Link: link, IsDirect: true}}
}

func (c *Client) greenhouse(ctx context.Context, slug, company string) ([]sources.Job, error) {
	var body struct {
		Jobs []struct {
			ID             int64     `json:"id"`
			Title          string    `json:"title"`
			UpdatedAt      time.Time `json:"updated_at"`
			FirstPublished time.Time `json:"first_published"`
			Location       struct {
				Name string `json:"name"`
			} `json:"location"`
			Content     string `json:"content"`
			CompanyName string `json:"company_name"`
		} `json:"jobs"`
	}
	if err := c.get(ctx, c.GreenhouseURL+"/v1/boards/"+slug+"/jobs?content=true", &body); err != nil {
		return nil, err
	}
	out := make([]sources.Job, 0, len(body.Jobs))
	for _, j := range body.Jobs {
		posted := j.FirstPublished
		if posted.IsZero() {
			posted = j.UpdatedAt
		}
		name := company
		if name == "" {
			name = j.CompanyName
		}
		// The canonical board link, which the extension and question reader know.
		link := fmt.Sprintf("https://job-boards.greenhouse.io/%s/jobs/%d", slug, j.ID)
		out = append(out, sources.Job{
			Source: ats.Greenhouse, ExternalID: fmt.Sprint(j.ID), Publisher: "Greenhouse",
			Title: strings.TrimSpace(j.Title), Company: name, Location: j.Location.Name,
			IsRemote:    strings.Contains(strings.ToLower(j.Location.Name), "remote"),
			Description: visa.PlainText(j.Content), PostedAt: timeOrNil(posted),
			ApplyLink: link, ApplyOptions: option(link),
		})
	}
	return out, nil
}

func (c *Client) lever(ctx context.Context, slug, company string) ([]sources.Job, error) {
	var body []struct {
		ID         string `json:"id"`
		Text       string `json:"text"`
		HostedURL  string `json:"hostedUrl"`
		CreatedAt  int64  `json:"createdAt"`
		Categories struct {
			Location   string `json:"location"`
			Commitment string `json:"commitment"`
		} `json:"categories"`
		WorkplaceType    string `json:"workplaceType"`
		DescriptionPlain string `json:"descriptionPlain"`
		AdditionalPlain  string `json:"additionalPlain"`
		Lists            []struct {
			Text    string `json:"text"`
			Content string `json:"content"`
		} `json:"lists"`
	}
	if err := c.get(ctx, c.LeverURL+"/v0/postings/"+slug+"?mode=json", &body); err != nil {
		return nil, err
	}
	out := make([]sources.Job, 0, len(body))
	for _, j := range body {
		desc := []string{j.DescriptionPlain}
		for _, l := range j.Lists {
			desc = append(desc, l.Text+":\n"+visa.PlainText(l.Content))
		}
		desc = append(desc, j.AdditionalPlain)
		var posted time.Time
		if j.CreatedAt > 0 {
			posted = time.UnixMilli(j.CreatedAt)
		}
		link := j.HostedURL
		if link == "" {
			link = "https://jobs.lever.co/" + slug + "/" + j.ID
		}
		out = append(out, sources.Job{
			Source: ats.Lever, ExternalID: j.ID, Publisher: "Lever",
			Title: strings.TrimSpace(j.Text), Company: company, Location: j.Categories.Location,
			EmploymentType: j.Categories.Commitment,
			IsRemote:       j.WorkplaceType == "remote" || strings.Contains(strings.ToLower(j.Categories.Location), "remote"),
			Description:    strings.TrimSpace(strings.Join(desc, "\n\n")), PostedAt: timeOrNil(posted),
			ApplyLink: link, ApplyOptions: option(link),
		})
	}
	return out, nil
}

func (c *Client) ashby(ctx context.Context, slug, company string) ([]sources.Job, error) {
	var body struct {
		Jobs []struct {
			ID               string    `json:"id"`
			Title            string    `json:"title"`
			Location         string    `json:"location"`
			IsRemote         bool      `json:"isRemote"`
			IsListed         *bool     `json:"isListed"`
			WorkplaceType    string    `json:"workplaceType"`
			EmploymentType   string    `json:"employmentType"`
			DescriptionPlain string    `json:"descriptionPlain"`
			DescriptionHTML  string    `json:"descriptionHtml"`
			PublishedAt      time.Time `json:"publishedAt"`
			JobURL           string    `json:"jobUrl"`
		} `json:"jobs"`
	}
	if err := c.get(ctx, c.AshbyURL+"/posting-api/job-board/"+slug, &body); err != nil {
		return nil, err
	}
	out := make([]sources.Job, 0, len(body.Jobs))
	for _, j := range body.Jobs {
		if j.IsListed != nil && !*j.IsListed {
			continue
		}
		desc := j.DescriptionPlain
		if desc == "" {
			desc = visa.PlainText(j.DescriptionHTML)
		}
		link := j.JobURL
		if link == "" {
			link = "https://jobs.ashbyhq.com/" + slug + "/" + j.ID
		}
		out = append(out, sources.Job{
			Source: ats.Ashby, ExternalID: j.ID, Publisher: "Ashby",
			Title: strings.TrimSpace(j.Title), Company: company, Location: j.Location,
			EmploymentType: j.EmploymentType,
			IsRemote:       j.IsRemote || strings.EqualFold(j.WorkplaceType, "remote"),
			Description:    desc, PostedAt: timeOrNil(j.PublishedAt),
			ApplyLink: link, ApplyOptions: option(link),
		})
	}
	return out, nil
}

// ParseBoard reads a board from a link someone pasted (a careers page or a
// posting on Greenhouse, Lever or Ashby) and returns its ATS and slug.
func ParseBoard(link string) (atsName, slug string, ok bool) {
	link = strings.TrimSpace(link)
	if !strings.Contains(link, "://") {
		link = "https://" + link
	}
	atsName = ats.Detect(link)
	if !ats.CanAutoApply(atsName) {
		return "", "", false
	}
	slug = ats.BoardSlug(link)
	return atsName, slug, slug != ""
}
