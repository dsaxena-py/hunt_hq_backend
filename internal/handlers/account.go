package handlers

import (
	"context"
	"errors"
	"fmt"
	"html"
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
		msg := h.resetEmail(c.Request.Context(), user, token)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := h.Mail.Send(ctx, msg); err != nil {
				log.Printf("password reset email for user %d: %v", user.ID, err)
			}
		}()
	}
	accepted()
}

func (h *AccountHandler) resetEmail(ctx context.Context, user *models.User, token string) mail.Message {
	link := h.AppURL + "/reset-password?token=" + url.QueryEscape(token)
	var p models.Profile
	h.Auth.DB.WithContext(ctx).Select("first_name").Where("user_id = ?", user.ID).First(&p)
	hi := "Hi,"
	if p.FirstName != "" {
		hi = "Hi " + p.FirstName + ","
	}
	mins := strconv.Itoa(int(auth.ResetTTL / time.Minute))
	text := fmt.Sprintf(`%s

Someone asked to reset the password for your Hunt HQ account. To choose a new one, open this link within %s minutes:

%s

Setting a new password signs you out everywhere, the browser extension included.

If you didn't ask for this, ignore this email: your password stays the same.

Hunt HQ
`, hi, mins, link)
	esc := html.EscapeString
	htmlBody := fmt.Sprintf(`<!doctype html>
<html><body style="margin:0;padding:24px;background:#f6f3ee;font-family:-apple-system,Segoe UI,Helvetica,Arial,sans-serif;color:#292524">
<div style="max-width:480px;margin:0 auto;background:#fffdf9;border:1px solid #e7e2da;border-radius:16px;padding:32px">
<p style="margin:0 0 24px;font-family:Georgia,serif;font-size:22px">Hunt HQ</p>
<p style="margin:0 0 16px">%s</p>
<p style="margin:0 0 24px;line-height:1.5">Someone asked to reset the password for your Hunt HQ account. To choose a new one, use this button within %s minutes.</p>
<p style="margin:0 0 24px"><a href="%s" style="display:inline-block;background:#292524;color:#fffdf9;text-decoration:none;padding:12px 22px;border-radius:999px;font-weight:600">Choose a new password</a></p>
<p style="margin:0 0 16px;font-size:13px;line-height:1.5;color:#78716c">Setting a new password signs you out everywhere, the browser extension included. If you didn't ask for this, ignore this email: your password stays the same.</p>
<p style="margin:0;font-size:12px;color:#a8a29e;word-break:break-all">Button not working? Paste this into your browser: %s</p>
</div></body></html>`, esc(hi), mins, esc(link), esc(link))
	return mail.Message{To: user.Email, Subject: "Reset your Hunt HQ password", Text: text, HTML: htmlBody}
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
	switch err := h.Auth.DeleteAccount(c.Request.Context(), u.ID, req.Password); {
	case errors.Is(err, auth.ErrWrongPassword):
		// 403, not 401: a 401 would sign the dashboard out.
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
	case err != nil:
		dbError(c, err)
	default:
		c.Status(http.StatusNoContent)
	}
}
