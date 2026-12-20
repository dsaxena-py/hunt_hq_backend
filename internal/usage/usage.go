// Package usage records what each Claude API call cost, per user, so real
// spend can be checked against estimates (GET /api/v1/admin/claude-usage).
package usage

import (
	"context"
	"log"
	"math"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

// Kinds of Claude calls.
const (
	ResumeParse   = "resume_parse"
	ResumeReview  = "resume_review"
	Application   = "application"
	InterviewPrep = "interview_prep"
	MockInterview = "mock_interview"
	OfferPlan     = "offer_plan"
	PageRead      = "page_read"
	EssayReview   = "essay_review"
	// CourseList and CourseRead read the shared course catalog.
	CourseList = "course_list"
	CourseRead = "course_read"
)

type callKey struct{}

type call struct {
	userID uint
	kind   string
}

// For tags ctx with the user a Claude call is for and what it does.
func For(ctx context.Context, userID uint, kind string) context.Context {
	return context.WithValue(ctx, callKey{}, call{userID, kind})
}

// price is US dollars per million tokens.
type price struct{ in, out, cacheRead, cacheWrite float64 }

// List prices (December 2026). Cache writes are the 5-minute kind (1.25x
// input). Check https://claude.com/pricing when they change.
var prices = map[string]price{
	"claude-opus-5-5":   {in: 4, out: 20, cacheRead: 0.20, cacheWrite: 5},
	"claude-opus-5":     {in: 5, out: 25, cacheRead: 0.50, cacheWrite: 6.25},
	"claude-sonnet-5-5": {in: 2, out: 10, cacheRead: 0.10, cacheWrite: 2.5},
	"claude-sonnet-5":   {in: 2, out: 10, cacheRead: 0.20, cacheWrite: 2.5},
	"claude-haiku-5-5":  {in: 0.10, out: 0.50, cacheRead: 0.01, cacheWrite: 0.125},
	"claude-opus-4-8":   {in: 5, out: 25, cacheRead: 0.50, cacheWrite: 6.25},
}

// CostMicros prices a call in millionths of a dollar. Unknown models are
// priced like the default model, so the total errs high rather than low.
func CostMicros(model string, in, cacheWrite, cacheRead, out int64, batch bool) int64 {
	p, ok := prices[model]
	if !ok {
		// Responses can name a dated or suffixed model ID.
		for k, v := range prices {
			if strings.HasPrefix(model, k) {
				p, ok = v, true
				break
			}
		}
	}
	if !ok {
		p = prices["claude-opus-5-5"]
	}
	// Tokens times dollars per million tokens is micro-dollars.
	c := float64(in)*p.in + float64(out)*p.out + float64(cacheRead)*p.cacheRead + float64(cacheWrite)*p.cacheWrite
	if batch {
		c /= 2
	}
	return int64(math.Round(c))
}

// Recorder stores usage rows. A nil Recorder records nothing.
type Recorder struct{ DB *gorm.DB }

// Record stores one call's usage, tagged with For's user and kind. Calls
// without a tag are logged but not stored.
func (r *Recorder) Record(ctx context.Context, model string, u anthropic.BetaUsage, batch bool) {
	if r == nil {
		return
	}
	row := models.ClaudeUsage{
		Model: model, Batch: batch,
		InputTokens: u.InputTokens, CacheWriteTokens: u.CacheCreationInputTokens,
		CacheReadTokens: u.CacheReadInputTokens, OutputTokens: u.OutputTokens,
	}
	row.CostMicros = CostMicros(model, row.InputTokens, row.CacheWriteTokens, row.CacheReadTokens, row.OutputTokens, batch)
	c, ok := ctx.Value(callKey{}).(call)
	if !ok {
		log.Printf("claude usage without a user (%s): %d micro-dollars", model, row.CostMicros)
		return
	}
	row.UserID, row.Kind = c.userID, c.kind
	// Recorded even if the request's context has ended.
	if err := r.DB.WithContext(context.WithoutCancel(ctx)).Create(&row).Error; err != nil {
		log.Printf("record claude usage: %v", err)
	}
}
