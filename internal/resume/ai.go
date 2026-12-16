// Package resume reads uploaded resumes with Claude, checks them against
// jobs, and builds tailored versions from the changes the user accepts.
package resume

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/claude"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// Parsed is what Claude reads out of a resume file.
type Parsed struct {
	Doc   models.ResumeDoc   `json:"resume"`
	Facts models.ResumeFacts `json:"facts"`
}

// ReviewInput is a resume and the job it is checked against.
type ReviewInput struct {
	Doc     models.ResumeDoc
	Title   string
	Company string
	JobText string
}

// AI reads resumes and compares them with jobs.
type AI interface {
	Parse(ctx context.Context, file []byte, fileName string) (*Parsed, error)
	Review(ctx context.Context, in ReviewInput) (*models.ReviewAnalysis, error)
}

// ClaudeAI implements AI with the Claude API.
type ClaudeAI struct{ Client *claude.Client }

const parsePrompt = `You read a resume and return its contents as structured data.

Copy the text faithfully: keep every role, bullet, school, project and skill, in the original order and wording (fix only obvious extraction artifacts such as broken hyphenation or stray characters). Do not summarize, merge, improve or invent anything. Leave a field empty when the resume doesn't have it.

"skills" is the list of individual skills, tools and technologies the resume names in its skills section (split comma lists into separate items). "summary" is the resume's own summary or objective, if it has one. "headline" is the professional title at the top, if any.

"facts" are details for the person's job-application profile: split the name into first and last; the location into city, state/region and country; take LinkedIn, GitHub and portfolio links as full URLs; the current (most recent, ongoing) title and company; and years_experience as whole years of professional work, counted from the dates, as digits, or empty if the dates don't allow it.`

var (
	str       = claude.String()
	strList   = claude.Array(claude.String())
	docSchema = claude.Object(map[string]any{
		"name": str, "headline": str, "email": str, "phone": str, "location": str,
		"links": strList, "summary": str, "skills": strList, "certifications": strList,
		"experience": claude.Array(claude.Object(map[string]any{
			"title": str, "company": str, "location": str, "start": str, "end": str, "bullets": strList,
		})),
		"education": claude.Array(claude.Object(map[string]any{
			"school": str, "degree": str, "field": str, "start": str, "end": str, "details": strList,
		})),
		"projects": claude.Array(claude.Object(map[string]any{"name": str, "link": str, "bullets": strList})),
	})
	parseSchema = claude.Object(map[string]any{
		"resume": docSchema,
		"facts": claude.Object(map[string]any{
			"first_name": str, "last_name": str, "phone": str, "city": str, "state": str, "country": str,
			"linkedin_url": str, "github_url": str, "portfolio_url": str,
			"current_title": str, "current_company": str, "years_experience": str,
		}),
	})
)

func (a ClaudeAI) Parse(ctx context.Context, file []byte, fileName string) (*Parsed, error) {
	blocks, err := claude.ResumeBlocks(file, fileName)
	if err != nil {
		return nil, err
	}
	blocks = append(blocks, claude.Text("Read this resume into the structured format."))
	var out Parsed
	if err := a.Client.JSON(ctx, parsePrompt, blocks, parseSchema, 16000, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

const reviewPrompt = `You help a job seeker tailor their resume to one job posting, honestly.

You get the resume as JSON (experience entries and their bullets are numbered) and the job posting. Compare them and return:

- score: 0-100, how well the resume as written fits this job's requirements. verdict: one plain sentence explaining the score.
- matched: skills and requirements from the posting that the resume clearly shows (short labels).
- missing: skills, tools or qualifications the posting asks for that the resume does not show. For each: the skill as a short label, evidence (a short exact quote from the posting, under 20 words), and importance: "required" if the posting presents it as a requirement, otherwise "preferred". Most important first, at most 12. The user will tick only the ones they really have, so list real gaps; don't pad.
- skill_ranks: every skill in the resume's skills list, in the resume's order, spelled exactly as in the resume. relevance: "high" if the posting asks for it or a close equivalent, "medium" if it is useful for this kind of role, "low" if it doesn't matter for this job. reason: under 12 words. A resume lists at most 25 skills, so the user uses this to choose which skills to keep.
- bullet_edits: up to 8 rewrites of existing bullets that would make real, relevant experience easier to see for this job, e.g. using the posting's terms for the same thing, or leading with the part that matters here. experience and bullet are the numbers shown in the resume JSON; original is that bullet copied exactly. A rewrite must keep every fact of the original and add none: no new tools, numbers, scope, results or responsibilities that the original doesn't state. If a bullet can't be improved honestly, leave it out. reason: one short sentence.
- summary_suggested: a 2-3 sentence professional summary aimed at this role, using only facts in the resume (empty if the resume gives too little). summary_reason: one short sentence.
- tips: up to 4 short, specific suggestions the user could act on themselves (for example, "If you've used Kubernetes at work, add a bullet showing it"). Never suggest claiming anything untrue.

Never invent experience, employers, dates, degrees, numbers or skills.`

var reviewSchema = claude.Object(map[string]any{
	"score": claude.Integer(), "verdict": str, "matched": strList,
	"missing": claude.Array(claude.Object(map[string]any{
		"skill": str, "evidence": str, "importance": claude.String("required", "preferred"),
	})),
	"skill_ranks": claude.Array(claude.Object(map[string]any{
		"skill": str, "relevance": claude.String("high", "medium", "low"), "reason": str,
	})),
	"bullet_edits": claude.Array(claude.Object(map[string]any{
		"experience": claude.Integer(), "bullet": claude.Integer(), "original": str, "suggested": str, "reason": str,
	})),
	"summary_suggested": str, "summary_reason": str, "tips": strList,
})

func (a ClaudeAI) Review(ctx context.Context, in ReviewInput) (*models.ReviewAnalysis, error) {
	blocks := []claude.Block{
		claude.CachedText("<resume>\n" + numberedResume(in.Doc) + "\n</resume>"),
		claude.Text(fmt.Sprintf("<job>\nTitle: %s\nCompany: %s\n\n%s\n</job>\n\nCompare the resume with this job.",
			in.Title, in.Company, truncate(in.JobText, 30000))),
	}
	var out models.ReviewAnalysis
	if err := a.Client.JSON(ctx, reviewPrompt, blocks, reviewSchema, 16000, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// numberedResume renders the resume as JSON with experience entries and
// bullets keyed by their index, so edits can point at them.
func numberedResume(d models.ResumeDoc) string {
	type role struct {
		Number  int            `json:"experience"`
		Title   string         `json:"title"`
		Company string         `json:"company"`
		Dates   string         `json:"dates"`
		Bullets map[int]string `json:"bullets"`
	}
	roles := make([]role, len(d.Experience))
	for i, r := range d.Experience {
		bs := map[int]string{}
		for j, b := range r.Bullets {
			bs[j] = b
		}
		roles[i] = role{Number: i, Title: r.Title, Company: r.Company, Dates: strings.Trim(r.Start+" - "+r.End, " -"), Bullets: bs}
	}
	v := map[string]any{
		"headline": d.Headline, "summary": d.Summary, "skills": d.Skills, "experience": roles,
		"education": d.Education, "projects": d.Projects, "certifications": d.Certifications,
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n[description shortened]"
}
