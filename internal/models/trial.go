package models

import "time"

// Trial extension request statuses.
const (
	TrialRequestPending  = "pending"
	TrialRequestApproved = "approved"
	TrialRequestDeclined = "declined"
)

const (
	// TrialAskWindow: users can ask for more time this close to the end of
	// their trial, or after it.
	TrialAskWindow = 3 * 24 * time.Hour
	// MaxTrialRequests is how many extensions one account can ask for.
	MaxTrialRequests = 3
)

// TrialExtensionRequest is a user asking for a longer free trial. An admin
// approves (adding Days) or declines it.
type TrialExtensionRequest struct {
	ID        uint       `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	UserID    uint       `gorm:"index;not null" json:"-"`
	Reason    string     `gorm:"not null;default:''" json:"reason"`
	Status    string     `gorm:"not null;default:pending;index" json:"status"`
	Days      int        `gorm:"not null;default:0" json:"days"`      // added when approved
	Response  string     `gorm:"not null;default:''" json:"response"` // admin's note to the user
	DecidedAt *time.Time `json:"decided_at"`
}

// CanAskForTrial reports whether the user may ask for an extension now,
// and if not, why. reqs are the user's earlier requests.
func CanAskForTrial(u User, reqs []TrialExtensionRequest, now time.Time) (bool, string) {
	for _, r := range reqs {
		if r.Status == TrialRequestPending {
			return false, "Your request is waiting for a reply."
		}
	}
	if len(reqs) >= MaxTrialRequests {
		return false, "You've asked for the most extensions an account can have."
	}
	if t := u.TrialAt(now); t.Active && t.EndsAt.Sub(now) > TrialAskWindow {
		return false, "You can ask for more time in the last 3 days of your trial."
	}
	return true, ""
}
