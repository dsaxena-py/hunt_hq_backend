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
	// Citizenship: ISO 3166-1 alpha-2 code or "" (for the visa steps).
	Citizenship string `gorm:"not null;default:''" json:"citizenship"`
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

	// The course list, read from the university's own pages: CoursesStatus
	// is "", reading, ready or failed; CoursesPages are the pages read.
	CoursesStatus string                      `gorm:"not null;default:''" json:"courses_status"`
	CoursesError  string                      `gorm:"not null;default:''" json:"courses_error"`
	CoursesAt     *time.Time                  `json:"courses_at"`
	CoursesPages  datatypes.JSONSlice[string] `gorm:"type:jsonb;not null;default:'[]'" json:"courses_pages"`
	// CoursesFrom names the official register the course list was imported
	// from ("cricos"); such lists aren't read from the site.
	CoursesFrom string                                 `gorm:"not null;default:''" json:"courses_from"`
	Official    datatypes.JSONType[UniversityOfficial] `gorm:"type:jsonb;not null;default:'{}'" json:"official"`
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
	UniversityID *uint `json:"university_id"`
	// CourseID is set when it was added from the course catalog.
	CourseID *uint `gorm:"index" json:"course_id"`
	// FieldCIP is set when it was added from a field of study (College
	// Scorecard's "Degrees by field"): the field's code, with Level.
	FieldCIP   string `gorm:"column:field_cip;not null;default:''" json:"field_cip"`
	University string `gorm:"not null" json:"university"`
	Country    string `gorm:"not null" json:"country"`
	Website    string `gorm:"not null;default:''" json:"website"`

	Program string `gorm:"not null;default:''" json:"program"` // e.g. "MS Computer Science"
	Level   string `gorm:"not null;default:''" json:"level"`
	Link    string `gorm:"not null;default:''" json:"link"` // the program's page
	// Deadline: YYYY-MM-DD text or "".
	Deadline string     `gorm:"not null;default:''" json:"deadline"`
	Status   string     `gorm:"not null;default:'researching'" json:"status"`
	StatusAt *time.Time `json:"status_at"`
	Notes    string     `gorm:"type:text;not null;default:''" json:"notes"`

	// Reading the program page (internal/colleges/read.go): ReadStatus is
	// "", reading, ready or failed; Details is what the page states, for
	// the student to confirm; ReadLink is the link that was read.
	ReadStatus string                             `gorm:"not null;default:''" json:"read_status"`
	ReadError  string                             `gorm:"not null;default:''" json:"read_error"`
	ReadAt     *time.Time                         `json:"read_at"`
	ReadLink   string                             `gorm:"not null;default:''" json:"read_link"`
	Details    datatypes.JSONType[ProgramDetails] `gorm:"type:jsonb;not null;default:'{}'" json:"details"`
	// ConfirmedAt: when the student confirmed the details (and the
	// checklist was built from them).
	ConfirmedAt *time.Time `json:"confirmed_at"`
	// Checklist is what the application needs, built by code from the
	// confirmed details plus the student's own items.
	Checklist datatypes.JSONSlice[ChecklistItem] `gorm:"type:jsonb;not null;default:'[]'" json:"checklist"`
	// RemindedFor is the last deadline reminder sent ("2027-01-15:7").
	RemindedFor string `gorm:"not null;default:''" json:"-"`

	// Costs and the offer, as the student enters them (for comparing
	// admits). Amounts are whole units of CostCurrency per year.
	TuitionYear    *int   `json:"tuition_year"`
	LivingYear     *int   `json:"living_year"`
	CostCurrency   string `gorm:"not null;default:''" json:"cost_currency"`
	DurationMonths *int   `json:"duration_months"`
	// ReplyBy: the date to answer an offer by (YYYY-MM-DD or "").
	ReplyBy string `gorm:"not null;default:''" json:"reply_by"`
	// ReplyRemindedFor is the last reply-by reminder sent.
	ReplyRemindedFor string `gorm:"not null;default:''" json:"-"`
}

// Program page read statuses.
const (
	ReadReading = "reading"
	ReadReady   = "ready"
	ReadFailed  = "failed"
)

// Quoted is a value the program page states, with the page's own words.
type Quoted struct {
	Value string `json:"value"`
	Quote string `json:"quote"`
}

// PageDeadline is a deadline the page gives. Date is YYYY-MM-DD only when
// the page states the day, month and year; Text is as written.
type PageDeadline struct {
	Label string `json:"label"`
	Date  string `json:"date"`
	Text  string `json:"text"`
	Quote string `json:"quote"`
}

// PageTest is a required test: Test is one of colleges.Tests or "Other".
type PageTest struct {
	Test     string `json:"test"`
	Name     string `json:"name"`
	MinScore string `json:"min_score"`
	Quote    string `json:"quote"`
}

// PageDocument is a document the application asks for.
type PageDocument struct {
	Kind  string `json:"kind"` // transcripts, sop, lors, resume, portfolio, writing_sample, essays, other
	Label string `json:"label"`
	Count int    `json:"count"` // e.g. 2 letters; 0 when not stated
	Quote string `json:"quote"`
}

// ProgramDetails is what the AI found on a program page. Every fact
// carries a quote that was checked against the page text.
type ProgramDetails struct {
	Program        Quoted         `json:"program"`
	Level          string         `json:"level"`
	Duration       Quoted         `json:"duration"`
	Language       Quoted         `json:"language"`
	Tuition        Quoted         `json:"tuition"`
	ApplicationFee Quoted         `json:"application_fee"`
	MinGrade       Quoted         `json:"min_grade"`
	Deadlines      []PageDeadline `json:"deadlines"`
	Tests          []PageTest     `json:"tests"`
	Documents      []PageDocument `json:"documents"`
}

// ChecklistItem is one step of an application. Source: "standard",
// "page" (from the confirmed details) or "you" (added by the student).
type ChecklistItem struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Done   bool   `json:"done"`
	Source string `json:"source"`
}
