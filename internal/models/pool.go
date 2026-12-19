package models

import (
	"time"

	"gorm.io/datatypes"
)

// Posting is one job opening in the shared pool. Scheduled runs fetch each
// distinct search once for everyone and store what they find here; users'
// boards (Job) are filled by matching their searches against the pool.
// Postings are deleted once they are older than JOB_MAX_AGE_DAYS.
type Posting struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// ChangedAt is when the posting was added or gained details, so a run
	// only matches what changed since a user's last run.
	ChangedAt time.Time `gorm:"index;not null" json:"changed_at"`

	// DedupeKey is normalized company + title + location, as on Job.
	DedupeKey string `gorm:"uniqueIndex;not null" json:"-"`
	// TitleNorm is the title normalized for matching roles (see ingest.NormalizeRole).
	TitleNorm string `gorm:"not null;default:''" json:"-"`

	Source         string `gorm:"not null" json:"source"`
	ExternalID     string `json:"external_id"`
	Publisher      string `json:"publisher"`
	Title          string `gorm:"not null" json:"title"`
	Company        string `gorm:"not null" json:"company"`
	CompanyWebsite string `json:"company_website,omitempty"`
	CompanyLogo    string `json:"company_logo,omitempty"`
	Description    string `gorm:"type:text" json:"description,omitempty"`
	EmploymentType string `json:"employment_type,omitempty"`

	Location string `json:"location,omitempty"`
	City     string `json:"city,omitempty"`
	State    string `json:"state,omitempty"`
	Country  string `gorm:"index" json:"country,omitempty"`
	IsRemote bool   `json:"is_remote"`
	WorkSite string `json:"work_site,omitempty"`

	SalaryMin    *float64 `json:"salary_min,omitempty"`
	SalaryMax    *float64 `json:"salary_max,omitempty"`
	SalaryPeriod string   `json:"salary_period,omitempty"`

	PostedAt     *time.Time                       `gorm:"index" json:"posted_at,omitempty"`
	ApplyOptions datatypes.JSONSlice[ApplyOption] `gorm:"type:jsonb" json:"apply_options"`
	Highlights   datatypes.JSONMap                `gorm:"type:jsonb" json:"highlights,omitempty"`
}

// PoolQuery is one distinct JSearch search, shared by every user whose
// saved search normalizes to the same Key (role, country, place, remote).
type PoolQuery struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	Key        string `gorm:"uniqueIndex;not null" json:"key"`
	Role       string `gorm:"not null" json:"role"`
	Country    string `gorm:"not null" json:"country"`
	Place      string `gorm:"not null;default:''" json:"place"`       // normalized place, empty for the whole country
	PlaceLabel string `gorm:"not null;default:''" json:"place_label"` // sent to JSearch, e.g. "Bangalore"
	Remote     bool   `gorm:"not null;default:false" json:"remote"`
	// Requirements is JSearch's experience filter, e.g. under_3_years_experience.
	Requirements string `gorm:"not null;default:''" json:"requirements,omitempty"`

	// Users is how many active users have a search with this key (set each run).
	Users     int        `gorm:"not null;default:0" json:"users"`
	LastRunAt *time.Time `json:"last_run_at,omitempty"`
	// LastNew is how many new postings the last run found; EmptyRuns how many
	// runs in a row found none, which makes the search run less often.
	LastNew   int    `gorm:"not null;default:0" json:"last_new"`
	EmptyRuns int    `gorm:"not null;default:0" json:"empty_runs"`
	Requests  int    `gorm:"not null;default:0" json:"requests"` // total JSearch requests spent
	LastError string `gorm:"not null;default:''" json:"last_error,omitempty"`
}

// PostingHit records that a pool query found a posting, so users with that
// search get it even when the title doesn't repeat their words.
type PostingHit struct {
	PostingID uint       `gorm:"primaryKey"`
	Posting   *Posting   `gorm:"constraint:OnDelete:CASCADE"`
	QueryID   uint       `gorm:"primaryKey;index"`
	Query     *PoolQuery `gorm:"constraint:OnDelete:CASCADE"`
}

// JSearchUsage counts JSearch requests per day (in FETCH_TIMEZONE), so runs
// stay within the plan's monthly quota.
type JSearchUsage struct {
	Day       string    `gorm:"primaryKey" json:"day"` // YYYY-MM-DD
	Requests  int       `gorm:"not null;default:0" json:"requests"`
	Reserve   int       `gorm:"not null;default:0" json:"reserve"` // of Requests, spent on brand-new searches
	UpdatedAt time.Time `json:"updated_at"`
}

func (JSearchUsage) TableName() string { return "jsearch_usages" }
