package models

import (
	"time"

	"gorm.io/datatypes"
)

// SponsorEmployer is one employer's H-1B filing history, imported from the
// Department of Labor's LCA disclosure data (cmd/import-lca).
type SponsorEmployer struct {
	ID        uint      `gorm:"primaryKey" json:"-"`
	UpdatedAt time.Time `json:"-"`
	// NameKey is the normalized employer name (visa.Key).
	NameKey string `gorm:"uniqueIndex;not null" json:"-"`
	Name    string `gorm:"not null" json:"name"`
	// FiscalYear the counts are for, as labeled at import, e.g. "FY2025".
	FiscalYear string `gorm:"not null" json:"fiscal_year"`
	// Filings is the number of certified H-1B applications (LCAs).
	Filings int `gorm:"not null" json:"filings"`
	// TopTitles are the job titles filed most often.
	TopTitles datatypes.JSONSlice[TitleCount] `gorm:"type:jsonb;not null;default:'[]'" json:"top_titles"`
}

type TitleCount struct {
	Title string `json:"title"`
	Count int    `json:"count"`
}

// WatchedCompany is a company whose Greenhouse, Lever or Ashby board is
// checked every few minutes for new openings that match the user's roles.
type WatchedCompany struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"not null;uniqueIndex:idx_watch_user_board,priority:1" json:"-"`

	Name string `gorm:"not null" json:"name"`
	ATS  string `gorm:"not null;uniqueIndex:idx_watch_user_board,priority:2" json:"ats"`
	Slug string `gorm:"not null;uniqueIndex:idx_watch_user_board,priority:3" json:"slug"`
	// Keywords is a comma-separated list of roles to match in titles; empty
	// uses the roles of the user's searches and profile.
	Keywords string `gorm:"not null;default:''" json:"keywords"`
	// Location narrows matches to titles whose location contains it
	// ("remote" also matches remote jobs). Empty matches any location.
	Location string `gorm:"not null;default:''" json:"location"`
	Enabled  bool   `gorm:"not null;default:true" json:"enabled"`

	LastCheckedAt *time.Time `json:"last_checked_at"`
	LastError     string     `gorm:"not null;default:''" json:"last_error,omitempty"`
	// Openings is how many open roles matched at the last check.
	Openings int `gorm:"not null;default:0" json:"openings"`
	// Seeded is set after the first check: openings found then are stored
	// without alerts, so only later ones count as new.
	Seeded bool `gorm:"not null;default:false" json:"-"`
}

// Alert kinds.
const (
	AlertNewJob = "new_job"
	AlertReport = "weekly_report"
)

// Alert is an in-app notification.
type Alert struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
	UserID    uint      `gorm:"not null;index" json:"-"`
	Kind      string    `gorm:"not null" json:"kind"`
	JobID     *uint     `gorm:"index" json:"job_id,omitempty"`
	Job       *Job      `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	Title     string    `gorm:"not null" json:"title"`
	Body      string    `gorm:"not null;default:''" json:"body"`
	// Link is a path in the app, e.g. /jobs/12.
	Link   string     `gorm:"not null;default:''" json:"link"`
	Logo   string     `gorm:"not null;default:''" json:"logo,omitempty"`
	ReadAt *time.Time `json:"read_at"`
}

// Interview prep statuses.
const (
	PrepPreparing = "preparing"
	PrepReady     = "ready"
	PrepFailed    = "failed"
)

// InterviewPack is the AI's interview preparation for one job.
type InterviewPack struct {
	// CompanyBrief is what the posting says about the company and team.
	CompanyBrief string `json:"company_brief"`
	// RoleFocus is what the interviewers will most likely assess.
	RoleFocus      []string       `json:"role_focus"`
	Questions      []PrepQuestion `json:"questions"`
	Stories        []PrepStory    `json:"stories"`
	QuestionsToAsk []string       `json:"questions_to_ask"`
	Checklist      []string       `json:"checklist"`
}

type PrepQuestion struct {
	// Category is behavioral, technical, role or motivation.
	Category string `json:"category"`
	Question string `json:"question"`
	Why      string `json:"why"`
	Tips     string `json:"tips"`
	// Stories are indexes into InterviewPack.Stories that fit this question.
	Stories []int `json:"stories"`
}

// PrepStory is a STAR story built only from the resume.
type PrepStory struct {
	Title string `json:"title"`
	// Source is the resume entry it comes from, e.g. "Engineer at Acme".
	Source    string `json:"source"`
	Situation string `json:"situation"`
	Task      string `json:"task"`
	Action    string `json:"action"`
	Result    string `json:"result"`
	// Gaps are details the user should add (numbers the resume doesn't give).
	Gaps []string `json:"gaps"`
}

// InterviewPrep is the interview preparation for one job.
type InterviewPrep struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"not null;uniqueIndex:idx_prep_user_job,priority:1" json:"-"`
	JobID     uint      `gorm:"not null;uniqueIndex:idx_prep_user_job,priority:2" json:"job_id"`
	Job       *Job      `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	Status    string    `gorm:"not null" json:"status"`
	Error     string    `gorm:"not null;default:''" json:"error,omitempty"`
	// UsedResume is false when there was no read resume, so there are no stories.
	UsedResume bool                              `gorm:"not null;default:false" json:"used_resume"`
	Pack       datatypes.JSONType[InterviewPack] `gorm:"type:jsonb;not null;default:'{}'" json:"pack"`
}

// AIUsage is one AI API call: who it was for, what it did and what it
// cost. The table keeps its name from when the calls went to Claude.
type AIUsage struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
	UserID    uint      `gorm:"index;not null" json:"-"`
	// Kind: resume_parse, resume_review, application, interview_prep, ...
	Kind  string `gorm:"index;not null" json:"kind"`
	Model string `json:"model"`
	// Batch: written through Claude's batch API (half price); old rows only.
	Batch            bool  `json:"batch"`
	InputTokens      int64 `json:"input_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	// CostMicros is the cost in millionths of a US dollar, at list prices.
	CostMicros int64 `json:"cost_micros"`
}

// TableName keeps the old table.
func (AIUsage) TableName() string { return "claude_usages" }
