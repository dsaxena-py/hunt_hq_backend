package apply

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/usage"
)

// DefaultModel is the Claude model that writes answers and cover letters.
const DefaultModel = "claude-opus-5-5"

// WriteInput is everything Claude sees for one application.
type WriteInput struct {
	Applicant  Applicant
	ResumePDF  []byte // set for PDF resumes
	ResumeText string // set for DOCX resumes
	JobTitle   string
	Company    string
	JobText    string // job description, plain text
	Questions  []models.Answer
	// WantCoverLetter asks for a cover letter. Off when the form is known
	// to have no place for one, which saves the tokens.
	WantCoverLetter bool
}

// WrittenAnswer is Claude's answer to one question.
type WrittenAnswer struct {
	ID        string `json:"id"`
	Value     string `json:"value"`
	Confident bool   `json:"confident"`
	Note      string `json:"note"`
}

// WriteOutput is what Claude wrote.
type WriteOutput struct {
	CoverLetter string          `json:"cover_letter"`
	Answers     []WrittenAnswer `json:"answers"`
}

// Writer writes cover letters and answers to custom questions.
type Writer interface {
	Write(ctx context.Context, in WriteInput) (*WriteOutput, error)
}

// ClaudeWriter is a Writer backed by the Claude API.
type ClaudeWriter struct {
	client anthropic.Client
	Model  string
	// Usage records each call's cost (nil records nothing).
	Usage *usage.Recorder
}

// NewClaudeWriter builds a writer. An empty apiKey uses the SDK's default
// credential lookup (ANTHROPIC_API_KEY or `ant auth login`).
func NewClaudeWriter(apiKey, model string) *ClaudeWriter {
	var opts []option.RequestOption
	if apiKey != "" {
		opts = append(opts, option.WithAPIKey(apiKey))
	}
	if model == "" {
		model = DefaultModel
	}
	return &ClaudeWriter{client: anthropic.NewClient(opts...), Model: model}
}

const systemPrompt = `You help one job seeker fill in job applications. You are given their resume, their profile, a job posting and the questions on the application form.

Write in the applicant's voice, first person, plain and specific. Use only facts found in the resume or profile. Never invent employers, titles, dates, degrees, numbers, skills or achievements. If a question needs a fact you don't have (a reference, a start date, a salary figure the profile doesn't give, a yes/no that the resume doesn't settle), leave the value empty, set confident to false, and say in the note what the applicant needs to provide. The applicant reviews every answer before anything is sent, so an honest gap is far better than a guess.

For questions with options, the value must be exactly one of the listed options (for multi-select, one or more options separated by a newline). Keep short-answer replies to a few sentences unless the question asks for more.

The cover letter: 3 to 4 short paragraphs, under 300 words, addressed to the hiring team, tied to this role's actual requirements and the applicant's real experience. No placeholders like [Company] or [Your Name]; end with the applicant's name. If the resume gives too little to write one honestly, return an empty string.`

var outputSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"cover_letter": map[string]any{"type": "string"},
		"answers": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":        map[string]any{"type": "string"},
					"value":     map[string]any{"type": "string"},
					"confident": map[string]any{"type": "boolean"},
					"note":      map[string]any{"type": "string"},
				},
				"required":             []string{"id", "value", "confident", "note"},
				"additionalProperties": false,
			},
		},
	},
	"required":             []string{"cover_letter", "answers"},
	"additionalProperties": false,
}

// ErrRefused means Claude declined the request.
var ErrRefused = errors.New("claude declined to write this application")

// request builds the message for one application. Write and SubmitBatch
// send the same thing.
func (w *ClaudeWriter) request(in WriteInput) ([]anthropic.BetaTextBlockParam, []anthropic.BetaMessageParam, anthropic.BetaOutputConfigParam) {
	var blocks []anthropic.BetaContentBlockParamUnion
	if len(in.ResumePDF) > 0 {
		blocks = append(blocks, anthropic.NewBetaDocumentBlock(anthropic.BetaBase64PDFSourceParam{
			Data: base64.StdEncoding.EncodeToString(in.ResumePDF),
		}))
	}
	// The resume and profile are the same for every job, so they sit before
	// the cache breakpoint; a morning's batch reads them from the cache.
	blocks = append(blocks, anthropic.BetaContentBlockParamUnion{OfText: &anthropic.BetaTextBlockParam{
		Text:         applicantText(in),
		CacheControl: anthropic.NewBetaCacheControlEphemeralParam(),
	}})
	blocks = append(blocks, anthropic.NewBetaTextBlock(jobText(in)))
	return []anthropic.BetaTextBlockParam{{Text: systemPrompt}},
		[]anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(blocks...)},
		anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffortMedium,
			Format: anthropic.BetaJSONOutputFormatParam{Schema: outputSchema},
		}
}

const writerMaxTokens = 16000

// If a safety classifier declines, the API retries on a fallback model.
var writerBetas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}

func (w *ClaudeWriter) Write(ctx context.Context, in WriteInput) (*WriteOutput, error) {
	system, msgs, oc := w.request(in)
	resp, err := w.client.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
		Model:        w.Model,
		MaxTokens:    writerMaxTokens,
		System:       system,
		Messages:     msgs,
		OutputConfig: oc,
		Fallbacks:    anthropic.BetaFallbacksParamOfDefault(),
		Betas:        writerBetas,
	})
	if err != nil {
		return nil, apiError(err)
	}
	w.Usage.Record(ctx, string(resp.Model), resp.Usage, false)
	return decode(resp)
}

func apiError(err error) error {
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

func decode(resp *anthropic.BetaMessage) (*WriteOutput, error) {
	switch resp.StopReason {
	case anthropic.BetaStopReasonRefusal:
		return nil, ErrRefused
	case anthropic.BetaStopReasonMaxTokens:
		return nil, fmt.Errorf("claude: answer was cut off")
	}
	var text strings.Builder
	for _, b := range resp.Content {
		if t, ok := b.AsAny().(anthropic.BetaTextBlock); ok {
			text.WriteString(t.Text)
		}
	}
	var out WriteOutput
	if err := json.Unmarshal([]byte(text.String()), &out); err != nil {
		return nil, fmt.Errorf("claude: unreadable answer: %w", err)
	}
	return &out, nil
}

// BatchItem is one application in a batch; ID must be unique in the batch
// and match ^[a-zA-Z0-9_-]{1,64}$.
type BatchItem struct {
	ID string
	In WriteInput
}

// BatchResult is Claude's answer for one BatchItem, or why there is none.
type BatchResult struct {
	Out *WriteOutput
	Err error
}

// BatchWriter writes many applications through the Message Batches API,
// which costs half as much and usually finishes within an hour.
type BatchWriter interface {
	SubmitBatch(ctx context.Context, items []BatchItem) (batchID string, err error)
	// BatchResults returns done=false while the batch is still running.
	// userOf maps an item ID to its user, for the usage records.
	BatchResults(ctx context.Context, batchID string, userOf func(itemID string) uint) (done bool, results map[string]BatchResult, err error)
}

func (w *ClaudeWriter) SubmitBatch(ctx context.Context, items []BatchItem) (string, error) {
	reqs := make([]anthropic.BetaMessageBatchNewParamsRequest, len(items))
	for i, it := range items {
		system, msgs, oc := w.request(it.In)
		reqs[i] = anthropic.BetaMessageBatchNewParamsRequest{
			CustomID: it.ID,
			Params: anthropic.BetaMessageBatchNewParamsRequestParams{
				Model:        w.Model,
				MaxTokens:    writerMaxTokens,
				System:       system,
				Messages:     msgs,
				OutputConfig: oc,
				Fallbacks:    anthropic.BetaFallbacksParamOfDefault(),
			},
		}
	}
	b, err := w.client.Beta.Messages.Batches.New(ctx, anthropic.BetaMessageBatchNewParams{Requests: reqs, Betas: writerBetas})
	if err != nil {
		return "", apiError(err)
	}
	return b.ID, nil
}

func (w *ClaudeWriter) BatchResults(ctx context.Context, batchID string, userOf func(string) uint) (bool, map[string]BatchResult, error) {
	b, err := w.client.Beta.Messages.Batches.Get(ctx, batchID, anthropic.BetaMessageBatchGetParams{Betas: writerBetas})
	if err != nil {
		return false, nil, apiError(err)
	}
	if b.ProcessingStatus != anthropic.BetaMessageBatchProcessingStatusEnded {
		return false, nil, nil
	}
	results := map[string]BatchResult{}
	stream := w.client.Beta.Messages.Batches.ResultsStreaming(ctx, batchID, anthropic.BetaMessageBatchResultsParams{Betas: writerBetas})
	defer stream.Close()
	for stream.Next() {
		r := stream.Current()
		switch r.Result.Type {
		case "succeeded":
			msg := r.Result.Message
			w.Usage.Record(usage.For(ctx, userOf(r.CustomID), usage.Application), string(msg.Model), msg.Usage, true)
			out, err := decode(&msg)
			results[r.CustomID] = BatchResult{Out: out, Err: err}
		case "errored":
			results[r.CustomID] = BatchResult{Err: fmt.Errorf("claude batch: %s", r.Result.Error.Error.Message)}
		default: // canceled, expired
			results[r.CustomID] = BatchResult{Err: fmt.Errorf("claude batch: request %s", r.Result.Type)}
		}
	}
	if err := stream.Err(); err != nil {
		return false, nil, apiError(err)
	}
	return true, results, nil
}

func applicantText(in WriteInput) string {
	a := in.Applicant
	p := a.Profile
	var b strings.Builder
	b.WriteString("<applicant_profile>\n")
	line := func(k, v string) {
		if strings.TrimSpace(v) != "" {
			fmt.Fprintf(&b, "%s: %s\n", k, v)
		}
	}
	line("Name", a.FullName())
	line("Location", a.Location())
	line("Current title", p.CurrentTitle)
	line("Current company", p.CurrentCompany)
	if p.YearsExperience != nil {
		line("Years of experience", fmt.Sprint(*p.YearsExperience))
	}
	line("Work authorization", p.WorkAuthorization)
	line("Needs visa sponsorship", yesNo(p.NeedsSponsorship))
	line("Willing to relocate", yesNo(p.WillingToRelocate))
	line("Remote preference", p.RemotePreference)
	if p.MinSalary != nil {
		line("Minimum salary", fmt.Sprintf("%d %s per year", *p.MinSalary, p.SalaryCurrency))
	}
	line("LinkedIn", p.LinkedInURL)
	line("GitHub", p.GitHubURL)
	line("Portfolio", p.PortfolioURL)
	b.WriteString("</applicant_profile>\n")
	switch {
	case in.ResumeText != "":
		fmt.Fprintf(&b, "<resume>\n%s\n</resume>\n", in.ResumeText)
	case len(in.ResumePDF) > 0:
		b.WriteString("The applicant's resume is the PDF above.\n")
	default:
		b.WriteString("The applicant has not uploaded a resume.\n")
	}
	return b.String()
}

func jobText(in WriteInput) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<job>\nTitle: %s\nCompany: %s\n\n%s\n</job>\n\n", in.JobTitle, in.Company, truncate(in.JobText, 30000))
	if len(in.Questions) == 0 {
		b.WriteString("There are no custom questions; return an empty answers list.\n")
	} else {
		b.WriteString("<questions>\n")
		for _, q := range in.Questions {
			req := "optional"
			if q.Required {
				req = "required"
			}
			fmt.Fprintf(&b, "- id: %q\n  question: %q\n  type: %s, %s\n", q.ID, q.Label, q.Type, req)
			if len(q.Options) > 0 {
				opts, _ := json.Marshal(q.Options)
				fmt.Fprintf(&b, "  options: %s\n", opts)
			}
		}
		b.WriteString("</questions>\n")
	}
	if in.WantCoverLetter {
		b.WriteString("\nWrite the cover letter and answer each question, using the ids above.")
	} else {
		b.WriteString("\nThis form has no place for a cover letter: return an empty cover_letter. Answer each question, using the ids above.")
	}
	return b.String()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n[description shortened]"
}
