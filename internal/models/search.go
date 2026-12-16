package models

import "time"

// SearchQuery is one saved JSearch search, run on every scheduled fetch.
type SearchQuery struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"index;not null;default:0" json:"-"`

	// Query is free text including title and location, e.g. "growth engineer in new york".
	Query           string `gorm:"not null" json:"query"`
	Country         string `gorm:"not null;default:us" json:"country"`
	DatePosted      string `gorm:"not null;default:3days" json:"date_posted"` // all, today, 3days, week, month
	RemoteOnly      bool   `json:"remote_only"`
	EmploymentTypes string `json:"employment_types"` // comma list: FULLTIME,CONTRACTOR,PARTTIME,INTERN
	JobRequirements string `json:"job_requirements"` // comma list, see JSearch docs
	// Pages to fetch per run. Each page is up to 10 jobs and costs one JSearch credit.
	NumPages int  `gorm:"not null;default:1" json:"num_pages"`
	Enabled  bool `gorm:"not null" json:"enabled"`
}

// WorkdayCompany is a company whose Workday careers site is checked on every fetch.
type WorkdayCompany struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"not null;default:0;uniqueIndex:idx_workday_user_url,priority:1" json:"-"`

	Name string `gorm:"not null" json:"name"`
	// CareersURL is the company's Workday careers page,
	// e.g. https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite
	CareersURL string `gorm:"not null;uniqueIndex:idx_workday_user_url,priority:2" json:"careers_url"`
	// SearchText filters postings, e.g. "growth engineer". Empty returns the newest postings.
	SearchText string `json:"search_text"`
	Enabled    bool   `gorm:"not null" json:"enabled"`
}

// FetchRun records one fetch, scheduled or manual.
type FetchRun struct {
	ID         uint       `gorm:"primaryKey" json:"id"`
	UserID     uint       `gorm:"index;not null;default:0" json:"-"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Trigger    string     `json:"trigger"` // schedule, manual
	Found      int        `json:"found"`   // jobs returned by sources
	Created    int        `json:"created"` // new jobs stored
	Errors     string     `gorm:"type:text" json:"errors,omitempty"`
}
