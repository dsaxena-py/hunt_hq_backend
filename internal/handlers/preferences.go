package handlers

import (
	"context"
	"net/http"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/companies"
	"github.com/dsaxena-py/hunt_hq_backend/internal/digest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/followup"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/reminders"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// PreferencesHandler serves the user's board and email settings and their
// hidden companies.
type PreferencesHandler struct {
	DB *gorm.DB
}

type preferences struct {
	DigestEmail  bool `json:"digest_email"`
	CheckinEmail bool `json:"checkin_email"`
	// DeadlineEmail: College hunt's deadline reminders.
	DeadlineEmail bool                   `json:"deadline_email"`
	HideStaffing  bool                   `json:"hide_staffing"`
	Hidden        []models.HiddenCompany `json:"hidden_companies"`
}

func (h *PreferencesHandler) load(ctx context.Context, userID uint) (*preferences, error) {
	var u models.User
	if err := h.DB.WithContext(ctx).Select("digest_email", "checkin_email", "deadline_email", "hide_staffing").First(&u, userID).Error; err != nil {
		return nil, err
	}
	p := &preferences{DigestEmail: u.DigestEmail, CheckinEmail: u.CheckinEmail, DeadlineEmail: u.DeadlineEmail, HideStaffing: u.HideStaffing, Hidden: []models.HiddenCompany{}}
	err := h.DB.WithContext(ctx).Where("user_id = ?", userID).Order("lower(name)").Find(&p.Hidden).Error
	return p, err
}

// Get: GET /preferences
func (h *PreferencesHandler) Get(c *gin.Context) {
	p, err := h.load(c.Request.Context(), uid(c))
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, p)
}

// Update: PATCH /preferences {digest_email?, checkin_email?, deadline_email?, hide_staffing?}
func (h *PreferencesHandler) Update(c *gin.Context) {
	var req struct {
		DigestEmail   *bool `json:"digest_email"`
		CheckinEmail  *bool `json:"checkin_email"`
		DeadlineEmail *bool `json:"deadline_email"`
		HideStaffing  *bool `json:"hide_staffing"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request")
		return
	}
	set := map[string]any{}
	if req.DigestEmail != nil {
		set["digest_email"] = *req.DigestEmail
	}
	if req.CheckinEmail != nil {
		set["checkin_email"] = *req.CheckinEmail
	}
	if req.DeadlineEmail != nil {
		set["deadline_email"] = *req.DeadlineEmail
	}
	if req.HideStaffing != nil {
		set["hide_staffing"] = *req.HideStaffing
	}
	if len(set) > 0 {
		if err := h.DB.WithContext(c.Request.Context()).Model(&models.User{}).Where("id = ?", uid(c)).Updates(set).Error; err != nil {
			dbError(c, err)
			return
		}
	}
	h.Get(c)
}

// MaxHidden caps a user's hidden companies.
const MaxHidden = 500

// Hide: POST /hidden-companies {name} or {job_id} (hide that job's company).
func (h *PreferencesHandler) Hide(c *gin.Context) {
	var req struct {
		Name  string `json:"name"`
		JobID uint   `json:"job_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request")
		return
	}
	ctx := c.Request.Context()
	name := strings.TrimSpace(req.Name)
	if req.JobID != 0 {
		var j models.Job
		if err := h.DB.WithContext(ctx).Select("company").Where("user_id = ?", uid(c)).First(&j, req.JobID).Error; err != nil {
			dbError(c, err)
			return
		}
		name = j.Company
	}
	if name == "" || len(name) > 200 {
		badRequest(c, "enter a company name (up to 200 characters)")
		return
	}
	var n int64
	if err := h.DB.WithContext(ctx).Model(&models.HiddenCompany{}).Where("user_id = ?", uid(c)).Count(&n).Error; err != nil {
		dbError(c, err)
		return
	}
	if n >= MaxHidden {
		badRequest(c, "you can hide up to 500 companies; show one again first")
		return
	}
	hc, err := companies.Hide(ctx, h.DB, uid(c), name)
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, hc)
}

// Unhide: DELETE /hidden-companies/:id
func (h *PreferencesHandler) Unhide(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	res := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Delete(&models.HiddenCompany{}, id)
	if res.Error != nil {
		dbError(c, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		dbError(c, gorm.ErrRecordNotFound)
		return
	}
	c.Status(http.StatusNoContent)
}

// Unsubscribe turns off an email for the token's user, without a session:
// POST /email/unsubscribe?t=TOKEN[&list=checkin] (or {"token", "list"}).
// The list is the daily email unless it says "checkin" (the reply check)
// or "deadlines" (College hunt's deadline reminders).
// Mail apps' one-click unsubscribe posts here too, through the dashboard.
func Unsubscribe(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Token string `json:"token"`
			List  string `json:"list"`
		}
		_ = c.ShouldBindJSON(&req)
		token, list := c.Query("t"), c.Query("list")
		if token == "" {
			token = req.Token
		}
		if list == "" {
			list = req.List
		}
		token = strings.TrimSpace(token)
		var ok bool
		var err error
		switch list {
		case "checkin":
			ok, err = followup.Unsubscribe(c.Request.Context(), db, token)
		case "deadlines":
			ok, err = reminders.Unsubscribe(c.Request.Context(), db, token)
		default:
			ok, err = digest.Unsubscribe(c.Request.Context(), db, token)
		}
		if err != nil {
			dbError(c, err)
			return
		}
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "This unsubscribe link isn't valid. Turn the email off on the Searches page in Hunt HQ instead."})
			return
		}
		c.JSON(http.StatusOK, gin.H{"unsubscribed": true, "list": list})
	}
}
