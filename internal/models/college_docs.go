package models

import (
	"time"

	"gorm.io/datatypes"
)

// College hunt documents: essays and recommendation letters.

// Essay kinds.
const (
	EssaySOP               = "sop"                // statement of purpose
	EssayPersonalStatement = "personal_statement" // UCAS, US undergraduate
	EssayMotivationLetter  = "motivation_letter"  // German Motivationsschreiben
	EssaySupplemental      = "essay"              // a university's own question
)

// EssayKinds lists every kind, in the order the app shows them.
var EssayKinds = []string{EssaySOP, EssayPersonalStatement, EssayMotivationLetter, EssaySupplemental}

// Essay work statuses (review and draft).
const (
	EssayWorking = "working"
	EssayReady   = "ready"
	EssayFailed  = "failed"
)

// CollegeEssay is a document the student writes for applications.
type CollegeEssay struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"not null;index" json:"-"`
	// ProgramID: the program it's for, if any (cleared when the program is removed).
	ProgramID *uint  `gorm:"index" json:"program_id"`
	Kind      string `gorm:"not null" json:"kind"`
	Title     string `gorm:"not null;default:''" json:"title"`
	// Language: en or de (a German motivation letter can be in German).
	Language string `gorm:"not null;default:'en'" json:"language"`
	// Prompt: the university's question or instructions, as the student pasted them.
	Prompt    string `gorm:"type:text;not null;default:''" json:"prompt"`
	WordLimit int    `gorm:"not null;default:0" json:"word_limit"`
	Text      string `gorm:"type:text;not null;default:''" json:"text"`
	// Facts are the student's own points a draft may use, and nothing else.
	Facts datatypes.JSONSlice[EssayFact] `gorm:"type:jsonb;not null;default:'[]'" json:"facts"`

	ReviewStatus string                          `gorm:"not null;default:''" json:"review_status"`
	ReviewError  string                          `gorm:"not null;default:''" json:"review_error"`
	ReviewedAt   *time.Time                      `json:"reviewed_at"`
	Review       datatypes.JSONType[EssayReview] `gorm:"type:jsonb;not null;default:'{}'" json:"review"`
	// ReviewedHash identifies the text the review is about.
	ReviewedHash string `gorm:"not null;default:''" json:"-"`
	// ReviewStale: the text changed since the review (set by the handler).
	ReviewStale bool `gorm:"-" json:"review_stale"`

	DraftStatus string                         `gorm:"not null;default:''" json:"draft_status"`
	DraftError  string                         `gorm:"not null;default:''" json:"draft_error"`
	DraftedAt   *time.Time                     `json:"drafted_at"`
	Draft       datatypes.JSONType[EssayDraft] `gorm:"type:jsonb;not null;default:'{}'" json:"draft"`
}

// EssayFact is one thing about the student, in their words. Key is F1, F2, ...
type EssayFact struct {
	Key   string `json:"key"`
	Topic string `json:"topic"` // why_program, background, project, work, achievement, goal, why_country, other
	Text  string `json:"text"`
}

// ReviewPoint is a comment on part of the essay. Quote is copied from it.
type ReviewPoint struct {
	Quote      string `json:"quote"`
	Comment    string `json:"comment"`
	Suggestion string `json:"suggestion"`
}

// ReviewCheck is one part a reader expects (status ok, weak or missing).
type ReviewCheck struct {
	Item   string `json:"item"`
	Status string `json:"status"`
	Note   string `json:"note"`
}

// EssayReview is the AI's feedback on the student's text.
type EssayReview struct {
	Summary   string        `json:"summary"`
	Strengths []ReviewPoint `json:"strengths"`
	Issues    []ReviewPoint `json:"issues"`
	Structure []ReviewCheck `json:"structure"`
	// Words: the text's word count, counted by code.
	Words int `json:"words"`
}

// DraftParagraph cites the facts it uses (F1, P2, ...).
type DraftParagraph struct {
	Text string   `json:"text"`
	Uses []string `json:"uses"`
}

// EssayDraft is a first draft written only from the student's facts.
// [Brackets] mark what the student still has to fill in.
type EssayDraft struct {
	Paragraphs []DraftParagraph `json:"paragraphs"`
	// Missing: what the draft would need that the facts don't give.
	Missing []string `json:"missing"`
	Words   int      `json:"words"`
}

// Recommender relations.
var RecommenderRelations = []string{"professor", "supervisor", "manager", "colleague", "other"}

// Recommender is someone who may write the student a letter.
type Recommender struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	UserID       uint      `gorm:"not null;index" json:"-"`
	Name         string    `gorm:"not null" json:"name"`
	Email        string    `gorm:"not null;default:''" json:"email"`
	Title        string    `gorm:"not null;default:''" json:"title"` // "Professor of Physics"
	Organization string    `gorm:"not null;default:''" json:"organization"`
	Relation     string    `gorm:"not null;default:''" json:"relation"`
	Notes        string    `gorm:"type:text;not null;default:''" json:"notes"`
	// Letters: this recommender's letters (loaded by the handler).
	Letters []LetterRequest `gorm:"foreignKey:RecommenderID;constraint:OnDelete:CASCADE" json:"letters"`
}

// Letter statuses, in order.
const (
	LetterToAsk     = "to_ask"
	LetterAsked     = "asked"
	LetterAgreed    = "agreed"
	LetterSubmitted = "submitted"
	LetterDeclined  = "declined"
)

// LetterStatuses lists every status.
var LetterStatuses = []string{LetterToAsk, LetterAsked, LetterAgreed, LetterSubmitted, LetterDeclined}

// LetterRequest is one letter: a recommender writing for a program.
type LetterRequest struct {
	ID            uint       `gorm:"primaryKey" json:"id"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	UserID        uint       `gorm:"not null;index" json:"-"`
	RecommenderID uint       `gorm:"not null;uniqueIndex:idx_letter,priority:1" json:"recommender_id"`
	ProgramID     uint       `gorm:"not null;uniqueIndex:idx_letter,priority:2;index" json:"program_id"`
	Status        string     `gorm:"not null;default:'to_ask'" json:"status"`
	StatusAt      *time.Time `json:"status_at"`
	// Due: YYYY-MM-DD or "" (the program's deadline when not set).
	Due   string `gorm:"not null;default:''" json:"due"`
	Notes string `gorm:"type:text;not null;default:''" json:"notes"`
	// For the response: the program's names and deadline.
	University string `gorm:"-" json:"university"`
	Program    string `gorm:"-" json:"program"`
	Deadline   string `gorm:"-" json:"deadline"`
}
