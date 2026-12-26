// Package ai makes structured (JSON) requests to the DeepSeek API (its
// OpenAI-format chat completions, https://api-docs.deepseek.com/).
//
// DeepSeek's JSON Output guarantees valid JSON but not a schema, so the
// schema goes in the system prompt and every answer is checked against it
// (Validate); an answer that doesn't match is asked for once more.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/docx"
	"github.com/dsaxena-py/hunt_hq_backend/internal/usage"
)

// DefaultModel is used when no model is configured.
const DefaultModel = "deepseek-v4-pro"

// DefaultBaseURL is DeepSeek's API.
const DefaultBaseURL = "https://api.deepseek.com"

// ErrRefused means the model's content filter declined the request.
var ErrRefused = errors.New("the AI declined this request")

// Client calls the DeepSeek chat completions API.
type Client struct {
	APIKey  string
	Model   string
	BaseURL string
	HTTP    *http.Client
	// Usage records each call's cost (nil records nothing).
	Usage *usage.Recorder
	// Retries are attempts after a failed one (rate limits, overloads,
	// answers that don't match the schema).
	Retries int
	// wait is the pause before a retry (tests shorten it).
	wait time.Duration
}

// New builds a client. An empty model or base URL uses the defaults.
func New(apiKey, model, baseURL string) *Client {
	if model == "" {
		model = DefaultModel
	}
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{APIKey: apiKey, Model: model, BaseURL: strings.TrimRight(baseURL, "/"),
		HTTP: &http.Client{Timeout: 10 * time.Minute}, Retries: 2, wait: 3 * time.Second}
}

// Block is one piece of the user message.
type Block struct{ text string }

// Text is a plain text block.
func Text(s string) Block { return Block{s} }

// CachedText is a text block that starts a reusable prefix. DeepSeek caches
// repeated prefixes by itself, so it's plain text; keep such blocks first.
func CachedText(s string) Block { return Block{s} }

// ResumeBlocks turns an uploaded resume file (PDF or DOCX) into its text.
func ResumeBlocks(data []byte, fileName string) ([]Block, error) {
	text, err := ResumeText(data, fileName)
	if err != nil {
		return nil, err
	}
	return []Block{Text("<resume>\n" + text + "\n</resume>")}, nil
}

// ResumeText is the text of a PDF or DOCX resume.
func ResumeText(data []byte, fileName string) (string, error) {
	var text string
	var err error
	if strings.HasSuffix(strings.ToLower(fileName), ".docx") {
		text, err = docx.Text(data)
	} else {
		text, err = PDFText(data)
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("the resume has no text we can read (a scanned image?); upload a PDF with selectable text or a DOCX")
	}
	return text, nil
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type request struct {
	Model           string            `json:"model"`
	Messages        []message         `json:"messages"`
	ResponseFormat  map[string]string `json:"response_format"`
	Thinking        map[string]string `json:"thinking"`
	ReasoningEffort string            `json:"reasoning_effort"`
	MaxTokens       int64             `json:"max_tokens"`
	Stream          bool              `json:"stream"`
}

type response struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage usage.Tokens `json:"usage"`
}

// apiError is an HTTP error from the API.
type apiError struct {
	Status int
	Body   string
}

func (e *apiError) Error() string {
	switch e.Status {
	case 401:
		return "ai: API key rejected (check DEEPSEEK_API_KEY)"
	case 402:
		return "ai: the DeepSeek account is out of balance"
	case 429:
		return "ai: rate limited, try again later"
	}
	return fmt.Sprintf("ai: API error %d: %s", e.Status, e.Body)
}

func (e *apiError) retryable() bool {
	return e.Status == 429 || e.Status == 500 || e.Status == 503 || e.Status == 504
}

// errRetry is an answer worth asking for again.
type errRetry struct{ err error }

func (e errRetry) Error() string { return e.err.Error() }
func (e errRetry) Unwrap() error { return e.err }

// thinkingTokens is room for the model's reasoning on top of the answer:
// in thinking mode, max_tokens counts both.
const thinkingTokens = 32000

// JSON sends one request whose answer must match schema, and decodes it into out.
func (c *Client) JSON(ctx context.Context, system string, content []Block, schema map[string]any, maxTokens int64, out any) error {
	schemaJSON, err := json.Marshal(schema)
	if err != nil {
		return fmt.Errorf("ai: schema: %w", err)
	}
	var user strings.Builder
	for i, b := range content {
		if i > 0 {
			user.WriteString("\n\n")
		}
		user.WriteString(b.text)
	}
	req := request{
		Model: c.Model,
		Messages: []message{
			{Role: "system", Content: system + "\n\nReply with one JSON object and nothing else. It must match this JSON Schema exactly: every property it lists, with the listed types and allowed values, and no other properties.\n" + string(schemaJSON)},
			{Role: "user", Content: user.String()},
		},
		ResponseFormat:  map[string]string{"type": "json_object"},
		Thinking:        map[string]string{"type": "enabled"},
		ReasoningEffort: "high",
		MaxTokens:       maxTokens + thinkingTokens,
	}
	var last error
	for attempt := 0; attempt <= c.Retries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(c.wait * time.Duration(attempt)):
			}
		}
		last = c.try(ctx, req, schema, out)
		var ae *apiError
		var re errRetry
		switch {
		case last == nil:
			return nil
		case errors.As(last, &ae) && ae.retryable(), errors.As(last, &re):
			log.Printf("ai: attempt %d: %v", attempt+1, last)
			continue
		}
		return last
	}
	return last
}

func (c *Client) try(ctx context.Context, req request, schema map[string]any, out any) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+c.APIKey)
	res, err := c.HTTP.Do(hreq)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errRetry{fmt.Errorf("ai: %w", err)}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return errRetry{fmt.Errorf("ai: reading the answer: %w", err)}
	}
	if res.StatusCode != http.StatusOK {
		return &apiError{Status: res.StatusCode, Body: clip(string(raw), 300)}
	}
	var resp response
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Choices) == 0 {
		return errRetry{fmt.Errorf("ai: unreadable response")}
	}
	model := resp.Model
	if model == "" {
		model = req.Model
	}
	c.Usage.Record(ctx, model, resp.Usage)
	ch := resp.Choices[0]
	switch ch.FinishReason {
	case "content_filter":
		return ErrRefused
	case "length":
		return fmt.Errorf("ai: answer was cut off")
	case "insufficient_system_resource", "aborted":
		return errRetry{fmt.Errorf("ai: answer interrupted (%s)", ch.FinishReason)}
	}
	text := strings.TrimSpace(ch.Message.Content)
	if text == "" {
		return errRetry{errors.New("ai: empty answer")}
	}
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		return errRetry{fmt.Errorf("ai: unreadable answer: %w", err)}
	}
	if err := Validate(schema, v); err != nil {
		return errRetry{fmt.Errorf("ai: answer doesn't match the schema: %w", err)}
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		return errRetry{fmt.Errorf("ai: unreadable answer: %w", err)}
	}
	return nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
