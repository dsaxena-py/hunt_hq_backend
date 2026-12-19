package models

import "time"

// SearchQuery is one saved JSearch search, run on every scheduled fetch.
type SearchQuery struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"index;not null;default:0" json:"-"`

	// Role is the job title to look for, e.g. "growth engineer".
	Role string `gorm:"not null;default:''" json:"role"`
	// Location is a city, state or region, e.g. "New York, NY". Empty searches the whole country.
	Location string `gorm:"not null;default:''" json:"location"`
	// WorkSite is any, remote, hybrid or onsite. JSearch can only filter remote
	// jobs itself; hybrid and on-site are told apart from the posting's text.
	WorkSite string `gorm:"not null;default:any" json:"work_site"`
	// SalaryMin and SalaryMax are yearly amounts. A job is kept when its listed
	// range overlaps them; jobs with no salary listed are kept unless SalaryRequired.
	SalaryMin      *int `json:"salary_min"`
	SalaryMax      *int `json:"salary_max"`
	SalaryRequired bool `gorm:"not null;default:false" json:"salary_required"`

	// Query is the text sent to JSearch, built from Role and Location.
	Query      string `gorm:"not null" json:"query"`
	Country    string `gorm:"not null;default:us" json:"country"`
	DatePosted string `gorm:"not null;default:3days" json:"date_posted"` // all, today, 3days, week, month
	// RemoteOnly is kept for older rows; WorkSite replaces it.
	RemoteOnly      bool   `json:"-"`
	EmploymentTypes string `json:"employment_types"` // comma list: FULLTIME,CONTRACTOR,PARTTIME,INTERN
	JobRequirements string `json:"job_requirements"` // comma list, see JSearch docs
	// NumPages to fetch per run. Each page is up to 10 jobs and costs one JSearch credit.
	NumPages int `gorm:"not null;default:1" json:"num_pages"`
	// ResumeID is the resume this search's jobs are scored and applied
	// with; nil uses the default resume.
	ResumeID *uint `gorm:"index" json:"resume_id"`
	Enabled  bool  `gorm:"not null" json:"enabled"`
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
	Trigger    string     `json:"trigger"`                            // schedule, manual
	Found      int        `json:"found"`                              // jobs returned by sources
	Created    int        `json:"created"`                            // new jobs stored
	Filtered   int        `gorm:"not null;default:0" json:"filtered"` // dropped by salary or work-site filters
	Errors     string     `gorm:"type:text" json:"errors,omitempty"`
}
