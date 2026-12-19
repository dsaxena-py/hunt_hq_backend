// Package claude makes structured (JSON) requests to the Claude API.
package claude

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/dsaxena-py/hunt_hq_backend/internal/docx"
	"github.com/dsaxena-py/hunt_hq_backend/internal/usage"
)

// DefaultModel is used when no model is configured.
const DefaultModel = "claude-opus-5-5"

// ErrRefused means Claude declined the request.
var ErrRefused = errors.New("claude declined this request")

type Client struct {
	api   anthropic.Client
	Model string
	// Usage records each call's cost (nil records nothing).
	Usage *usage.Recorder
}

// New builds a client. An empty apiKey uses the SDK's default credential
// lookup (ANTHROPIC_API_KEY or `ant auth login`). Extra options (such as a
// base URL for tests) are passed to the SDK.
func New(apiKey, model string, opts ...option.RequestOption) *Client {
	if apiKey != "" {
		opts = append([]option.RequestOption{option.WithAPIKey(apiKey)}, opts...)
	}
	if model == "" {
		model = DefaultModel
	}
	return &Client{api: anthropic.NewClient(opts...), Model: model}
}

// Block is one piece of the user message.
type Block = anthropic.BetaContentBlockParamUnion

// Text is a plain text block.
func Text(s string) Block { return anthropic.NewBetaTextBlock(s) }

// CachedText is a text block that ends a cacheable prefix.
func CachedText(s string) Block {
	return Block{OfText: &anthropic.BetaTextBlockParam{Text: s, CacheControl: anthropic.NewBetaCacheControlEphemeralParam()}}
}

// ResumeBlocks turns an uploaded resume file into message blocks: a PDF
// document block, or the text of a DOCX.
func ResumeBlocks(data []byte, fileName string) ([]Block, error) {
	if strings.HasSuffix(strings.ToLower(fileName), ".docx") {
		text, err := docx.Text(data)
		if err != nil {
			return nil, err
		}
		return []Block{Text("<resume>\n" + text + "\n</resume>")}, nil
	}
	return []Block{anthropic.NewBetaDocumentBlock(anthropic.BetaBase64PDFSourceParam{
		Data: base64.StdEncoding.EncodeToString(data),
	})}, nil
}

// JSON sends one request whose answer must match schema, and decodes it into out.
func (c *Client) JSON(ctx context.Context, system string, content []Block, schema map[string]any, maxTokens int64, out any) error {
	resp, err := c.api.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
		Model:     c.Model,
		MaxTokens: maxTokens,
		System:    []anthropic.BetaTextBlockParam{{Text: system}},
		Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(content...)},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffortMedium,
			Format: anthropic.BetaJSONOutputFormatParam{Schema: schema},
		},
		// If a safety classifier declines, the API retries on a fallback model.
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
	})
	if err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) {
			switch apiErr.StatusCode {
			case 401, 403:
				return fmt.Errorf("claude: API key rejected (check ANTHROPIC_API_KEY)")
			case 429:
				return fmt.Errorf("claude: rate limited, try again later")
			}
		}
		return fmt.Errorf("claude: %w", err)
	}
	c.Usage.Record(ctx, string(resp.Model), resp.Usage, false)
	switch resp.StopReason {
	case anthropic.BetaStopReasonRefusal:
		return ErrRefused
	case anthropic.BetaStopReasonMaxTokens:
		return fmt.Errorf("claude: answer was cut off")
	}
	var text strings.Builder
	for _, b := range resp.Content {
		if t, ok := b.AsAny().(anthropic.BetaTextBlock); ok {
			text.WriteString(t.Text)
		}
	}
	if err := json.Unmarshal([]byte(text.String()), out); err != nil {
		return fmt.Errorf("claude: unreadable answer: %w", err)
	}
	return nil
}

// Schema helpers for strict structured output: every property is required
// and no others are allowed.

// Object is a JSON schema object with the given properties.
func Object(props map[string]any) map[string]any {
	req := make([]string, 0, len(props))
	for k := range props {
		req = append(req, k)
	}
	// Sorted, so the same schema is sent every time.
	sort.Strings(req)
	return map[string]any{"type": "object", "properties": props, "required": req, "additionalProperties": false}
}

// String is a string schema, with an optional enum.
func String(enum ...string) map[string]any {
	if len(enum) > 0 {
		return map[string]any{"type": "string", "enum": enum}
	}
	return map[string]any{"type": "string"}
}

// Integer is an integer schema.
func Integer() map[string]any { return map[string]any{"type": "integer"} }

// Array is an array schema.
func Array(items map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": items}
}
