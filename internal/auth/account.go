package auth

import (
	"context"
	"errors"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

// ResetTTL is how long a password reset link works.
const ResetTTL = time.Hour

var (
	ErrInvalidReset  = errors.New("this reset link is invalid or has expired; ask for a new one")
	ErrWrongPassword = errors.New("incorrect password")
)

// RequestPasswordReset creates a reset token for the account with this
// email, replacing any earlier one. It returns an empty token (and no
// error) when there is no such account, so callers can answer the same
// either way.
func (s *Service) RequestPasswordReset(ctx context.Context, email string) (user *models.User, token string, err error) {
	email = NormalizeEmail(email)
	if ValidateEmail(email) != nil {
		return nil, "", nil
	}
	var u models.User
	err = s.DB.WithContext(ctx).Where("email = ?", email).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	token, hash, err := NewToken()
	if err != nil {
		return nil, "", err
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", u.ID).Delete(&models.PasswordReset{}).Error; err != nil {
			return err
		}
		return tx.Create(&models.PasswordReset{UserID: u.ID, TokenHash: hash, ExpiresAt: s.now().Add(ResetTTL)}).Error
	})
	if err != nil {
		return nil, "", err
	}
	return &u, token, nil
}

// CheckPasswordReset reports whether a reset token can still be used.
func (s *Service) CheckPasswordReset(ctx context.Context, token string) error {
	if token == "" {
		return ErrInvalidReset
	}
	var r models.PasswordReset
	err := s.DB.WithContext(ctx).Where("token_hash = ? AND expires_at > ?", HashToken(token), s.now()).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrInvalidReset
	}
	return err
}

// ResetPassword sets a new password with a reset token, signs the user out
// everywhere (the browser extension included) and signs them in afresh.
func (s *Service) ResetPassword(ctx context.Context, token, password string) (*models.User, string, time.Time, error) {
	if token == "" {
		return nil, "", time.Time{}, ErrInvalidReset
	}
	if err := ValidatePassword(password); err != nil {
		return nil, "", time.Time{}, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, "", time.Time{}, err
	}
	var user models.User
	var session string
	var expires time.Time
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var r models.PasswordReset
		// Deleting the token claims it, so a link works once even if
		// used twice at the same moment.
		res := tx.Where("token_hash = ? AND expires_at > ?", HashToken(token), s.now()).First(&r)
		if errors.Is(res.Error, gorm.ErrRecordNotFound) {
			return ErrInvalidReset
		}
		if res.Error != nil {
			return res.Error
		}
		del := tx.Where("id = ?", r.ID).Delete(&models.PasswordReset{})
		if del.Error != nil {
			return del.Error
		}
		if del.RowsAffected == 0 {
			return ErrInvalidReset
		}
		if err := tx.First(&user, r.UserID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInvalidReset
			}
			return err
		}
		if err := tx.Model(&user).Update("password_hash", hash).Error; err != nil {
			return err
		}
		for _, m := range []any{&models.Session{}, &models.PasswordReset{}} {
			if err := tx.Where("user_id = ?", user.ID).Delete(m).Error; err != nil {
				return err
			}
		}
		session, expires, err = s.createSession(tx, user.ID)
		return err
	})
	if err != nil {
		return nil, "", time.Time{}, err
	}
	return &user, session, expires, nil
}

// DeleteExpiredResets removes reset tokens past their expiry.
func (s *Service) DeleteExpiredResets(ctx context.Context) error {
	return s.DB.WithContext(ctx).Where("expires_at < ?", s.now()).Delete(&models.PasswordReset{}).Error
}

// userTables are the tables with rows that belong to one user, deleted with
// the account. Keep it in step with models.All (TestUserTablesCoverModels).
func userTables() []any {
	return []any{
		&models.Alert{},
		&models.Avatar{},
		&models.CollegeProfile{},
		&models.VisaChecklist{},
		&models.Scholarship{},
		&models.CatalogRead{},
		&models.LetterRequest{},
		&models.Recommender{},
		&models.CollegeEssay{},
		&models.CollegeProgram{},
		&models.QuotaUse{},
		&models.Payment{},
		&models.PromoRedemption{},
		&models.RegionRequest{},
		&models.HiddenCompany{},
		&models.SavedAnswer{},
		&models.OPTPlan{},
		&models.MockInterview{},
		&models.Offer{},
		&models.ClaudeUsage{},
		&models.ExpiredJob{},
		&models.InterviewPrep{},
		&models.WatchedCompany{},
		&models.TrialExtensionRequest{},
		&models.ResumeReview{},
		&models.Application{},
		&models.Resume{},
		&models.Profile{},
		&models.FetchRun{},
		&models.WorkdayCompany{},
		&models.SearchQuery{},
		&models.Job{},
		&models.PasswordReset{},
		&models.Session{},
	}
}

// DeleteAccount deletes the user and everything that belongs to them, after
// checking their password. It can't be undone.
func (s *Service) DeleteAccount(ctx context.Context, userID uint, password string) error {
	var user models.User
	if err := s.DB.WithContext(ctx).First(&user, userID).Error; err != nil {
		return err
	}
	if !CheckPassword(user.PasswordHash, password) {
		return ErrWrongPassword
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, m := range userTables() {
			if err := tx.Where("user_id = ?", userID).Delete(m).Error; err != nil {
				return err
			}
		}
		return tx.Delete(&models.User{}, userID).Error
	})
}
