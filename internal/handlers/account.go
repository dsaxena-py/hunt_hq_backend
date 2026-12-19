package handlers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/auth"
	"github.com/dsaxena-py/hunt_hq_backend/internal/mail"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
)

// AccountHandler covers forgotten passwords and deleting an account.
type AccountHandler struct {
	Auth   *auth.Service
	Mail   mail.Sender
	AppURL string // the dashboard, for the link in the reset email

	ForgotIPLimiter    *auth.Limiter // reset emails asked for, per client IP
	ForgotEmailLimiter *auth.Limiter // reset emails sent, per address
	ResetIPLimiter     *auth.Limiter // reset attempts per client IP
	DeleteLimiter      *auth.Limiter // delete attempts per user
	// CancelBilling ends the user's subscription before the account goes.
	CancelBilling func(ctx context.Context, u *models.User) error
	// RemoveFiles deletes the user's stored files once the account is gone.
	RemoveFiles func(ctx context.Context, userID uint) error
}

type forgotRequest struct {
	Email string `json:"email"`
}

// ForgotPassword emails a reset link if an account has this address. It
// answers the same whether or not one does.
func (h *AccountHandler) ForgotPassword(c *gin.Context) {
	var req forgotRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request")
		return
	}
	email := auth.NormalizeEmail(req.Email)
	if err := auth.ValidateEmail(email); err != nil {
		badRequest(c, err.Error())
		return
	}
	if h.ForgotIPLimiter != nil && !h.ForgotIPLimiter.Allow(c.ClientIP()) {
		tooMany(c)
		return
	}
	accepted := func() { c.JSON(http.StatusAccepted, gin.H{"ok": true}) }
	// Past the per-address limit, quietly send nothing: an error here would
	// tell the caller that the address has an account.
	if h.ForgotEmailLimiter != nil && !h.ForgotEmailLimiter.Allow(email) {
		accepted()
		return
	}
	user, token, err := h.Auth.RequestPasswordReset(c.Request.Context(), email)
	if err != nil {
		dbError(c, err)
		return
	}
	if token != "" {
		msg, err := h.resetEmail(c.Request.Context(), user, token)
		if err != nil {
			dbError(c, err)
			return
		}
		sendLater(h.Mail, msg, "password reset", user.ID)
	}
	accepted()
}

func (h *AccountHandler) resetEmail(ctx context.Context, user *models.User, token string) (mail.Message, error) {
	link := h.AppURL + "/reset-password?token=" + url.QueryEscape(token)
	return mail.ResetEmail(h.AppURL, user.Email, firstName(ctx, h.Auth, user.ID), link, auth.ResetTTL)
}

// firstName is the name the user gave, for greetings ("" if none).
func firstName(ctx context.Context, a *auth.Service, userID uint) string {
	var p models.Profile
	a.DB.WithContext(ctx).Select("first_name").Where("user_id = ?", userID).First(&p)
	return p.FirstName
}

// sendLater sends an email in the background, so a slow mail server never
// holds up the request. Failures are logged without the message's links.
func sendLater(sender mail.Sender, msg mail.Message, what string, userID uint) {
	if sender == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := sender.Send(ctx, msg); err != nil {
			log.Printf("%s email for user %d: %v", what, userID, err)
		}
	}()
}

type tokenRequest struct {
	Token string `json:"token"`
}

// CheckReset tells the reset page whether its link still works.
func (h *AccountHandler) CheckReset(c *gin.Context) {
	var req tokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request")
		return
	}
	if h.ResetIPLimiter != nil && !h.ResetIPLimiter.Allow(c.ClientIP()) {
		tooMany(c)
		return
	}
	switch err := h.Auth.CheckPasswordReset(c.Request.Context(), req.Token); {
	case errors.Is(err, auth.ErrInvalidReset):
		c.JSON(http.StatusGone, gin.H{"error": err.Error()})
	case err != nil:
		dbError(c, err)
	default:
		c.Status(http.StatusNoContent)
	}
}

type resetRequest struct {
	Token    string `json:"token"`
	Password string `json:"password"`
}

// ResetPassword sets a new password from an emailed link and signs the
// user in.
func (h *AccountHandler) ResetPassword(c *gin.Context) {
	var req resetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request")
		return
	}
	if h.ResetIPLimiter != nil && !h.ResetIPLimiter.Allow(c.ClientIP()) {
		tooMany(c)
		return
	}
	user, token, expires, err := h.Auth.ResetPassword(c.Request.Context(), req.Token, req.Password)
	var verr auth.ValidationError
	switch {
	case errors.As(err, &verr):
		badRequest(c, verr.Msg)
	case errors.Is(err, auth.ErrInvalidReset):
		c.JSON(http.StatusGone, gin.H{"error": err.Error()})
	case err != nil:
		dbError(c, err)
	default:
		var n int64
		h.Auth.DB.WithContext(c.Request.Context()).Model(&models.Resume{}).Where("user_id = ?", user.ID).Count(&n)
		c.JSON(http.StatusOK, sessionResponse{Token: token, ExpiresAt: expires, User: user, HasResume: n > 0})
	}
}

type deleteAccountRequest struct {
	Password string `json:"password"`
}

// DeleteAccount deletes the signed-in user's account and all their data,
// after they confirm their password. Requires auth.
func (h *AccountHandler) DeleteAccount(c *gin.Context) {
	var req deleteAccountRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request")
		return
	}
	u := currentUser(c)
	if h.DeleteLimiter != nil && !h.DeleteLimiter.Allow(strconv.FormatUint(uint64(u.ID), 10)) {
		tooMany(c)
		return
	}
	// A subscription is canceled first, so nobody is billed for a deleted
	// account. Check the password before touching it.
	if h.CancelBilling != nil && auth.CheckPassword(u.PasswordHash, req.Password) {
		if err := h.CancelBilling(c.Request.Context(), u); err != nil {
			c.Error(err)
			c.JSON(http.StatusBadGateway, gin.H{"error": "Your subscription couldn't be canceled, so the account wasn't deleted. Try again in a minute."})
			return
		}
	}
	switch err := h.Auth.DeleteAccount(c.Request.Context(), u.ID, req.Password); {
	case errors.Is(err, auth.ErrWrongPassword):
		// 403, not 401: a 401 would sign the dashboard out.
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
	case err != nil:
		dbError(c, err)
	default:
		if h.RemoveFiles != nil {
			if err := h.RemoveFiles(c.Request.Context(), u.ID); err != nil {
				log.Printf("delete account %d: files: %v", u.ID, err)
			}
		}
		c.Status(http.StatusNoContent)
	}
}
