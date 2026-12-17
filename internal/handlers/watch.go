package handlers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/boards"
	"github.com/dsaxena-py/hunt_hq_backend/internal/watch"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type WatchHandler struct {
	DB    *gorm.DB
	Watch *watch.Service
}

type watchRequest struct {
	// Link is a careers page or posting on Greenhouse, Lever or Ashby (create only).
	Link     string  `json:"link"`
	Name     *string `json:"name"`
	Keywords *string `json:"keywords"`
	Location *string `json:"location"`
	Enabled  *bool   `json:"enabled"`
}

func (r watchRequest) apply(w *models.WatchedCompany) string {
	if r.Name != nil {
		w.Name = strings.TrimSpace(*r.Name)
	}
	if r.Keywords != nil {
		w.Keywords = strings.TrimSpace(*r.Keywords)
	}
	if r.Location != nil {
		w.Location = strings.TrimSpace(*r.Location)
	}
	if r.Enabled != nil {
		w.Enabled = *r.Enabled
	}
	switch {
	case w.Name == "":
		return "Add the company's name"
	case utf8.RuneCountInString(w.Name) > 100:
		return "Keep the name under 100 characters"
	case utf8.RuneCountInString(w.Keywords) > 300:
		return "Keep the roles under 300 characters"
	case utf8.RuneCountInString(w.Location) > 100:
		return "Keep the location under 100 characters"
	}
	return ""
}

// titleSlug turns a board name like "acme-labs" into "Acme Labs".
func titleSlug(slug string) string {
	parts := strings.FieldsFunc(slug, func(r rune) bool { return r == '-' || r == '_' || r == '.' })
	for i, p := range parts {
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

func (h *WatchHandler) List(c *gin.Context) {
	var out []models.WatchedCompany
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Order("name").Find(&out).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"watchlist": out, "max": watch.MaxPerUser})
}

// Create adds a company from a board link and checks its board straight away.
func (h *WatchHandler) Create(c *gin.Context) {
	var req watchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err.Error())
		return
	}
	atsName, slug, ok := boards.ParseBoard(req.Link)
	if !ok {
		badRequest(c, "Paste a link to the company's Greenhouse, Lever or Ashby careers page, like jobs.lever.co/company")
		return
	}
	w := models.WatchedCompany{UserID: uid(c), ATS: atsName, Slug: slug, Name: titleSlug(slug), Enabled: true}
	if msg := req.apply(&w); msg != "" {
		badRequest(c, msg)
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var n int64
	if err := db.Model(&models.WatchedCompany{}).Where("user_id = ?", w.UserID).Count(&n).Error; err != nil {
		dbError(c, err)
		return
	}
	if n >= watch.MaxPerUser {
		c.JSON(http.StatusConflict, gin.H{"error": "You can watch up to 25 companies. Remove one to add another."})
		return
	}
	if err := db.Create(&w).Error; err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			c.JSON(http.StatusConflict, gin.H{"error": "You're already watching this company"})
			return
		}
		dbError(c, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()
	if _, err := h.Watch.Check(ctx, w); err != nil {
		if errors.Is(err, boards.ErrNotFound) {
			db.Delete(&w)
			badRequest(c, "We couldn't find that job board. Check the link.")
			return
		}
		// Keep it: the next check will try again, and last_error says why.
	}
	db.First(&w, w.ID)
	c.JSON(http.StatusCreated, w)
}

func (h *WatchHandler) find(c *gin.Context) (*models.WatchedCompany, bool) {
	id, ok := idParam(c)
	if !ok {
		return nil, false
	}
	var w models.WatchedCompany
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&w, id).Error; err != nil {
		dbError(c, err)
		return nil, false
	}
	return &w, true
}

func (h *WatchHandler) Update(c *gin.Context) {
	w, ok := h.find(c)
	if !ok {
		return
	}
	var req watchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err.Error())
		return
	}
	if msg := req.apply(w); msg != "" {
		badRequest(c, msg)
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Select("name", "keywords", "location", "enabled", "updated_at").Save(w).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, w)
}

// Check fetches the board now and returns how many new openings were found.
func (h *WatchHandler) Check(c *gin.Context) {
	w, ok := h.find(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()
	n, err := h.Watch.Check(ctx, *w)
	if errors.Is(err, watch.ErrBusy) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	h.DB.WithContext(c.Request.Context()).First(w, w.ID)
	c.JSON(http.StatusOK, gin.H{"new": n, "watch": w})
}

func (h *WatchHandler) Delete(c *gin.Context) {
	w, ok := h.find(c)
	if !ok {
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Delete(w).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// AlertsHandler serves in-app notifications.
type AlertsHandler struct{ DB *gorm.DB }

// List returns the latest alerts (limit, default 20) and the unread count.
func (h *AlertsHandler) List(c *gin.Context) {
	db := h.DB.WithContext(c.Request.Context())
	var alerts []models.Alert
	if err := db.Where("user_id = ?", uid(c)).Order("created_at DESC, id DESC").
		Limit(queryInt(c, "limit", 20, 100)).Find(&alerts).Error; err != nil {
		dbError(c, err)
		return
	}
	var unread int64
	if err := db.Model(&models.Alert{}).Where("user_id = ? AND read_at IS NULL", uid(c)).Count(&unread).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"alerts": alerts, "unread": unread})
}

// MarkRead marks the given alerts read, or all of them when ids is empty.
func (h *AlertsHandler) MarkRead(c *gin.Context) {
	var req struct {
		IDs []uint `json:"ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err.Error())
		return
	}
	q := h.DB.WithContext(c.Request.Context()).Model(&models.Alert{}).Where("user_id = ? AND read_at IS NULL", uid(c))
	if len(req.IDs) > 0 {
		q = q.Where("id IN ?", req.IDs)
	}
	if err := q.Update("read_at", time.Now()).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
