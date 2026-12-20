package handlers

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/auth"
	"github.com/dsaxena-py/hunt_hq_backend/internal/mail"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
)

type AuthHandler struct {
	Auth               *auth.Service
	SignupsEnabled     bool
	SignInIPLimiter    *auth.Limiter // sign-in attempts per client IP
	SignInEmailLimiter *auth.Limiter // sign-in attempts per email
	SignUpLimiter      *auth.Limiter // sign-ups per client IP

	Mail   mail.Sender // sends the welcome email; nil sends none
	AppURL string
}

type sessionResponse struct {
	Token     string       `json:"token"`
	ExpiresAt time.Time    `json:"expires_at"`
	User      *models.User `json:"user"`
	// HasResume: the user has uploaded a resume.
	HasResume bool `json:"has_resume"`
	// Onboarded tells the dashboard whether to send the user to their
	// mode's onboarding (a resume for Jobs, a College profile for College).
	Onboarded bool `json:"onboarded"`
}

func (h *AuthHandler) hasResume(c *gin.Context, userID uint) bool {
	var n int64
	h.Auth.DB.WithContext(c.Request.Context()).Model(&models.Resume{}).Where("user_id = ?", userID).Count(&n)
	return n > 0
}

type signUpRequest struct {
	Email     string `json:"email"`
	Password  string `json:"password"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	// Mode: "jobs" (default) or "college".
	Mode string `json:"mode"`
}

func (h *AuthHandler) SignUp(c *gin.Context) {
	if !h.SignupsEnabled {
		c.JSON(http.StatusForbidden, gin.H{"error": "sign-ups are closed"})
		return
	}
	if h.SignUpLimiter != nil && !h.SignUpLimiter.Allow(c.ClientIP()) {
		tooMany(c)
		return
	}
	var req signUpRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request")
		return
	}
	user, token, expires, err := h.Auth.SignUp(c.Request.Context(), req.Email, req.Password, req.FirstName, req.LastName, req.Mode)
	var verr auth.ValidationError
	switch {
	case errors.As(err, &verr):
		badRequest(c, verr.Msg)
	case errors.Is(err, auth.ErrEmailTaken):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case err != nil:
		dbError(c, err)
	default:
		if user.TrialEndsAt != nil {
			if msg, err := mail.WelcomeEmail(h.AppURL, user.Email, req.FirstName, models.TrialDays, *user.TrialEndsAt, user.Mode); err != nil {
				log.Printf("welcome email for user %d: %v", user.ID, err)
			} else {
				sendLater(h.Mail, msg, "welcome", user.ID)
			}
		}
		c.JSON(http.StatusCreated, sessionResponse{Token: token, ExpiresAt: expires, User: user})
	}
}

type signInRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (h *AuthHandler) SignIn(c *gin.Context) {
	var req signInRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request")
		return
	}
	if (h.SignInIPLimiter != nil && !h.SignInIPLimiter.Allow(c.ClientIP())) ||
		(h.SignInEmailLimiter != nil && !h.SignInEmailLimiter.Allow(auth.NormalizeEmail(req.Email))) {
		tooMany(c)
		return
	}
	user, token, expires, err := h.Auth.SignIn(c.Request.Context(), req.Email, req.Password)
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
	case err != nil:
		dbError(c, err)
	default:
		c.JSON(http.StatusOK, sessionResponse{Token: token, ExpiresAt: expires, User: user, HasResume: h.hasResume(c, user.ID),
			Onboarded: onboarded(h.Auth.DB.WithContext(c.Request.Context()), user.ID, user.Mode)})
	}
}

// SignOut ends the current session. Requires auth.
func (h *AuthHandler) SignOut(c *gin.Context) {
	if err := h.Auth.SignOut(c.Request.Context(), BearerToken(c)); err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Me returns the signed-in user. Requires auth.
func (h *AuthHandler) Me(c *gin.Context) {
	u := currentUser(c)
	c.JSON(http.StatusOK, gin.H{"user": u, "has_resume": h.hasResume(c, u.ID),
		"onboarded": onboarded(h.Auth.DB.WithContext(c.Request.Context()), u.ID, u.Mode)})
}

// BearerToken returns the token from "Authorization: Bearer <token>".
func BearerToken(c *gin.Context) string {
	t, _ := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	return strings.TrimSpace(t)
}

func tooMany(c *gin.Context) {
	c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many attempts, try again in a few minutes"})
}
