package models

import (
	"time"

	"gorm.io/datatypes"
)

// Application statuses.
const (
	AppPreparing   = "preparing"    // questions and answers being prepared
	AppNeedsReview = "needs_review" // some answers need the user
	AppReady       = "ready"        // every required answer is filled
	AppApproved    = "approved"     // the user approved it; waiting to be submitted
	AppSubmitting  = "submitting"   // the extension is filling in the form
	AppSubmitted   = "submitted"
	AppNeedsYou    = "needs_you" // submission blocked (CAPTCHA, unknown field); finish by hand
	AppFailed      = "failed"    // preparing failed; see Error
)

// Resume choices.
const (
	ResumeUploaded = "uploaded"
	ResumeTailored = "tailored"
)

// Where an answer came from.
const (
	AnswerProfile = "profile" // filled from the user's profile
	AnswerAI      = "ai"      // written by Claude
	AnswerUser    = "user"    // typed or edited by the user
	AnswerBank    = "bank"    // from the user's answer bank
	AnswerNone    = ""        // not filled yet
)

// Answer types.
const (
	FieldText        = "text"
	FieldTextarea    = "textarea"
	FieldSelect      = "select"
	FieldMultiSelect = "multi_select"
	FieldFile        = "file" // resume / cover letter upload, filled at submit time
)

// Answer is one question on an application form and the answer to it.
type Answer struct {
	ID          string   `json:"id"`    // the form's field name
	Label       string   `json:"label"` // the question as shown on the form
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	Options     []string `json:"options,omitempty"` // for select fields
	Value       string   `json:"value"`             // multi_select values are joined with "\n"
	Source      string   `json:"source"`
	NeedsReview bool     `json:"needs_review"`
	Sensitive   bool     `json:"sensitive,omitempty"` // EEO and similar; never guessed
	Note        string   `json:"note,omitempty"`      // why it needs review
}

// Application is a prepared job application awaiting the user's approval.
type Application struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	UserID uint `gorm:"not null;uniqueIndex:idx_app_user_job,priority:1" json:"-"`
	JobID  uint `gorm:"not null;uniqueIndex:idx_app_user_job,priority:2" json:"job_id"`
	Job    *Job `gorm:"constraint:OnDelete:CASCADE" json:"job,omitempty"`

	Status    string `gorm:"not null;index" json:"status"`
	ATS       string `gorm:"not null" json:"ats"`
	ApplyLink string `gorm:"not null" json:"apply_link"`

	Answers     datatypes.JSONSlice[Answer] `gorm:"type:jsonb" json:"answers"`
	CoverLetter string                      `json:"cover_letter"`
	// QuestionsComplete is false when the form's custom questions could not be
	// read ahead of time (Lever, Ashby); the submitter finds them on the page.
	QuestionsComplete bool   `gorm:"not null" json:"questions_complete"`
	Error             string `json:"error,omitempty"`

	// ResumeChoice is the resume the extension attaches: "uploaded", or
	// "tailored" for the one the user tailored for this job.
	ResumeChoice string `gorm:"not null;default:uploaded" json:"resume_choice"`
	// AutoSubmit approves the application as soon as it is prepared and
	// ready, because the user already asked to apply.
	AutoSubmit bool `gorm:"not null;default:false" json:"auto_submit"`
	// SubmitNote is the extension's latest message (what needs the user).
	SubmitNote string `json:"submit_note,omitempty"`

	// BatchID is the Claude message batch writing this application's
	// answers, while it is preparing (empty otherwise).
	BatchID string `gorm:"index;not null;default:''" json:"-"`

	PreparedAt  *time.Time `json:"prepared_at"`
	ApprovedAt  *time.Time `json:"approved_at"`
	SubmittedAt *time.Time `json:"submitted_at"`
}
