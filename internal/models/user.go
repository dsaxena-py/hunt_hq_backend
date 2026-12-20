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
	// End of the free trial (TrialDays after sign-up). Afterwards the user
	// is on the Free plan unless they pay (see internal/plans).
	TrialEndsAt *time.Time `json:"trial_ends_at"`

	// Paid plan (PlanStarter, PlanPro), good until PlanUntil. Empty or past:
	// the trial or the Free plan. Set only from Stripe (internal/billing).
	Plan      string     `gorm:"not null;default:''" json:"-"`
	PlanUntil *time.Time `json:"-"`
	// When the current paid plan began; monthly allowances count from here.
	PlanStartedAt *time.Time `json:"-"`
	// PlanMonths: 1 or 3. PlanRenews: a subscription (US) rather than a
	// one-time pass (India).
	PlanMonths int  `gorm:"not null;default:0" json:"-"`
	PlanRenews bool `gorm:"not null;default:false" json:"-"`
	// Subscription state from Stripe: active, past_due, canceled, ...
	// PlanCancels: set to end at PlanUntil.
	SubscriptionStatus   string `gorm:"not null;default:''" json:"-"`
	PlanCancels          bool   `gorm:"not null;default:false" json:"-"`
	StripeCustomerID     string `gorm:"index;not null;default:''" json:"-"`
	StripeSubscriptionID string `gorm:"index;not null;default:''" json:"-"`

	// IPCountry is the two-letter country of the address the user last
	// used the app from (internal/region), "" when unknown.
	IPCountry string `gorm:"not null;default:''" json:"-"`

	// Mode is what the user is hunting: ModeJobs or ModeCollege, chosen at
	// sign-up and switchable in the profile.
	Mode string `gorm:"not null;default:'jobs'" json:"mode"`

	// Preferences. DigestEmail: a daily email of new matches
	// (internal/digest); on for new accounts. HideStaffing: leave staffing
	// agencies' jobs off the board.
	DigestEmail  bool `gorm:"not null;default:true" json:"-"`
	HideStaffing bool `gorm:"not null;default:false" json:"-"`
	// LastDigestAt is when the last daily email went out; jobs found since
	// go in the next one.
	LastDigestAt *time.Time `json:"-"`
	// CheckinEmail: emails asking whether a company replied, 5 days after
	// applying (internal/followup); on for new accounts. LastCheckinAt is
	// when the last one went out.
	CheckinEmail  bool       `gorm:"not null;default:true" json:"-"`
	LastCheckinAt *time.Time `json:"-"`
	// DeadlineEmail: College hunt's deadline reminders
	// (internal/reminders); on for new accounts.
	DeadlineEmail bool `gorm:"not null;default:true" json:"-"`
	// EmailToken signs the unsubscribe link in emails ("" until the first
	// email that needs one).
	EmailToken string `gorm:"index;not null;default:''" json:"-"`
}

// SavedAnswer is an answer in the user's answer bank: it fills the same
// question on later applications before Claude is asked.
type SavedAnswer struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"not null;uniqueIndex:idx_saved_answer_user_key,priority:1" json:"-"`
	Question  string    `gorm:"not null" json:"question"`
	Answer    string    `gorm:"type:text;not null" json:"answer"`
	// Key is the question normalized for matching (apply.QuestionKey).
	Key string `gorm:"not null;uniqueIndex:idx_saved_answer_user_key,priority:2" json:"-"`
	// Uses counts the applications it filled.
	Uses int `gorm:"not null;default:0" json:"uses"`
}

// HiddenCompany is a company the user doesn't want on their board.
type HiddenCompany struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UserID    uint      `gorm:"not null;uniqueIndex:idx_hidden_user_key,priority:1" json:"-"`
	Name      string    `gorm:"not null" json:"name"`
	Key       string    `gorm:"not null;uniqueIndex:idx_hidden_user_key,priority:2" json:"-"` // visa.Key(Name)
}

// Paid plans.
const (
	PlanStarter = "starter"
	PlanPro     = "pro"
	// College hunt's paid plans (separate prices and limits). An account
	// holds one paid plan at a time, Jobs or College.
	PlanCollegeStarter = "college_starter"
	PlanCollegePro     = "college_pro"
)

// Modes: what the user is hunting. It picks the dashboard and which plan
// the header and /billing show.
const (
	ModeJobs    = "jobs"
	ModeCollege = "college"
)

// TrialDays is the length of the free trial. The frontend's Terms of
// Service (src/lib/legal.ts) promise the same number.
const TrialDays = 14

// Trial is where a user is in the free trial.
type Trial struct {
	EndsAt   time.Time `json:"ends_at"`
	DaysLeft int       `json:"days_left"` // whole days, rounded up; 0 once ended
	Active   bool      `json:"active"`
}

// TrialAt reports the user's trial as of now.
func (u User) TrialAt(now time.Time) Trial {
	end := u.CreatedAt.AddDate(0, 0, TrialDays)
	if u.TrialEndsAt != nil {
		end = *u.TrialEndsAt
	}
	t := Trial{EndsAt: end}
	if left := end.Sub(now); left > 0 {
		t.Active = true
		t.DaysLeft = int((left + 24*time.Hour - 1) / (24 * time.Hour))
	}
	return t
}

// Session is a signed-in device. Only a hash of the token is stored.
type Session struct {
	ID         uint `gorm:"primaryKey"`
	CreatedAt  time.Time
	UserID     uint      `gorm:"index;not null"`
	TokenHash  string    `gorm:"uniqueIndex;not null"`
	ExpiresAt  time.Time `gorm:"index;not null"`
	LastUsedAt time.Time
	// Kind is "web" for the dashboard or "extension" for the browser
	// extension, which can only use the extension routes.
	Kind string `gorm:"not null;default:web;index"`
}

// PasswordReset is a one-time link for setting a new password. Only a hash
// of the token is stored; the link is emailed to the account's address.
type PasswordReset struct {
	ID        uint `gorm:"primaryKey"`
	CreatedAt time.Time
	UserID    uint      `gorm:"index;not null"`
	TokenHash string    `gorm:"uniqueIndex;not null"`
	ExpiresAt time.Time `gorm:"index;not null"`
}

const (
	SessionWeb       = "web"
	SessionExtension = "extension"
)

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

// Education levels.
const (
	EduHighSchool = "high_school"
	EduAssociate  = "associate"
	EduBachelor   = "bachelor"
	EduMaster     = "master"
	EduDoctorate  = "doctorate"
	EduOther      = "other"
)

// When the user can start.
const (
	StartNow     = "immediately"
	Start2Weeks  = "2_weeks"
	Start1Month  = "1_month"
	Start2Months = "2_months"
	Start3Months = "3_months"
)

// Voluntary self-identification answers (US EEO questions). "decline" is
// always a valid choice; forms are answered exactly as the user chose.
const (
	SelfIDDecline = "decline"

	GenderMale      = "male"
	GenderFemale    = "female"
	GenderNonBinary = "non_binary"

	EthnicityHispanic  = "hispanic"
	EthnicityWhite     = "white"
	EthnicityBlack     = "black"
	EthnicityAsian     = "asian"
	EthnicityNative    = "native_american"
	EthnicityPacific   = "pacific_islander"
	EthnicityTwoOrMore = "two_or_more"

	VeteranNo  = "not_veteran"
	VeteranYes = "protected_veteran"

	DisabilityNo  = "no"
	DisabilityYes = "yes"
)

// Profile holds the details used to fill in job applications.
type Profile struct {
	UserID    uint      `gorm:"primaryKey" json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	FirstName     string `json:"first_name"`
	LastName      string `json:"last_name"`
	PreferredName string `json:"preferred_name"`
	Pronouns      string `json:"pronouns"`
	Phone         string `json:"phone"`
	AddressLine1  string `json:"address_line1"`
	AddressLine2  string `json:"address_line2"`
	City          string `json:"city"`
	State         string `json:"state"`
	PostalCode    string `json:"postal_code"`
	Country       string `json:"country"`

	DateOfBirth string `json:"date_of_birth"` // YYYY-MM-DD
	Citizenship string `json:"citizenship"`   // country of citizenship

	LinkedInURL  string `json:"linkedin_url"`
	GitHubURL    string `json:"github_url"`
	PortfolioURL string `json:"portfolio_url"`

	CurrentTitle    string `json:"current_title"`
	CurrentCompany  string `json:"current_company"`
	YearsExperience *int   `json:"years_experience"`
	EducationLevel  string `json:"education_level"` // see Edu* constants

	WorkAuthorization string `json:"work_authorization"` // see WorkAuth* constants
	NeedsSponsorship  *bool  `json:"needs_sponsorship"`
	WillingToRelocate *bool  `json:"willing_to_relocate"`

	TargetTitles      datatypes.JSONSlice[string] `gorm:"type:jsonb" json:"target_titles"`
	TargetLocations   datatypes.JSONSlice[string] `gorm:"type:jsonb" json:"target_locations"`
	RemotePreference  string                      `json:"remote_preference"` // see Remote* constants
	MinSalary         *int                        `json:"min_salary"`        // yearly, in SalaryCurrency
	SalaryCurrency    string                      `json:"salary_currency"`
	StartAvailability string                      `json:"start_availability"` // see Start* constants

	// Asked on Indian applications. CTC (cost to company) is yearly, in
	// SalaryCurrency. NoticePeriodDays is the notice the user must serve
	// (0: can join immediately); LastWorkingDay (YYYY-MM-DD) when serving it.
	NoticePeriodDays *int   `json:"notice_period_days"`
	ServingNotice    *bool  `json:"serving_notice"`
	LastWorkingDay   string `json:"last_working_day"`
	CurrentCTC       *int   `json:"current_ctc"`
	ExpectedCTC      *int   `json:"expected_ctc"`

	// Voluntary self-identification; see SelfID* constants.
	Gender     string `json:"gender"`
	Ethnicity  string `json:"ethnicity"`
	Veteran    string `json:"veteran"`
	Disability string `json:"disability"`
}

// Resume is one of the user's uploaded resumes (up to pick.MaxResumes).
// One is the default: it fills the profile and is used for jobs whose
// search doesn't pick another. CreatedAt is the upload time of the current
// file and keys background work, so a newer upload wins.
type Resume struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"uploaded_at"`
	UserID    uint      `gorm:"index:idx_resumes_user;not null" json:"-"`
	// Name tells the user's resumes apart, e.g. "Product manager".
	Name string `gorm:"not null;default:''" json:"name"`
	// IsDefault: at most one per user (a partial unique index). Gorm skips
	// false on create, so the column defaults to false.
	IsDefault   bool   `gorm:"not null;default:false" json:"is_default"`
	FileName    string `gorm:"not null" json:"file_name"`
	ContentType string `gorm:"not null" json:"content_type"`
	Size        int    `gorm:"not null" json:"size"`
	// The file is kept in the S3 bucket (FileKey, FileURL) when one is
	// configured, otherwise in Data. Read it with resume.Load.
	Data    []byte `gorm:"type:bytea" json:"-"`
	FileKey string `gorm:"not null;default:''" json:"-"`
	FileURL string `gorm:"not null;default:''" json:"-"`

	// The resume as read by Claude, used to tailor it for each job.
	ParseStatus string                        `json:"parse_status"` // parsing, ready, failed; empty without Claude
	ParseError  string                        `json:"parse_error,omitempty"`
	Parsed      datatypes.JSONType[ResumeDoc] `gorm:"type:jsonb;not null;default:'{}'" json:"parsed"`
}
