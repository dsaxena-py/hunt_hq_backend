package models

import "time"

// QuotaUse is one use of a counted feature (a resume check, an interview
// prep, a resume read), recorded when the request is accepted. Plans allow
// a number of these per period (internal/plans).
type QuotaUse struct {
	ID        uint      `gorm:"primaryKey"`
	CreatedAt time.Time `gorm:"index:idx_quota_user_kind_time,priority:3"`
	UserID    uint      `gorm:"index:idx_quota_user_kind_time,priority:1;not null"`
	Kind      string    `gorm:"index:idx_quota_user_kind_time,priority:2;not null"`
}

// Payment statuses.
const (
	PaymentPaid     = "paid"
	PaymentRefunded = "refunded"
)

// Payment is a completed Stripe Checkout: a one-time pass (India) or the
// start of a subscription (US). The unique session ID makes webhook
// deliveries idempotent.
type Payment struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UserID    uint      `gorm:"index;not null" json:"-"`
	// Stripe Checkout Session ID.
	SessionID string `gorm:"uniqueIndex;not null" json:"-"`
	Plan      string `gorm:"not null" json:"plan"`
	Months    int    `gorm:"not null" json:"months"`
	Renews    bool   `gorm:"not null;default:false" json:"renews"`
	// Amount in the currency's smallest unit (cents, paise).
	Amount   int64  `gorm:"not null" json:"amount"`
	Currency string `gorm:"not null" json:"currency"`
	Status   string `gorm:"not null" json:"status"`
	// Why a payment was refunded, for the user.
	Note string `gorm:"not null;default:''" json:"note,omitempty"`
}

// PromoCode gives a free trial on a subscription (US plans): the card is
// taken at checkout and the first charge comes after TrialDays. Admins
// create them (/admin/promo-codes).
type PromoCode struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	// Code is stored in upper case; users can type it in any case.
	Code      string     `gorm:"uniqueIndex;not null" json:"code"`
	TrialDays int        `gorm:"not null" json:"trial_days"`
	MaxUses   int        `gorm:"not null;default:0" json:"max_uses"` // 0: no limit
	ExpiresAt *time.Time `json:"expires_at"`
	Active    bool       `gorm:"not null" json:"active"`
	Note      string     `gorm:"not null;default:''" json:"note"`
}

// PromoRedemption is a promo code used for a completed checkout. Each user
// can use a code once.
type PromoRedemption struct {
	ID          uint `gorm:"primaryKey"`
	CreatedAt   time.Time
	PromoCodeID uint   `gorm:"uniqueIndex:idx_promo_user;not null"`
	UserID      uint   `gorm:"uniqueIndex:idx_promo_user;not null"`
	SessionID   string `gorm:"uniqueIndex;not null"`
}

// RegionRequest asks for Hunt HQ to open in the user's country.
type RegionRequest struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UserID    uint      `gorm:"uniqueIndex;not null" json:"-"`
	Country   string    `gorm:"index;not null" json:"country"` // two-letter code, or what the user typed
	Note      string    `gorm:"not null;default:''" json:"note"`
}
