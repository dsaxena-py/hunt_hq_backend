package models

import (
	"time"

	"gorm.io/datatypes"
)

// College hunt, after applying: visa steps, scholarships and comparing offers.

// VisaChecklist is a student's progress on one country's student visa steps
// (colleges.VisaGuides). Items reuse ChecklistItem: "standard" steps come
// from the guide, "you" items are the student's own.
type VisaChecklist struct {
	ID        uint                               `gorm:"primaryKey" json:"-"`
	CreatedAt time.Time                          `json:"-"`
	UpdatedAt time.Time                          `json:"updated_at"`
	UserID    uint                               `gorm:"not null;uniqueIndex:idx_visa_user_country,priority:1" json:"-"`
	Country   string                             `gorm:"not null;uniqueIndex:idx_visa_user_country,priority:2" json:"country"`
	Items     datatypes.JSONSlice[ChecklistItem] `gorm:"type:jsonb;not null;default:'[]'" json:"items"`
}

// Scholarship statuses, in order.
const (
	ScholarshipResearching = "researching"
	ScholarshipApplying    = "applying"
	ScholarshipSubmitted   = "submitted"
	ScholarshipAwarded     = "awarded"
	ScholarshipRejected    = "rejected"
)

// ScholarshipStatuses lists every status.
var ScholarshipStatuses = []string{ScholarshipResearching, ScholarshipApplying, ScholarshipSubmitted, ScholarshipAwarded, ScholarshipRejected}

// Scholarship is funding the student is tracking.
type Scholarship struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	UserID    uint      `gorm:"not null;index" json:"-"`
	// ProgramID: the program it's tied to, if any (cleared when the program is removed).
	ProgramID *uint  `gorm:"index" json:"program_id"`
	Name      string `gorm:"not null" json:"name"`
	Provider  string `gorm:"not null;default:''" json:"provider"`
	Link      string `gorm:"not null;default:''" json:"link"`
	// Amount in Currency, per year or in total (Per: year, total).
	Amount   *int   `json:"amount"`
	Currency string `gorm:"not null;default:''" json:"currency"`
	Per      string `gorm:"not null;default:''" json:"per"`
	// Deadline: YYYY-MM-DD text or "".
	Deadline string     `gorm:"not null;default:''" json:"deadline"`
	Status   string     `gorm:"not null;default:'researching'" json:"status"`
	StatusAt *time.Time `json:"status_at"`
	Notes    string     `gorm:"type:text;not null;default:''" json:"notes"`
	// RemindedFor is the last deadline reminder sent ("2027-01-15:7").
	RemindedFor string `gorm:"not null;default:''" json:"-"`
}
