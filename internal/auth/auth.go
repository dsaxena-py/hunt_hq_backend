// Package auth handles accounts: password hashing, sessions and sign-in
// rate limiting.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const (
	SessionTTL = 30 * 24 * time.Hour
	// ExtensionTTL is how long the browser extension stays connected
	// without being used.
	ExtensionTTL = 180 * 24 * time.Hour
	// Sessions are extended when used, at most this often.
	sessionRefreshAfter = 24 * time.Hour

	MinPasswordLength = 8
	// bcrypt ignores bytes past 72.
	MaxPasswordBytes = 72
	bcryptCost       = 12
)

var (
	ErrEmailTaken         = errors.New("an account with this email already exists")
	ErrInvalidCredentials = errors.New("incorrect email or password")
	ErrInvalidSession     = errors.New("session expired or invalid")
)

// ValidationError is a user-facing problem with the input.
type ValidationError struct{ Msg string }

func (e ValidationError) Error() string { return e.Msg }

func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func ValidateEmail(email string) error {
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || !strings.Contains(email[strings.LastIndex(email, "@")+1:], ".") {
		return ValidationError{"enter a valid email address"}
	}
	return nil
}

func ValidatePassword(pw string) error {
	if utf8.RuneCountInString(pw) < MinPasswordLength {
		return ValidationError{"password must be at least 8 characters"}
	}
	if len(pw) > MaxPasswordBytes {
		return ValidationError{"password must be at most 72 bytes"}
	}
	return nil
}

func HashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcryptCost)
	return string(h), err
}

// dummyHash is compared against when an email doesn't exist, so sign-in
// takes the same time whether or not the account exists.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("not-a-real-password"), bcryptCost)

func CheckPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// NewToken returns a random session token and the hash stored for it.
func NewToken() (token, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, HashToken(token), nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

type Service struct {
	DB  *gorm.DB
	Now func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// SignUp creates a user with an empty profile and signs them in.
// The first account to sign up takes over data created before accounts
// existed (rows with user_id 0).
// SignUp creates an account. mode is what the user is hunting
// (models.ModeJobs or ModeCollege; anything else means Jobs).
func (s *Service) SignUp(ctx context.Context, email, password, firstName, lastName string, mode ...string) (*models.User, string, time.Time, error) {
	email = NormalizeEmail(email)
	if err := ValidateEmail(email); err != nil {
		return nil, "", time.Time{}, err
	}
	if err := ValidatePassword(password); err != nil {
		return nil, "", time.Time{}, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, "", time.Time{}, err
	}

	trialEnd := time.Now().AddDate(0, 0, models.TrialDays)
	user := &models.User{Email: email, PasswordHash: hash, TrialEndsAt: &trialEnd, Mode: models.ModeJobs}
	if len(mode) > 0 && mode[0] == models.ModeCollege {
		user.Mode = models.ModeCollege
	}
	var token string
	var expires time.Time
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var exists int64
		if err := tx.Model(&models.User{}).Where("email = ?", email).Count(&exists).Error; err != nil {
			return err
		}
		if exists > 0 {
			return ErrEmailTaken
		}
		if err := tx.Create(user).Error; err != nil {
			if strings.Contains(err.Error(), "duplicate key") {
				return ErrEmailTaken
			}
			return err
		}
		profile := models.Profile{
			UserID:    user.ID,
			FirstName: strings.TrimSpace(firstName),
			LastName:  strings.TrimSpace(lastName),
		}
		if err := tx.Create(&profile).Error; err != nil {
			return err
		}
		var users int64
		if err := tx.Model(&models.User{}).Count(&users).Error; err != nil {
			return err
		}
		if users == 1 {
			for _, m := range []any{&models.Job{}, &models.SearchQuery{}, &models.WorkdayCompany{}, &models.FetchRun{}} {
				if err := tx.Model(m).Where("user_id = 0").Update("user_id", user.ID).Error; err != nil {
					return err
				}
			}
		}
		token, expires, err = s.createSession(tx, user.ID)
		return err
	})
	if err != nil {
		return nil, "", time.Time{}, err
	}
	return user, token, expires, nil
}

// SignIn checks credentials and creates a new session.
func (s *Service) SignIn(ctx context.Context, email, password string) (*models.User, string, time.Time, error) {
	email = NormalizeEmail(email)
	var user models.User
	err := s.DB.WithContext(ctx).Where("email = ?", email).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return nil, "", time.Time{}, ErrInvalidCredentials
	}
	if err != nil {
		return nil, "", time.Time{}, err
	}
	if !CheckPassword(user.PasswordHash, password) {
		return nil, "", time.Time{}, ErrInvalidCredentials
	}
	token, expires, err := s.createSession(s.DB.WithContext(ctx), user.ID)
	if err != nil {
		return nil, "", time.Time{}, err
	}
	return &user, token, expires, nil
}

func (s *Service) createSession(db *gorm.DB, userID uint) (string, time.Time, error) {
	token, hash, err := NewToken()
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.now()
	sess := models.Session{UserID: userID, TokenHash: hash, ExpiresAt: now.Add(SessionTTL), LastUsedAt: now, Kind: models.SessionWeb}
	if err := db.Create(&sess).Error; err != nil {
		return "", time.Time{}, err
	}
	return token, sess.ExpiresAt, nil
}

// Authenticate returns the user for a dashboard session token, extending
// the session if it is in use. Extension tokens are rejected.
func (s *Service) Authenticate(ctx context.Context, token string) (*models.User, error) {
	return s.authenticate(ctx, token, models.SessionWeb)
}

// AuthenticateExtension returns the user for a browser extension token.
func (s *Service) AuthenticateExtension(ctx context.Context, token string) (*models.User, error) {
	return s.authenticate(ctx, token, models.SessionExtension)
}

// ConnectExtension creates a token for the browser extension, replacing
// any earlier one: a user has one connected extension at a time.
func (s *Service) ConnectExtension(ctx context.Context, userID uint) (string, error) {
	token, hash, err := NewToken()
	if err != nil {
		return "", err
	}
	now := s.now()
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ? AND kind = ?", userID, models.SessionExtension).Delete(&models.Session{}).Error; err != nil {
			return err
		}
		return tx.Create(&models.Session{UserID: userID, TokenHash: hash, ExpiresAt: now.Add(ExtensionTTL),
			LastUsedAt: now, Kind: models.SessionExtension}).Error
	})
	return token, err
}

// DisconnectExtension revokes the user's extension token.
func (s *Service) DisconnectExtension(ctx context.Context, userID uint) error {
	return s.DB.WithContext(ctx).Where("user_id = ? AND kind = ?", userID, models.SessionExtension).Delete(&models.Session{}).Error
}

// ExtensionStatus returns when the user's extension was last used, or nil
// if none is connected.
func (s *Service) ExtensionStatus(ctx context.Context, userID uint) (*time.Time, error) {
	var sess models.Session
	err := s.DB.WithContext(ctx).Where("user_id = ? AND kind = ? AND expires_at > ?", userID, models.SessionExtension, s.now()).
		Order("id DESC").First(&sess).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sess.LastUsedAt, nil
}

func (s *Service) authenticate(ctx context.Context, token, kind string) (*models.User, error) {
	if token == "" {
		return nil, ErrInvalidSession
	}
	db := s.DB.WithContext(ctx)
	var sess models.Session
	err := db.Where("token_hash = ?", HashToken(token)).First(&sess).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInvalidSession
	}
	if err != nil {
		return nil, err
	}
	if sess.Kind != kind && !(kind == models.SessionWeb && sess.Kind == "") {
		return nil, ErrInvalidSession
	}
	now := s.now()
	if now.After(sess.ExpiresAt) {
		db.Delete(&sess)
		return nil, ErrInvalidSession
	}
	var user models.User
	if err := db.First(&user, sess.UserID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInvalidSession
		}
		return nil, err
	}
	ttl, refresh := SessionTTL, sessionRefreshAfter
	if kind == models.SessionExtension {
		// Shown as "last used" on the extension page, so keep it fresher.
		ttl, refresh = ExtensionTTL, time.Hour
	}
	if now.Sub(sess.LastUsedAt) > refresh {
		db.Model(&sess).Updates(map[string]any{"last_used_at": now, "expires_at": now.Add(ttl)})
	}
	return &user, nil
}

// SignOut deletes the session for a token.
func (s *Service) SignOut(ctx context.Context, token string) error {
	return s.DB.WithContext(ctx).Where("token_hash = ?", HashToken(token)).Delete(&models.Session{}).Error
}

// DeleteExpiredSessions removes sessions past their expiry.
func (s *Service) DeleteExpiredSessions(ctx context.Context) error {
	return s.DB.WithContext(ctx).Where("expires_at < ?", s.now()).Delete(&models.Session{}).Error
}
