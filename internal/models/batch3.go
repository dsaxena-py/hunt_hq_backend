package models

import (
	"time"

	"gorm.io/datatypes"
)

// OPT kinds.
const (
	OPTPost = "opt"  // post-completion OPT: 90 days of unemployment allowed
	OPTSTEM = "stem" // with the STEM extension: 150 days in total
)

// OPTPlan is what a user on F-1 OPT tells us about their authorization and
// work, so internal/opt can count their unemployment days.
type OPTPlan struct {
	ID        uint      `gorm:"primaryKey" json:"-"`
	CreatedAt time.Time `json:"-"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"uniqueIndex;not null" json:"-"`
	Kind      string    `gorm:"not null" json:"kind"`
	// StartDate is the first day of post-completion OPT (the EAD's start),
	// EndDate the last day of the current EAD (the STEM one, with STEM).
	StartDate string `gorm:"not null" json:"start_date"`
	EndDate   string `gorm:"not null" json:"end_date"`
	// Jobs are the periods the user worked (20+ hours a week, related to
	// their degree), which don't count as unemployment.
	Jobs datatypes.JSONSlice[OPTJob] `gorm:"type:jsonb;not null;default:'[]'" json:"jobs"`
}

// OPTJob is one period of qualifying work. End is "" while it continues.
type OPTJob struct {
	Employer string `json:"employer"`
	Start    string `json:"start"`
	End      string `json:"end"`
}

// H1BWage is what one employer paid in certified H-1B filings (LCAs) for
// one job title in a fiscal year, as yearly amounts. Title "" covers all
// the employer's filings.
type H1BWage struct {
	ID         uint      `gorm:"primaryKey" json:"-"`
	UpdatedAt  time.Time `json:"-"`
	NameKey    string    `gorm:"not null;uniqueIndex:idx_h1b_wage,priority:1" json:"-"`
	Title      string    `gorm:"not null;uniqueIndex:idx_h1b_wage,priority:2" json:"title"`
	FiscalYear string    `gorm:"not null" json:"fiscal_year"`
	Filings    int       `gorm:"not null" json:"filings"`
	Min        int       `gorm:"not null" json:"min"`
	P25        int       `gorm:"not null" json:"p25"`
	Median     int       `gorm:"not null" json:"median"`
	P75        int       `gorm:"not null" json:"p75"`
	Max        int       `gorm:"not null" json:"max"`
}

// TableName keeps the plain name (Gorm would make it h1_b_wages).
func (H1BWage) TableName() string { return "h1b_wages" }

// Cap-exempt signals on a job (Job.CapExempt), strongest first.
const (
	CapExemptPosting    = "posting"    // the posting says the role is cap-exempt
	CapExemptUniversity = "university" // a college or university: likely exempt
	CapExemptResearch   = "research"   // a research institute or national lab: possibly exempt
)

// Mock interview states.
const (
	MockPreparing = "preparing" // writing the questions
	MockActive    = "active"
	MockDone      = "done"
	MockFailed    = "failed"

	TurnWaiting = ""        // not answered yet
	TurnGrading = "grading" // the AI is reading the answer
	TurnGraded  = "graded"
	TurnSkipped = "skipped"
	TurnFailed  = "failed"
)

// MockInterviewQuestions is how many questions a session asks.
const MockInterviewQuestions = 5

// MockInterview is one practice session for a job: questions asked one at
// a time, the user's written answers and the AI's feedback on each.
type MockInterview struct {
	ID        uint                          `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time                     `json:"created_at"`
	UpdatedAt time.Time                     `json:"updated_at"`
	UserID    uint                          `gorm:"index:idx_mock_user_job,priority:1;not null" json:"-"`
	JobID     uint                          `gorm:"index:idx_mock_user_job,priority:2;not null" json:"job_id"`
	Job       *Job                          `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	Status    string                        `gorm:"not null" json:"status"`
	Error     string                        `gorm:"not null;default:''" json:"error,omitempty"`
	Turns     datatypes.JSONSlice[MockTurn] `gorm:"type:jsonb;not null;default:'[]'" json:"turns"`
	// Score is the average of the graded answers (1-5), once done.
	Score float64 `gorm:"not null;default:0" json:"score"`
}

// MockTurn is one question and what happened to it.
type MockTurn struct {
	Category string        `json:"category"`
	Question string        `json:"question"`
	Answer   string        `json:"answer"`
	Status   string        `json:"status"`
	Feedback *MockFeedback `json:"feedback,omitempty"`
	Error    string        `json:"error,omitempty"`
}

// MockFeedback is the AI's feedback on one answer.
type MockFeedback struct {
	Score     int      `json:"score"` // 1-5
	Summary   string   `json:"summary"`
	Strengths []string `json:"strengths"`
	Improve   []string `json:"improve"`
	// Stronger is the answer reworked, from only what the user said and
	// their resume; details they'd need to add are in [brackets].
	Stronger string `json:"stronger"`
}
