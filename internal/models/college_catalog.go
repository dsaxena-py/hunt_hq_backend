package models

import (
	"time"

	"gorm.io/datatypes"
)

// The course catalog: each university's courses, read from its own public
// pages (internal/colleges/catalog.go) and shared by every student.

// Catalog read statuses (University.CoursesStatus, Course.DetailStatus):
// "" (never read), ReadReading, ReadReady or ReadFailed.

// Course is one course a university offers, as its own pages list it.
type Course struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	UniversityID uint      `gorm:"not null;uniqueIndex:idx_course_key,priority:1" json:"university_id"`
	// Name as the page writes it ("MS in Artificial Intelligence").
	Name    string `gorm:"not null" json:"name"`
	NameKey string `gorm:"not null;uniqueIndex:idx_course_key,priority:2" json:"-"`
	// Level: bachelor, master, phd or "" when the page doesn't say.
	Level string `gorm:"not null;default:''" json:"level"`
	// Subject is the broad subject, sorted by Hunt HQ for the field filter
	// ("Computer Science"); it isn't a fact from the page.
	Subject string `gorm:"not null;default:''" json:"subject"`
	// Link is the course's own page, taken from the list page's links.
	Link string `gorm:"not null;default:''" json:"link"`
	// ListedOn is the page that lists the course; Quote shows it there.
	ListedOn string `gorm:"not null;default:''" json:"listed_on"`
	// Source: "page" (read from the university's site) or "cricos" (the
	// Australian Government's register of courses for overseas students).
	Source    string `gorm:"not null;default:'page'" json:"source"`
	SearchKey string `gorm:"not null;default:''" json:"-"`
	// Official holds a government register's figures for the course.
	Official datatypes.JSONType[CourseOfficial] `gorm:"type:jsonb;not null;default:'{}'" json:"official"`

	// Details from the course's own page.
	DetailStatus string                            `gorm:"not null;default:''" json:"detail_status"`
	DetailError  string                            `gorm:"not null;default:''" json:"detail_error"`
	DetailAt     *time.Time                        `json:"detail_at"`
	DetailLink   string                            `gorm:"not null;default:''" json:"detail_link"`
	Details      datatypes.JSONType[CourseDetails] `gorm:"type:jsonb;not null;default:'{}'" json:"details"`
}

// CourseDetails is what a course's page states: the program page details
// plus a summary, the class size, admitted students' average scores and
// the cost of living. Every value carries a quote checked against the page.
type CourseDetails struct {
	ProgramDetails
	Summary    Quoted     `json:"summary"`
	IntakeSize Quoted     `json:"intake_size"`
	Averages   []PageTest `json:"averages"` // MinScore holds the average
	LivingCost Quoted     `json:"living_cost"`
}

// CourseOfficial is what a government register says about a course, as
// published (CRICOS: the Australian Government's register of courses for
// overseas students). Money is whole units of Currency; 0 means not given.
type CourseOfficial struct {
	Source string `json:"source,omitempty"` // cricos
	Code   string `json:"code,omitempty"`   // the register's course code
	// LevelName is the register's own level ("Masters Degree (Coursework)").
	LevelName     string `json:"level_name,omitempty"`
	Field         string `json:"field,omitempty"` // field of education
	DurationWeeks int    `json:"duration_weeks,omitempty"`
	Language      string `json:"language,omitempty"`
	Currency      string `json:"currency,omitempty"`
	Tuition       int64  `json:"tuition,omitempty"`    // the whole course
	OtherFees     int64  `json:"other_fees,omitempty"` // non-tuition fees
	TotalCost     int64  `json:"total_cost,omitempty"` // estimated, the whole course
	AsOf          string `json:"as_of,omitempty"`      // YYYY-MM-DD of the import
}

// UniversityOfficial is what government datasets say about a university.
// Nil numbers weren't published. Scorecard figures are for undergraduates
// unless named otherwise; money is US dollars a year.
type UniversityOfficial struct {
	Source string `json:"source,omitempty"` // scorecard, cricos
	AsOf   string `json:"as_of,omitempty"`
	// College Scorecard (US).
	AdmissionRate     *float64 `json:"admission_rate,omitempty"`
	SATAverage        *int     `json:"sat_average,omitempty"`
	SATReadingMid     *int     `json:"sat_reading_mid,omitempty"`
	SATMathMid        *int     `json:"sat_math_mid,omitempty"`
	ACTMid            *int     `json:"act_mid,omitempty"`
	Undergraduates    *int     `json:"undergraduates,omitempty"`
	Graduates         *int     `json:"graduates,omitempty"`
	TuitionInState    *int     `json:"tuition_in_state,omitempty"`
	TuitionOutOfState *int     `json:"tuition_out_of_state,omitempty"`
	CostOfAttendance  *int     `json:"cost_of_attendance,omitempty"`
	// CRICOS (Australia): how many overseas students it may enrol at once.
	InternationalCapacity *int `json:"international_capacity,omitempty"`
}

// CatalogRead records that a student started a catalog read (a university's
// course list or a course's page), for the daily cap on new reads.
type CatalogRead struct {
	ID        uint      `gorm:"primaryKey"`
	CreatedAt time.Time `gorm:"index"`
	UserID    uint      `gorm:"not null;index"`
	Kind      string    `gorm:"not null"` // courses, course
	TargetID  uint      `gorm:"not null"`
}

// UniversityField is a field of study a US university awards degrees in,
// from College Scorecard (US Department of Education). It isn't a program
// name: the university's own name for the degree can differ.
type UniversityField struct {
	ID           uint   `gorm:"primaryKey" json:"id"`
	UniversityID uint   `gorm:"not null;uniqueIndex:idx_university_field,priority:1" json:"university_id"`
	CIP          string `gorm:"not null;uniqueIndex:idx_university_field,priority:2" json:"cip"`
	// Level: bachelor, master or phd.
	Level string `gorm:"not null;uniqueIndex:idx_university_field,priority:3" json:"level"`
	Title string `gorm:"not null" json:"title"` // "Computer Science"
	// Awards: degrees awarded in the latest year Scorecard reports.
	Awards *int `json:"awards"`
	// Medians for graduates: earnings a year after completing, and federal
	// loan debt. Nil when Scorecard withholds them (small groups).
	EarningsMedian *int   `json:"earnings_median"`
	DebtMedian     *int   `json:"debt_median"`
	SearchKey      string `gorm:"not null;default:''" json:"-"`
}

// FieldLink is a university's own page for a program in a field of study
// (UniversityField's university, CIP and level). The import checked that
// the page loads on the university's site; Title is the page's title.
// Kept apart from UniversityField so Scorecard imports don't drop them.
type FieldLink struct {
	ID           uint      `gorm:"primaryKey" json:"-"`
	UniversityID uint      `gorm:"not null;uniqueIndex:idx_field_link,priority:1" json:"-"`
	CIP          string    `gorm:"not null;uniqueIndex:idx_field_link,priority:2" json:"-"`
	Level        string    `gorm:"not null;uniqueIndex:idx_field_link,priority:3" json:"-"`
	URL          string    `gorm:"not null;uniqueIndex:idx_field_link,priority:4" json:"url"`
	Title        string    `gorm:"not null;default:''" json:"title"`
	CheckedAt    time.Time `json:"checked_at"`
}
