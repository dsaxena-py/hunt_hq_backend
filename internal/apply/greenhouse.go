package apply

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ats"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// DefaultGreenhouseBaseURL is Greenhouse's public job board API.
const DefaultGreenhouseBaseURL = "https://boards-api.greenhouse.io"

// GreenhouseRef returns the board slug and job id in a Greenhouse link, e.g.
// ("acme", "4012345") for https://boards.greenhouse.io/acme/jobs/4012345.
func GreenhouseRef(link string) (slug, id string, ok bool) {
	if ats.Detect(link) != ats.Greenhouse {
		return "", "", false
	}
	u, err := url.Parse(link)
	if err != nil {
		return "", "", false
	}
	slug = ats.BoardSlug(link)
	if t := u.Query().Get("token"); t != "" {
		id = t
	} else if t := u.Query().Get("gh_jid"); t != "" {
		id = t
	} else {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		for i := 0; i+1 < len(parts); i++ {
			if parts[i] == "jobs" {
				id = parts[i+1]
			}
		}
	}
	if slug == "" || id == "" || strings.Trim(id, "0123456789") != "" {
		return "", "", false
	}
	return slug, id, true
}

type ghValue struct {
	Label string `json:"label"`
}

type ghField struct {
	Name   string    `json:"name"`
	Type   string    `json:"type"`
	Values []ghValue `json:"values"`
}

type ghQuestion struct {
	Label       string    `json:"label"`
	Required    bool      `json:"required"`
	Description *string   `json:"description"`
	Fields      []ghField `json:"fields"`
}

type ghJob struct {
	Title      string       `json:"title"`
	Content    string       `json:"content"`
	Questions  []ghQuestion `json:"questions"`
	Location   []ghQuestion `json:"location_questions"`
	Compliance []struct {
		Questions []ghQuestion `json:"questions"`
	} `json:"compliance"`
	Demographic *struct {
		Questions []struct {
			ID       int    `json:"id"`
			Label    string `json:"label"`
			Required bool   `json:"required"`
			Type     string `json:"type"`
			Options  []struct {
				Label string `json:"label"`
			} `json:"answer_options"`
		} `json:"questions"`
	} `json:"demographic_questions"`
}

// GreenhouseForm is an application form read from Greenhouse.
type GreenhouseForm struct {
	Answers     []models.Answer
	Description string // job description as plain text
}

// FetchGreenhouse reads a job's application questions from Greenhouse's
// public board API.
func FetchGreenhouse(ctx context.Context, client *http.Client, baseURL, slug, id string) (*GreenhouseForm, error) {
	if baseURL == "" {
		baseURL = DefaultGreenhouseBaseURL
	}
	u := fmt.Sprintf("%s/v1/boards/%s/jobs/%s?questions=true", strings.TrimRight(baseURL, "/"), url.PathEscape(slug), url.PathEscape(id))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("greenhouse: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("greenhouse: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("greenhouse: job %s/%s not found (it may have closed)", slug, id)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("greenhouse: status %d", resp.StatusCode)
	}
	return ParseGreenhouse(body)
}

// ParseGreenhouse turns a Greenhouse job response into form answers.
func ParseGreenhouse(body []byte) (*GreenhouseForm, error) {
	var j ghJob
	if err := json.Unmarshal(body, &j); err != nil {
		return nil, fmt.Errorf("greenhouse: decode: %w", err)
	}
	var out []models.Answer
	add := func(q ghQuestion, sensitive bool) {
		f, ok := primaryField(q.Fields)
		if !ok {
			return
		}
		a := models.Answer{
			ID:        f.Name,
			Label:     strings.TrimSpace(q.Label),
			Required:  q.Required,
			Sensitive: sensitive,
		}
		switch f.Type {
		case "input_file":
			a.Type = models.FieldFile
		case "textarea":
			a.Type = models.FieldTextarea
		case "multi_value_single_select":
			a.Type = models.FieldSelect
		case "multi_value_multi_select":
			a.Type = models.FieldMultiSelect
		default:
			a.Type = models.FieldText
		}
		for _, v := range f.Values {
			a.Options = append(a.Options, v.Label)
		}
		out = append(out, a)
	}
	for _, q := range j.Questions {
		add(q, false)
	}
	for _, q := range j.Location {
		add(q, false)
	}
	for _, c := range j.Compliance {
		for _, q := range c.Questions {
			add(q, true)
		}
	}
	if j.Demographic != nil {
		for _, q := range j.Demographic.Questions {
			a := models.Answer{
				ID: fmt.Sprintf("demographic_%d", q.ID), Label: q.Label,
				Type: models.FieldSelect, Required: q.Required, Sensitive: true,
			}
			if strings.Contains(q.Type, "multi") {
				a.Type = models.FieldMultiSelect
			}
			for _, o := range q.Options {
				a.Options = append(a.Options, o.Label)
			}
			out = append(out, a)
		}
	}
	return &GreenhouseForm{Answers: out, Description: HTMLToText(html.UnescapeString(j.Content))}, nil
}

// primaryField picks the field to answer for a question. File questions
// also offer a "paste text" field, which is skipped in favour of the upload.
func primaryField(fs []ghField) (ghField, bool) {
	for _, f := range fs {
		if f.Type == "input_hidden" {
			continue
		}
		return f, true
	}
	return ghField{}, false
}
