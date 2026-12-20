package models

import (
	"time"

	"gorm.io/datatypes"
)

// College hunt: studying in one of six countries.

// CollegeCountries are the study destinations College hunt covers (ISO
// 3166-1 alpha-2), in the order the app lists them.
var CollegeCountries = []string{"US", "GB", "CA", "AU", "DE", "IN"}

// Study levels.
const (
	LevelBachelor = "bachelor"
	LevelMaster   = "master"
	LevelPhD      = "phd"
)

// TestScore is one exam result (IELTS, TOEFL, GRE, ...). Score is kept as
// typed ("7.5", "320", "1450"); Date is YYYY-MM-DD or "".
type TestScore struct {
	Test  string `json:"test"`
	Score string `json:"score"`
	Date  string `json:"date"`
	// Planned: not taken yet (Date is when it's booked, if known).
	Planned bool `json:"planned"`
}

// CollegeProfile is what a student tells College hunt about themselves.
type CollegeProfile struct {
	ID        uint      `gorm:"primaryKey" json:"-"`
	CreatedAt time.Time `json:"-"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"not null;uniqueIndex" json:"-"`

	// Current or latest studies.
	CurrentLevel   string `gorm:"not null;default:''" json:"current_level"` // school, bachelor, master, other
	Institution    string `gorm:"not null;default:''" json:"institution"`
	Field          string `gorm:"not null;default:''" json:"field"`
	Grade          string `gorm:"not null;default:''" json:"grade"`       // as typed: "8.4", "78", "3.6", "2:1"
	GradeScale     string `gorm:"not null;default:''" json:"grade_scale"` // cgpa10, percent, gpa4, uk_class, other
	GraduationYear *int   `json:"graduation_year"`
	WorkYears      *int   `json:"work_years"`

	Tests datatypes.JSONSlice[TestScore] `gorm:"type:jsonb;not null;default:'[]'" json:"tests"`

	// What they want.
	TargetLevel     string                      `gorm:"not null;default:''" json:"target_level"` // bachelor, master, phd
	TargetFields    datatypes.JSONSlice[string] `gorm:"type:jsonb;not null;default:'[]'" json:"target_fields"`
	TargetCountries datatypes.JSONSlice[string] `gorm:"type:jsonb;not null;default:'[]'" json:"target_countries"`
	IntakeTerm      string                      `gorm:"not null;default:''" json:"intake_term"` // fall, spring, winter, summer
	IntakeYear      *int                        `json:"intake_year"`
	// Yearly budget for tuition and living, in BudgetCurrency.
	Budget         *int   `json:"budget"`
	BudgetCurrency string `gorm:"not null;default:''" json:"budget_currency"`
}

// Ready: enough is filled in to leave College onboarding.
func (p CollegeProfile) Ready() bool { return p.TargetLevel != "" && len(p.TargetCountries) > 0 }

// University is one entry of the built-in directory (cmd/server seeds it
// from internal/colleges/universities.json).
type University struct {
	ID      uint   `gorm:"primaryKey" json:"id"`
	Name    string `gorm:"not null" json:"name"`
	Country string `gorm:"not null;uniqueIndex:idx_university_key,priority:1;index" json:"country"`
	// NameKey is the lowercased name, unique per country.
	NameKey string `gorm:"not null;uniqueIndex:idx_university_key,priority:2" json:"-"`
	State   string `gorm:"not null;default:''" json:"state"`
	Website string `gorm:"not null;default:''" json:"website"`
	// SearchKey is the name without accents plus English names for German
	// ones ("technische universitat munchen technical university munich").
	SearchKey string `gorm:"not null;default:''" json:"-"`
}

// Program statuses, in order.
const (
	ProgramResearching = "researching"
	ProgramApplying    = "applying"
	ProgramSubmitted   = "submitted"
	ProgramAdmitted    = "admitted"
	ProgramWaitlisted  = "waitlisted"
	ProgramRejected    = "rejected"
	ProgramAccepted    = "accepted"
)

// ProgramStatuses lists every status.
var ProgramStatuses = []string{ProgramResearching, ProgramApplying, ProgramSubmitted, ProgramAdmitted, ProgramWaitlisted, ProgramRejected, ProgramAccepted}

// CollegeProgram is a program on the student's shortlist.
type CollegeProgram struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"not null;index" json:"-"`

	// UniversityID is set when it's from the directory; University and
	// Country are copied so the entry stays readable either way.
	UniversityID *uint  `json:"university_id"`
	University   string `gorm:"not null" json:"university"`
	Country      string `gorm:"not null" json:"country"`
	Website      string `gorm:"not null;default:''" json:"website"`

	Program string `gorm:"not null;default:''" json:"program"` // e.g. "MS Computer Science"
	Level   string `gorm:"not null;default:''" json:"level"`
	Link    string `gorm:"not null;default:''" json:"link"` // the program's page
	// Deadline: YYYY-MM-DD text or "".
	Deadline string     `gorm:"not null;default:''" json:"deadline"`
	Status   string     `gorm:"not null;default:'researching'" json:"status"`
	StatusAt *time.Time `json:"status_at"`
	Notes    string     `gorm:"type:text;not null;default:''" json:"notes"`
}
