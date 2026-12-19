// Package interview builds interview preparation for a job with Claude:
// likely questions, practice stories taken only from the resume, and
// questions to ask.
package interview

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/claude"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume/pick"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/dsaxena-py/hunt_hq_backend/internal/usage"
)

var (
	ErrNoAI = errors.New("interview prep needs ANTHROPIC_API_KEY on the server")
	ErrBusy = errors.New("this interview prep is already being written")
)

// Entry is one resume entry a story can come from.
type Entry struct {
	ID    string // E0, E1 for experience, P0 for projects
	Label string // e.g. "Engineer at Acme"
	Text  string
}

// Input is what the pack is written from.
type Input struct {
	Title, Company, JobText string
	Skills                  []string
	Entries                 []Entry // empty without a read resume
}

// AI writes the pack.
type AI interface {
	Prep(ctx context.Context, in Input) (*models.InterviewPack, error)
}

type Service struct {
	DB *gorm.DB
	AI AI

	mu      sync.Mutex
	running map[string]bool
}

func (s *Service) Enabled() bool { return s.AI != nil }

func key(userID, jobID uint) string { return fmt.Sprintf("%d:%d", userID, jobID) }

// Running reports whether the pack for this job is being written.
func (s *Service) Running(userID, jobID uint) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[key(userID, jobID)]
}

// Start writes (or rewrites) the pack for a job in the background.
func (s *Service) Start(ctx context.Context, userID, jobID uint) (*models.InterviewPrep, error) {
	if s.AI == nil {
		return nil, ErrNoAI
	}
	db := s.DB.WithContext(ctx)
	var job models.Job
	if err := db.Where("user_id = ?", userID).First(&job, jobID).Error; err != nil {
		return nil, err
	}
	r, err := pick.ForJob(ctx, s.DB, userID, jobID)
	if err != nil && !errors.Is(err, pick.ErrNone) {
		return nil, err
	}
	in := Input{Title: job.Title, Company: job.Company, JobText: jobText(job)}
	hasResume := r != nil && r.ParseStatus == models.ResumeParsed
	if hasResume {
		doc := r.Parsed.Data()
		in.Skills, in.Entries = doc.Skills, Entries(doc)
	}
	k := key(userID, jobID)
	s.mu.Lock()
	if s.running == nil {
		s.running = map[string]bool{}
	}
	if s.running[k] {
		s.mu.Unlock()
		return nil, ErrBusy
	}
	s.running[k] = true
	s.mu.Unlock()

	prep := models.InterviewPrep{UserID: userID, JobID: jobID, Status: models.PrepPreparing, UsedResume: len(in.Entries) > 0}
	err = db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "job_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"updated_at", "status", "error", "used_resume"}),
	}).Create(&prep).Error
	if err != nil {
		s.release(k)
		return nil, err
	}
	go func() {
		defer s.release(k)
		ctx, cancel := context.WithTimeout(usage.For(context.Background(), userID, usage.InterviewPrep), 10*time.Minute)
		defer cancel()
		pack, err := s.AI.Prep(ctx, in)
		update := map[string]any{"status": models.PrepReady, "error": ""}
		if err != nil {
			log.Printf("interview prep (user %d, job %d): %v", userID, jobID, err)
			msg := "Couldn't write the interview prep. Try again."
			if errors.Is(err, claude.ErrRefused) {
				msg = "Claude declined to write prep for this posting."
			}
			update = map[string]any{"status": models.PrepFailed, "error": msg}
		} else {
			update["pack"] = datatypes.NewJSONType(Sanitize(*pack, in.Entries))
		}
		if err := s.DB.WithContext(ctx).Model(&models.InterviewPrep{}).
			Where("user_id = ? AND job_id = ?", userID, jobID).Updates(update).Error; err != nil {
			log.Printf("interview prep (user %d, job %d): save: %v", userID, jobID, err)
		}
	}()
	return &prep, nil
}

func (s *Service) release(k string) {
	s.mu.Lock()
	delete(s.running, k)
	s.mu.Unlock()
}

// Entries lists the resume's roles and projects with IDs stories can cite.
func Entries(d models.ResumeDoc) []Entry {
	var out []Entry
	for i, r := range d.Experience {
		label := strings.TrimSpace(r.Title)
		if r.Company != "" {
			label = strings.TrimSpace(label + " at " + r.Company)
		}
		dates := strings.Trim(r.Start+" - "+r.End, " -")
		out = append(out, Entry{ID: fmt.Sprintf("E%d", i), Label: label,
			Text: label + " (" + dates + ")\n- " + strings.Join(r.Bullets, "\n- ")})
	}
	for i, p := range d.Projects {
		out = append(out, Entry{ID: fmt.Sprintf("P%d", i), Label: p.Name + " (project)",
			Text: "Project: " + p.Name + "\n- " + strings.Join(p.Bullets, "\n- ")})
	}
	return out
}

func jobText(j models.Job) string {
	var b strings.Builder
	b.WriteString(visa.PlainText(j.Description))
	for k, v := range j.Highlights {
		if items, ok := v.([]any); ok && len(items) > 0 {
			fmt.Fprintf(&b, "\n\n%s:\n", k)
			for _, it := range items {
				fmt.Fprintf(&b, "- %v\n", it)
			}
		}
	}
	s := b.String()
	if len(s) > 30000 {
		s = s[:30000] + "\n[shortened]"
	}
	return s
}

var categories = map[string]bool{"behavioral": true, "technical": true, "role": true, "motivation": true}

func limit[T any](s []T, n int) []T {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// Sanitize drops stories that don't cite a real resume entry, fixes the
// question-to-story links, and caps list lengths.
func Sanitize(p models.InterviewPack, entries []Entry) models.InterviewPack {
	labels := map[string]string{}
	for _, e := range entries {
		labels[e.ID] = e.Label
	}
	newIndex := map[int]int{}
	var stories []models.PrepStory
	for i, st := range p.Stories {
		label, ok := labels[strings.TrimSpace(st.Source)]
		if !ok || len(stories) >= 6 {
			continue
		}
		st.Source = label
		st.Gaps = limit(nonNil(st.Gaps), 4)
		newIndex[i] = len(stories)
		stories = append(stories, st)
	}
	p.Stories = stories
	var qs []models.PrepQuestion
	for _, q := range p.Questions {
		if strings.TrimSpace(q.Question) == "" {
			continue
		}
		if !categories[q.Category] {
			q.Category = "role"
		}
		refs := []int{}
		for _, i := range q.Stories {
			if j, ok := newIndex[i]; ok {
				refs = append(refs, j)
			}
		}
		q.Stories = refs
		qs = append(qs, q)
	}
	p.Questions = limit(nonNil(qs), 16)
	p.Stories = nonNil(p.Stories)
	p.RoleFocus = limit(nonNil(p.RoleFocus), 6)
	p.QuestionsToAsk = limit(nonNil(p.QuestionsToAsk), 6)
	p.Checklist = limit(nonNil(p.Checklist), 6)
	return p
}

// nonNil keeps empty lists as [] in JSON.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// ClaudeAI writes packs with the Claude API.
type ClaudeAI struct{ Client *claude.Client }

const prompt = `You help a job seeker prepare for an interview for one job. You get the job posting and, when available, their resume split into entries with IDs (E0, E1, ... for roles; P0, ... for projects).

Write:
- company_brief: 2-4 sentences on the company, team and product as the posting describes them. Use only what the posting says; if it says little, say that. Never add facts from outside the posting.
- role_focus: 3-6 things the interviewers will most likely assess, drawn from the posting.
- questions: 10-14 likely interview questions, mixing behavioral, technical (about the skills this posting asks for), role (about doing this job) and motivation (why this role and company). For each, "why" says in one sentence why they'd ask it, and "tips" gives 1-3 sentences on what a strong answer covers, pointing at this person's own experience where the resume supports it. "stories" lists the indexes (0-based, into your stories list) of stories that fit the question; it can be empty.
- stories: 3-6 practice stories in the STAR format, built only from the resume. "source" is the ID of the single resume entry the story comes from. Situation, task, action and result restate facts from that entry only: never invent numbers, names, tools, team sizes or outcomes. Where a strong answer needs a detail the resume doesn't give, leave it out and add a short question to "gaps" (for example "How much faster did deploys get?"). Write each part in the first person, as the candidate would say it, in 1-2 sentences.
- questions_to_ask: 4-6 thoughtful questions for the interviewers, specific to this posting.
- checklist: 4-6 concrete things to do before the interview.

Without a resume, return no stories and keep the tips general. Be specific to this posting; avoid generic advice.`

var (
	str     = claude.String()
	strList = claude.Array(claude.String())
	schema  = claude.Object(map[string]any{
		"company_brief": str,
		"role_focus":    strList,
		"questions": claude.Array(claude.Object(map[string]any{
			"category": claude.String("behavioral", "technical", "role", "motivation"),
			"question": str, "why": str, "tips": str,
			"stories": claude.Array(claude.Integer()),
		})),
		"stories": claude.Array(claude.Object(map[string]any{
			"title": str, "source": str, "situation": str, "task": str, "action": str, "result": str, "gaps": strList,
		})),
		"questions_to_ask": strList,
		"checklist":        strList,
	})
)

func (a ClaudeAI) Prep(ctx context.Context, in Input) (*models.InterviewPack, error) {
	var resume strings.Builder
	if len(in.Entries) == 0 {
		resume.WriteString("(no resume)")
	} else {
		if len(in.Skills) > 0 {
			resume.WriteString("Skills: " + strings.Join(in.Skills, ", ") + "\n\n")
		}
		for _, e := range in.Entries {
			fmt.Fprintf(&resume, "[%s] %s\n\n", e.ID, e.Text)
		}
	}
	blocks := []claude.Block{
		claude.Text("<resume>\n" + resume.String() + "</resume>"),
		claude.Text(fmt.Sprintf("<job>\nTitle: %s\nCompany: %s\n\n%s\n</job>\n\nWrite the interview prep for this job.",
			in.Title, in.Company, in.JobText)),
	}
	var out models.InterviewPack
	if err := a.Client.JSON(ctx, prompt, blocks, schema, 16000, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
