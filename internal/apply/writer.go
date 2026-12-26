package apply

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/ai"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// WriteInput is everything the AI sees for one application.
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

// WrittenAnswer is the AI's answer to one question.
type WrittenAnswer struct {
	ID        string `json:"id"`
	Value     string `json:"value"`
	Confident bool   `json:"confident"`
	Note      string `json:"note"`
}

// WriteOutput is what the AI wrote.
type WriteOutput struct {
	CoverLetter string          `json:"cover_letter"`
	Answers     []WrittenAnswer `json:"answers"`
}

// Writer writes cover letters and answers to custom questions.
type Writer interface {
	Write(ctx context.Context, in WriteInput) (*WriteOutput, error)
}

// AIWriter is a Writer backed by the DeepSeek API.
type AIWriter struct{ Client *ai.Client }

// ErrRefused means the AI declined the request.
var ErrRefused = ai.ErrRefused

const writerMaxTokens = 16000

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

func (w *AIWriter) Write(ctx context.Context, in WriteInput) (*WriteOutput, error) {
	if len(in.ResumePDF) > 0 && in.ResumeText == "" {
		text, err := ai.PDFText(in.ResumePDF)
		if err != nil {
			return nil, err
		}
		in.ResumeText = text
	}
	// The applicant's part comes first: it's the same for every job, so
	// DeepSeek serves it from its cache on the next application.
	var out WriteOutput
	err := w.Client.JSON(ctx, systemPrompt, []ai.Block{ai.CachedText(applicantText(in)), ai.Text(jobText(in))}, outputSchema, writerMaxTokens, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// BatchItem is one application in a batch; ID must be unique in the batch
// and match ^[a-zA-Z0-9_-]{1,64}$.
type BatchItem struct {
	ID string
	In WriteInput
}

// BatchResult is the AI's answer for one BatchItem, or why there is none.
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
