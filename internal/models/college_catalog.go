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
	// Source: "page" (read from the university's site).
	Source    string `gorm:"not null;default:'page'" json:"source"`
	SearchKey string `gorm:"not null;default:''" json:"-"`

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

// CatalogRead records that a student started a catalog read (a university's
// course list or a course's page), for the daily cap on new reads.
type CatalogRead struct {
	ID        uint      `gorm:"primaryKey"`
	CreatedAt time.Time `gorm:"index"`
	UserID    uint      `gorm:"not null;index"`
	Kind      string    `gorm:"not null"` // courses, course
	TargetID  uint      `gorm:"not null"`
}
