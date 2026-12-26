package models

import (
	"time"

	"gorm.io/datatypes"
)

// ResumeDoc is a resume read into sections. It is what the AI extracts from
// the uploaded file and what tailored resumes are rendered from.
type ResumeDoc struct {
	Name           string          `json:"name"`
	Headline       string          `json:"headline"` // e.g. "Senior Frontend Engineer"
	Email          string          `json:"email"`
	Phone          string          `json:"phone"`
	Location       string          `json:"location"`
	Links          []string        `json:"links"`
	Summary        string          `json:"summary"`
	Skills         []string        `json:"skills"`
	Experience     []ResumeRole    `json:"experience"`
	Education      []ResumeSchool  `json:"education"`
	Projects       []ResumeProject `json:"projects"`
	Certifications []string        `json:"certifications"`
}

type ResumeRole struct {
	Title    string   `json:"title"`
	Company  string   `json:"company"`
	Location string   `json:"location"`
	Start    string   `json:"start"` // as written, e.g. "Jan 2022"
	End      string   `json:"end"`   // "Present" for a current role
	Bullets  []string `json:"bullets"`
}

type ResumeSchool struct {
	School  string   `json:"school"`
	Degree  string   `json:"degree"`
	Field   string   `json:"field"`
	Start   string   `json:"start"`
	End     string   `json:"end"`
	Details []string `json:"details"`
}

type ResumeProject struct {
	Name    string   `json:"name"`
	Link    string   `json:"link"`
	Bullets []string `json:"bullets"`
}

// ResumeFacts are profile details found in the resume, used to fill in empty
// profile fields. Empty strings mean not found.
type ResumeFacts struct {
	FirstName       string `json:"first_name"`
	LastName        string `json:"last_name"`
	Phone           string `json:"phone"`
	City            string `json:"city"`
	State           string `json:"state"`
	Country         string `json:"country"`
	LinkedInURL     string `json:"linkedin_url"`
	GitHubURL       string `json:"github_url"`
	PortfolioURL    string `json:"portfolio_url"`
	CurrentTitle    string `json:"current_title"`
	CurrentCompany  string `json:"current_company"`
	YearsExperience string `json:"years_experience"` // whole years, as digits
}

// Resume parse statuses.
const (
	ResumeParsing = "parsing"
	ResumeParsed  = "ready"
	ResumeFailed  = "failed"
)

// Resume review statuses.
const (
	ReviewAnalyzing = "analyzing"
	ReviewReady     = "ready"
	ReviewFailed    = "failed"
)

// MissingSkill is something the job asks for that the resume doesn't show.
type MissingSkill struct {
	Skill      string `json:"skill"`
	Evidence   string `json:"evidence"`   // short quote from the job description
	Importance string `json:"importance"` // required, preferred
}

// MaxSkills is the most skills a tailored resume lists.
const MaxSkills = 25

// SkillRank is how relevant one of the resume's skills is to the job.
type SkillRank struct {
	Skill     string `json:"skill"`
	Relevance string `json:"relevance"` // high, medium, low
	Reason    string `json:"reason"`
}

// BulletEdit rewords one existing resume bullet toward the job, keeping its facts.
type BulletEdit struct {
	ID         string `json:"id"`
	Experience int    `json:"experience"` // index into ResumeDoc.Experience
	Bullet     int    `json:"bullet"`     // index into that role's Bullets
	Original   string `json:"original"`
	Suggested  string `json:"suggested"`
	Reason     string `json:"reason"`
}

// ReviewAnalysis is the AI's comparison of a resume with one job.
type ReviewAnalysis struct {
	Score            int            `json:"score"` // 0-100
	Verdict          string         `json:"verdict"`
	Matched          []string       `json:"matched"`
	Missing          []MissingSkill `json:"missing"`
	SkillRanks       []SkillRank    `json:"skill_ranks"` // every skill on the resume
	BulletEdits      []BulletEdit   `json:"bullet_edits"`
	SummarySuggested string         `json:"summary_suggested"`
	SummaryReason    string         `json:"summary_reason"`
	Tips             []string       `json:"tips"`
}

// ReviewSelection is what the user chose to apply to their resume for this job.
type ReviewSelection struct {
	AddSkills []string `json:"add_skills"` // only skills the user confirmed they have
	// RemoveSkills are resume skills left off, to stay within MaxSkills.
	RemoveSkills []string `json:"remove_skills"`
	BulletIDs    []string `json:"bullet_ids"`
	UseSummary   bool     `json:"use_summary"`
}

// ResumeReview is a resume checked against one job, and the user's choices.
type ResumeReview struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"not null;uniqueIndex:idx_review_user_job,priority:1" json:"-"`
	JobID     uint      `gorm:"not null;uniqueIndex:idx_review_user_job,priority:2" json:"job_id"`
	Job       *Job      `gorm:"constraint:OnDelete:CASCADE" json:"-"`

	Status string `gorm:"not null" json:"status"`
	Error  string `json:"error,omitempty"`
	// ResumeVersion is the upload time of the resume that was checked.
	ResumeVersion time.Time                           `json:"resume_version"`
	Analysis      datatypes.JSONType[ReviewAnalysis]  `gorm:"type:jsonb;not null;default:'{}'" json:"analysis"`
	Selection     datatypes.JSONType[ReviewSelection] `gorm:"type:jsonb;not null;default:'{}'" json:"selection"`
}
