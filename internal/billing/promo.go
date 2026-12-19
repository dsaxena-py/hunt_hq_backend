package billing

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// PromoTrialDays is a new code's free days when the admin doesn't say.
const PromoTrialDays = 14

// NormalizeCode is a code as stored: upper case, letters, digits, - and _.
// "" when it has anything else or is too long.
func NormalizeCode(code string) string {
	c := strings.ToUpper(strings.TrimSpace(code))
	if c == "" || len(c) > 40 {
		return ""
	}
	for _, r := range c {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return ""
		}
	}
	return c
}

// Promo checks that the user can use a code now and returns it. Problems
// come back as a UserError for the user to read.
func (s *Service) Promo(ctx context.Context, userID uint, code string) (*models.PromoCode, error) {
	c := NormalizeCode(code)
	if c == "" {
		return nil, UserError{"That promo code isn't valid."}
	}
	db := s.DB.WithContext(ctx)
	var p models.PromoCode
	if err := db.Where("code = ?", c).First(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, UserError{"That promo code isn't valid."}
		}
		return nil, err
	}
	if !p.Active {
		return nil, UserError{"That promo code isn't valid."}
	}
	if p.ExpiresAt != nil && !p.ExpiresAt.After(time.Now()) {
		return nil, UserError{"That promo code has expired."}
	}
	var mine int64
	if err := db.Model(&models.PromoRedemption{}).Where("promo_code_id = ? AND user_id = ?", p.ID, userID).Count(&mine).Error; err != nil {
		return nil, err
	}
	if mine > 0 {
		return nil, UserError{"You've already used this promo code."}
	}
	if p.MaxUses > 0 {
		var used int64
		if err := db.Model(&models.PromoRedemption{}).Where("promo_code_id = ?", p.ID).Count(&used).Error; err != nil {
			return nil, err
		}
		if used >= int64(p.MaxUses) {
			return nil, UserError{"That promo code has been used up."}
		}
	}
	return &p, nil
}
