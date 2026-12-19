package handlers

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/dsaxena-py/hunt_hq_backend/internal/billing"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// PromoHandler lets admins make and switch off promo codes.
type PromoHandler struct {
	DB *gorm.DB
}

type promoView struct {
	models.PromoCode
	Uses int `json:"uses"`
}

// List is every code with how many times it was used. GET /admin/promo-codes
func (h *PromoHandler) List(c *gin.Context) {
	db := h.DB.WithContext(c.Request.Context())
	var codes []models.PromoCode
	if err := db.Order("id DESC").Find(&codes).Error; err != nil {
		dbError(c, err)
		return
	}
	var counts []struct {
		PromoCodeID uint
		N           int
	}
	if err := db.Model(&models.PromoRedemption{}).Select("promo_code_id, count(*) AS n").Group("promo_code_id").Scan(&counts).Error; err != nil {
		dbError(c, err)
		return
	}
	uses := map[uint]int{}
	for _, n := range counts {
		uses[n.PromoCodeID] = n.N
	}
	out := make([]promoView, 0, len(codes))
	for _, p := range codes {
		out = append(out, promoView{PromoCode: p, Uses: uses[p.ID]})
	}
	c.JSON(http.StatusOK, gin.H{"promo_codes": out})
}

type promoRequest struct {
	Code      string `json:"code"`
	TrialDays int    `json:"trial_days"` // 0: billing.PromoTrialDays
	MaxUses   int    `json:"max_uses"`   // 0: no limit
	ExpiresAt string `json:"expires_at"` // YYYY-MM-DD (end of that day, UTC), or ""
	Note      string `json:"note"`
}

// Create makes a code. POST /admin/promo-codes
func (h *PromoHandler) Create(c *gin.Context) {
	var req promoRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid body")
		return
	}
	p := models.PromoCode{Code: billing.NormalizeCode(req.Code), TrialDays: req.TrialDays, MaxUses: req.MaxUses,
		Active: true, Note: clip(strings.TrimSpace(req.Note), 200)}
	if p.TrialDays == 0 {
		p.TrialDays = billing.PromoTrialDays
	}
	switch {
	case p.Code == "":
		badRequest(c, "the code can have letters, digits, - and _, up to 40 characters")
		return
	case p.TrialDays < 1 || p.TrialDays > 90:
		badRequest(c, "free days must be between 1 and 90")
		return
	case p.MaxUses < 0:
		badRequest(c, "uses can't be negative")
		return
	}
	if req.ExpiresAt != "" {
		d, err := time.Parse("2006-01-02", req.ExpiresAt)
		if err != nil {
			badRequest(c, "expiry must be a date like 2027-01-31")
			return
		}
		end := d.Add(24*time.Hour - time.Second)
		p.ExpiresAt = &end
	}
	if err := h.DB.WithContext(c.Request.Context()).Create(&p).Error; err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			c.JSON(http.StatusConflict, gin.H{"error": "that code already exists"})
			return
		}
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, promoView{PromoCode: p})
}

// Update switches a code on or off. PATCH /admin/promo-codes/:id {"active"}
func (h *PromoHandler) Update(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var req struct {
		Active *bool `json:"active"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Active == nil {
		badRequest(c, `send {"active": true|false}`)
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var p models.PromoCode
	if err := db.First(&p, id).Error; err != nil {
		dbError(c, err)
		return
	}
	if err := db.Model(&p).Update("active", *req.Active).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, promoView{PromoCode: p})
}
