package models

import (
	"time"

	"gorm.io/datatypes"
)

// BoardOpening is one posting seen on a company's public job board
// (Greenhouse, Lever or Ashby). Boards are read in full, so a posting that
// stops appearing has closed: that tells us whether a job is still listed,
// and how long openings stay up (internal/ghost).
type BoardOpening struct {
	ID         uint   `gorm:"primaryKey"`
	ATS        string `gorm:"not null;uniqueIndex:idx_board_opening,priority:1"`
	Slug       string `gorm:"not null;uniqueIndex:idx_board_opening,priority:2"`
	ExternalID string `gorm:"not null;uniqueIndex:idx_board_opening,priority:3"`
	Title      string `gorm:"not null;default:''"`
	// PostedAt is the board's own publish date, when it gives one.
	PostedAt  *time.Time
	FirstSeen time.Time  `gorm:"not null"`
	LastSeen  time.Time  `gorm:"not null"`
	ClosedAt  *time.Time `gorm:"index"`
}

// BoardCheck is when a board was last read in full.
type BoardCheck struct {
	ID        uint      `gorm:"primaryKey"`
	ATS       string    `gorm:"not null;uniqueIndex:idx_board_check,priority:1"`
	Slug      string    `gorm:"not null;uniqueIndex:idx_board_check,priority:2"`
	CheckedAt time.Time `gorm:"not null"`
	OK        bool      `gorm:"not null;default:false"`
}

// Freshness levels, from best to worst.
const (
	FreshOK      = "ok"
	FreshCaution = "caution"
	FreshGhost   = "likely_ghost"
	FreshClosed  = "closed"
)

// Freshness is how likely a job is to still be a real, open opening, with
// the signals behind it (internal/ghost). Filled in by handlers.
type Freshness struct {
	Level   string        `json:"level"`
	Signals []FreshSignal `json:"signals"`
	// DaysOpen: days since the job was posted, when we know.
	DaysOpen *int `json:"days_open,omitempty"`
	// Listed: whether the company's board listed it at CheckedAt (nil when
	// the job isn't on a board we can read).
	Listed    *bool      `json:"listed,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Forecast  *Forecast  `json:"forecast,omitempty"`
}

// FreshSignal is one reason behind a Freshness level. Good signals make a
// job look more real.
type FreshSignal struct {
	Code string `json:"code"`
	Text string `json:"text"`
	Good bool   `json:"good"`
}

// Forecast is how long similar openings stayed up on the boards we read.
type Forecast struct {
	// MedianDays openings stayed listed, over Closed openings we saw close.
	MedianDays int `json:"median_days"`
	Closed     int `json:"closed"`
	// Scope: "company" (this employer's board) or "all" (every board we read).
	Scope string `json:"scope"`
	// DaysLeft until this one reaches the median (0 when past it).
	DaysLeft *int `json:"days_left,omitempty"`
	Soon     bool `json:"soon"`
}

// ReplyStats is how often an employer answered applications, from what
// Hunt HQ users recorded (internal/replies). Filled in by handlers.
type ReplyStats struct {
	Company string `json:"company"`
	// Applications counted: ones with an outcome, or sent long enough ago
	// that a reply would have come.
	Applications int `json:"applications"`
	Replies      int `json:"replies"`
	Interviews   int `json:"interviews"`
	// MedianDays from applying to the first answer, when known.
	MedianDays *int `json:"median_days,omitempty"`
	// Enough is false while too few applications from too few people are
	// counted to show the numbers (they're then zero).
	Enough bool `json:"enough"`
	// Mine: the user's own applications to this employer.
	Mine *MyReplies `json:"mine,omitempty"`
}

// MyReplies is one user's own record with an employer.
type MyReplies struct {
	Applications int `json:"applications"`
	Replies      int `json:"replies"`
}

// Offer statuses (the negotiation plan) and results.
const (
	OfferWriting = "writing"
	OfferReady   = "ready"
	OfferFailed  = "failed"

	OfferAccepted    = "accepted"
	OfferDeclined    = "declined"
	OfferNegotiating = "negotiating"
)

// Offer is a job offer the user received, and the AI's negotiation plan
// for it (internal/offer). One per job.
type Offer struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"not null;index" json:"-"`
	JobID     uint      `gorm:"not null;uniqueIndex" json:"job_id"`
	Job       *Job      `gorm:"constraint:OnDelete:CASCADE" json:"-"`

	// Money is yearly, in Currency.
	Currency    string  `gorm:"not null;default:''" json:"currency"`
	Base        float64 `gorm:"not null;default:0" json:"base"`
	Bonus       float64 `gorm:"not null;default:0" json:"bonus"`
	SignOn      float64 `gorm:"not null;default:0" json:"sign_on"`
	Equity      string  `gorm:"not null;default:''" json:"equity"`
	EquityValue float64 `gorm:"not null;default:0" json:"equity_value"`
	Location    string  `gorm:"not null;default:''" json:"location"`
	StartDate   string  `gorm:"not null;default:''" json:"start_date"`
	Deadline    string  `gorm:"not null;default:''" json:"deadline"`
	OtherOffers string  `gorm:"not null;default:''" json:"other_offers"`
	Notes       string  `gorm:"not null;default:''" json:"notes"`
	// Priorities are what matters most to the user (base, remote, ...).
	Priorities datatypes.JSONSlice[string] `gorm:"type:jsonb;not null;default:'[]'" json:"priorities"`

	Status string                        `gorm:"not null;default:''" json:"status"`
	Error  string                        `gorm:"not null;default:''" json:"error,omitempty"`
	Plan   datatypes.JSONType[OfferPlan] `gorm:"not null;default:'{}'" json:"plan"`
	PlanAt *time.Time                    `json:"plan_at,omitempty"`

	// Result is how it ended; FinalBase the base they settled on.
	Result    string  `gorm:"not null;default:''" json:"result"`
	FinalBase float64 `gorm:"not null;default:0" json:"final_base"`
}

// OfferPlan is the AI's negotiation plan.
type OfferPlan struct {
	Summary       string     `json:"summary"`
	Asks          []OfferAsk `json:"asks"`
	TalkingPoints []string   `json:"talking_points"`
	Email         string     `json:"email"`
	CallScript    []string   `json:"call_script"`
	Questions     []string   `json:"questions"`
	Avoid         []string   `json:"avoid"`
}

// OfferAsk is one thing to ask for, and why.
type OfferAsk struct {
	Item string `json:"item"`
	Ask  string `json:"ask"`
	Why  string `json:"why"`
}

// Benchmark is a pay range to compare an offer with (internal/offer).
type Benchmark struct {
	Label  string  `json:"label"`
	Source string  `json:"source"`
	Low    float64 `json:"low"`
	Mid    float64 `json:"mid"`
	High   float64 `json:"high"`
}
