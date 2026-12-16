package models

import (
	"time"

	"gorm.io/datatypes"
)

type User struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	Email        string    `gorm:"uniqueIndex;not null" json:"email"` // stored lowercased
	PasswordHash string    `gorm:"not null" json:"-"`
}

// Session is a signed-in device. Only a hash of the token is stored.
type Session struct {
	ID         uint `gorm:"primaryKey"`
	CreatedAt  time.Time
	UserID     uint      `gorm:"index;not null"`
	TokenHash  string    `gorm:"uniqueIndex;not null"`
	ExpiresAt  time.Time `gorm:"index;not null"`
	LastUsedAt time.Time
}

// Work authorization values.
const (
	WorkAuthCitizen     = "citizen"      // citizen of the job's country
	WorkAuthPermanent   = "permanent"    // permanent resident / green card
	WorkAuthVisa        = "visa"         // on a work visa (e.g. H-1B)
	WorkAuthStudent     = "student"      // student visa with work permission (e.g. F-1 OPT)
	WorkAuthNeedsPermit = "needs_permit" // not yet authorized
)

// Remote preferences.
const (
	RemoteAny    = "any"
	RemoteOnly   = "remote"
	RemoteHybrid = "hybrid"
	RemoteOnsite = "onsite"
)

// Profile holds the details used to fill in job applications.
type Profile struct {
	UserID    uint      `gorm:"primaryKey" json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Phone     string `json:"phone"`
	City      string `json:"city"`
	State     string `json:"state"`
	Country   string `json:"country"`

	LinkedInURL  string `json:"linkedin_url"`
	GitHubURL    string `json:"github_url"`
	PortfolioURL string `json:"portfolio_url"`

	CurrentTitle    string `json:"current_title"`
	CurrentCompany  string `json:"current_company"`
	YearsExperience *int   `json:"years_experience"`

	WorkAuthorization string `json:"work_authorization"` // see WorkAuth* constants
	NeedsSponsorship  *bool  `json:"needs_sponsorship"`
	WillingToRelocate *bool  `json:"willing_to_relocate"`

	TargetTitles     datatypes.JSONSlice[string] `gorm:"type:jsonb" json:"target_titles"`
	TargetLocations  datatypes.JSONSlice[string] `gorm:"type:jsonb" json:"target_locations"`
	RemotePreference string                      `json:"remote_preference"` // see Remote* constants
	MinSalary        *int                        `json:"min_salary"`        // yearly, in SalaryCurrency
	SalaryCurrency   string                      `json:"salary_currency"`
}

// Resume is the user's uploaded resume file. One per user for now.
type Resume struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	CreatedAt   time.Time `json:"uploaded_at"`
	UserID      uint      `gorm:"uniqueIndex;not null" json:"-"`
	FileName    string    `gorm:"not null" json:"file_name"`
	ContentType string    `gorm:"not null" json:"content_type"`
	Size        int       `gorm:"not null" json:"size"`
	Data        []byte    `gorm:"type:bytea;not null" json:"-"`

	// The resume as read by Claude, used to tailor it for each job.
	ParseStatus string                        `json:"parse_status"` // parsing, ready, failed; empty without Claude
	ParseError  string                        `json:"parse_error,omitempty"`
	Parsed      datatypes.JSONType[ResumeDoc] `gorm:"type:jsonb;not null;default:'{}'" json:"parsed"`
}
