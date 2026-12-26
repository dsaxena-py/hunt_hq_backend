// Package usage records what each AI (DeepSeek) API call cost, per user, so
// real spend can be checked against estimates (GET /api/v1/admin/claude-usage,
// named before the switch from Claude).
package usage

import (
	"context"
	"log"
	"math"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

// Kinds of AI calls.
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

// For tags ctx with the user an AI call is for and what it does.
func For(ctx context.Context, userID uint, kind string) context.Context {
	return context.WithValue(ctx, callKey{}, call{userID, kind})
}

// Tokens is the token usage a DeepSeek response reports.
type Tokens struct {
	PromptTokens          int64 `json:"prompt_tokens"`
	PromptCacheHitTokens  int64 `json:"prompt_cache_hit_tokens"`
	PromptCacheMissTokens int64 `json:"prompt_cache_miss_tokens"`
	// CompletionTokens includes the reasoning tokens.
	CompletionTokens int64 `json:"completion_tokens"`
}

// price is US dollars per million tokens.
type price struct{ in, out, cacheRead float64 }

// DeepSeek's peak list prices (December 2026; off-peak hours cost half,
// so totals err high). Check https://api-docs.deepseek.com/quick_start/pricing
// when they change.
var prices = map[string]price{
	"deepseek-v4-pro": {in: 1.32, out: 3.96, cacheRead: 0.044},
	"deepseek-flash":  {in: 0.30, out: 1.20, cacheRead: 0.006},
}

// CostMicros prices a call in millionths of a dollar. Unknown models are
// priced like the dearest one, so the total errs high rather than low.
func CostMicros(model string, in, cacheRead, out int64) int64 {
	p, ok := prices[model]
	if !ok {
		for k, v := range prices {
			if strings.HasPrefix(model, k) {
				p, ok = v, true
				break
			}
		}
	}
	if !ok {
		p = prices["deepseek-v4-pro"]
	}
	// Tokens times dollars per million tokens is micro-dollars.
	return int64(math.Round(float64(in)*p.in + float64(out)*p.out + float64(cacheRead)*p.cacheRead))
}

// Recorder stores usage rows. A nil Recorder records nothing.
type Recorder struct{ DB *gorm.DB }

// Record stores one call's usage, tagged with For's user and kind. Calls
// without a tag are logged but not stored.
func (r *Recorder) Record(ctx context.Context, model string, t Tokens) {
	if r == nil {
		return
	}
	in := t.PromptCacheMissTokens
	if in == 0 && t.PromptCacheHitTokens == 0 {
		in = t.PromptTokens
	}
	row := models.AIUsage{Model: model, InputTokens: in, CacheReadTokens: t.PromptCacheHitTokens, OutputTokens: t.CompletionTokens}
	row.CostMicros = CostMicros(model, row.InputTokens, row.CacheReadTokens, row.OutputTokens)
	c, ok := ctx.Value(callKey{}).(call)
	if !ok {
		log.Printf("ai usage without a user (%s): %d micro-dollars", model, row.CostMicros)
		return
	}
	row.UserID, row.Kind = c.userID, c.kind
	// Recorded even if the request's context has ended.
	if err := r.DB.WithContext(context.WithoutCancel(ctx)).Create(&row).Error; err != nil {
		log.Printf("record ai usage: %v", err)
	}
}
