package models

import (
	"time"

	"gorm.io/datatypes"
)

// Job statuses.
const (
	JobStatusNew     = "new"     // just fetched, not reviewed
	JobStatusReady   = "ready"   // application prepared, waiting for approval
	JobStatusApplied = "applied" // submitted
	JobStatusSkipped = "skipped" // user doesn't want it
	JobStatusSaved   = "saved"   // shortlisted to apply to later
)

// Apply routes: whether Hunt HQ can submit the application itself.
const (
	ApplyRouteAuto   = "auto"   // Greenhouse, Lever, Ashby: can go into "Apply to all"
	ApplyRouteManual = "manual" // needs the user (LinkedIn, Indeed, Workday, unknown sites)
)

// Work sites.
const (
	WorkSiteAny    = "any"
	WorkSiteRemote = "remote"
	WorkSiteHybrid = "hybrid"
	WorkSiteOnsite = "onsite"
)

// Job is one opening, merged across every source that listed it.
type Job struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	UserID uint `gorm:"not null;default:0;uniqueIndex:idx_jobs_user_dedupe,priority:1" json:"-"`

	// DedupeKey identifies the same opening across sources:
	// normalized company + title + location. Unique per user.
	DedupeKey string `gorm:"not null;uniqueIndex:idx_jobs_user_dedupe,priority:2" json:"-"`

	Source     string `gorm:"index;not null" json:"source"` // jsearch, workday
	ExternalID string `gorm:"index" json:"external_id"`     // id within the source
	Publisher  string `json:"publisher"`                    // site it was listed on, e.g. LinkedIn

	Title          string `gorm:"not null" json:"title"`
	Company        string `gorm:"index;not null" json:"company"`
	CompanyWebsite string `json:"company_website,omitempty"`
	CompanyLogo    string `json:"company_logo,omitempty"`
	Description    string `gorm:"type:text" json:"description,omitempty"`
	EmploymentType string `json:"employment_type,omitempty"`

	Location string `json:"location,omitempty"`
	City     string `json:"city,omitempty"`
	State    string `json:"state,omitempty"`
	Country  string `json:"country,omitempty"`
	IsRemote bool   `json:"is_remote"`
	WorkSite string `gorm:"index" json:"work_site,omitempty"` // remote, hybrid, onsite, or empty when unknown

	SalaryMin    *float64 `json:"salary_min,omitempty"`
	SalaryMax    *float64 `json:"salary_max,omitempty"`
	SalaryPeriod string   `json:"salary_period,omitempty"` // YEAR, HOUR, ...

	PostedAt *time.Time `gorm:"index" json:"posted_at,omitempty"`

	// ApplyLink is the link Hunt HQ will use; ApplyOptions keeps every option found.
	ApplyLink    string                           `json:"apply_link"`
	ApplyATS     string                           `gorm:"index" json:"apply_ats"`   // greenhouse, lever, ashby, workday, linkedin, ...
	ApplyRoute   string                           `gorm:"index" json:"apply_route"` // auto, manual
	ApplyOptions datatypes.JSONSlice[ApplyOption] `gorm:"type:jsonb" json:"apply_options"`
	Highlights   datatypes.JSONMap                `gorm:"type:jsonb" json:"highlights,omitempty"`

	Status        string `gorm:"index;not null;default:new" json:"status"`
	SearchQueryID *uint  `gorm:"index" json:"search_query_id,omitempty"`
	// WatchID is the watched company whose board this job was found on.
	WatchID *uint `gorm:"index" json:"watch_id,omitempty"`

	// CompanyKey is the employer's normalized name (visa.Key), used to look
	// up its visa filing history.
	CompanyKey string `gorm:"index;not null;default:''" json:"-"`
	// VisaPosting is what the posting says about visa sponsorship (yes, no,
	// or empty when it says nothing), and VisaQuote the sentence that says it.
	VisaPosting string `gorm:"not null;default:''" json:"visa_posting"`
	VisaQuote   string `gorm:"not null;default:''" json:"visa_quote,omitempty"`
	// Sponsor is the employer's H-1B filing history, filled in by handlers.
	Sponsor *SponsorEmployer `gorm:"-" json:"sponsor,omitempty"`

	// MatchScore (0-100) is how well the job fits the user's resume
	// (internal/match), nil without a parsed resume. MatchHits are the
	// skills it asks for that the resume shows, MatchMissing the others.
	MatchScore   *int                        `gorm:"index" json:"match_score"`
	MatchHits    datatypes.JSONSlice[string] `gorm:"type:jsonb;not null;default:'[]'" json:"match_hits"`
	MatchMissing datatypes.JSONSlice[string] `gorm:"type:jsonb;not null;default:'[]'" json:"match_missing"`
	// Staffing: the employer looks like a staffing or recruiting agency
	// (internal/companies).
	Staffing bool `gorm:"not null;default:false" json:"staffing"`

	// AppliedAt is when the job was marked applied (by the user or the extension).
	AppliedAt *time.Time `gorm:"index" json:"applied_at,omitempty"`
	// Outcome is what happened after applying: replied, interview, offer,
	// rejected, or empty while waiting.
	Outcome   string     `gorm:"not null;default:''" json:"outcome"`
	OutcomeAt *time.Time `gorm:"index" json:"outcome_at,omitempty"`

	// Follow-ups on an application without an outcome (internal/followup).
	// ReplyCheckAt: when we emailed to ask whether the company replied.
	// NoReplyAt: when the user last told us there's no reply yet.
	// FollowedUpAt, FollowUps: the user's last follow-up and how many they sent.
	ReplyCheckAt *time.Time `json:"reply_check_at,omitempty"`
	NoReplyAt    *time.Time `json:"no_reply_at,omitempty"`
	FollowedUpAt *time.Time `json:"followed_up_at,omitempty"`
	FollowUps    int        `gorm:"not null;default:0" json:"follow_ups"`

	// NoticeDays is the longest notice period the posting accepts, read
	// from its text (0: immediate joiners); nil when it doesn't say.
	NoticeDays *int `json:"notice_days,omitempty"`

	// CapExempt hints that an H-1B for this job may be cap-exempt
	// (internal/capexempt): posting, university, research or "".
	// CapExemptQuote is the posting's sentence when it says so.
	CapExempt      string `gorm:"not null;default:'';index" json:"cap_exempt"`
	CapExemptQuote string `gorm:"not null;default:''" json:"cap_exempt_quote,omitempty"`
	// H1BWages: what the employer paid in H-1B filings for similar titles
	// (job page only; not stored).
	H1BWages []H1BWage `gorm:"-" json:"h1b_wages,omitempty"`

	// EvergreenQuote is the posting's sentence that says it's an
	// "evergreen" or talent-pool listing rather than a current opening
	// (internal/ghost).
	EvergreenQuote string `gorm:"not null;default:''" json:"evergreen_quote,omitempty"`
	// Freshness: whether the job still looks open (handlers; not stored).
	Freshness *Freshness `gorm:"-" json:"freshness,omitempty"`
	// Replies: how often the employer answers applications (handlers; not stored).
	Replies *ReplyStats `gorm:"-" json:"replies,omitempty"`
}

// ExpiredJob remembers a job deleted for being old, so fetching or a
// watched board's next check doesn't store it again as new.
type ExpiredJob struct {
	ID        uint      `gorm:"primaryKey"`
	CreatedAt time.Time `gorm:"index"`
	UserID    uint      `gorm:"not null;uniqueIndex:idx_expired_user_key,priority:1"`
	DedupeKey string    `gorm:"not null;uniqueIndex:idx_expired_user_key,priority:2"`
}

// Outcomes after applying.
const (
	OutcomeNone      = ""
	OutcomeReplied   = "replied"
	OutcomeInterview = "interview"
	OutcomeOffer     = "offer"
	OutcomeRejected  = "rejected"
)

// ValidOutcome reports whether o is a known outcome (empty included).
func ValidOutcome(o string) bool {
	switch o {
	case OutcomeNone, OutcomeReplied, OutcomeInterview, OutcomeOffer, OutcomeRejected:
		return true
	}
	return false
}

// Visa signals in a posting.
const (
	VisaYes = "yes"
	VisaNo  = "no"
)

type ApplyOption struct {
	Publisher string `json:"publisher"`
	Link      string `json:"link"`
	IsDirect  bool   `json:"is_direct"`
	ATS       string `json:"ats"`
}
