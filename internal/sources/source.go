// Package sources defines the common shape of a job fetched from any source.
package sources

import "time"

// Job is a job posting as returned by a source, before it is stored.
type Job struct {
	Source         string
	ExternalID     string
	Publisher      string
	Title          string
	Company        string
	CompanyWebsite string
	CompanyLogo    string
	Description    string
	EmploymentType string
	Location       string
	City           string
	State          string
	Country        string
	IsRemote       bool
	SalaryMin      *float64
	SalaryMax      *float64
	SalaryPeriod   string
	PostedAt       *time.Time
	ApplyLink      string
	ApplyOptions   []ApplyOption
	Highlights     map[string]any
}

type ApplyOption struct {
	Publisher string
	Link      string
	IsDirect  bool
}
