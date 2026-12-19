package handlers

import (
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/dsaxena-py/hunt_hq_backend/internal/billing"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
)

// BillingHandler serves plans, Stripe Checkout and Stripe's webhooks.
type BillingHandler struct {
	DB      *gorm.DB
	Billing *billing.Service
}

type billingState struct {
	Enabled bool                        `json:"enabled"`
	Plan    plans.Plan                  `json:"plan"`
	Usage   plans.Usage                 `json:"usage"`
	Tiers   map[plans.Tier]plans.Limits `json:"tiers"`
	Offers  []billing.Offer             `json:"offers"`
	// Region is the price list to show first: "in" for users in India.
	Region      string           `json:"region"`
	HasCustomer bool             `json:"has_customer"`
	Payments    []models.Payment `json:"payments"`
}

// Get is the user's plan, usage and prices. GET /billing
func (h *BillingHandler) Get(c *gin.Context) {
	ctx := c.Request.Context()
	u := currentUser(c)
	p := plans.Of(*u, time.Now())
	usage, err := plans.UsageOf(ctx, h.DB, *u, p)
	if err != nil {
		dbError(c, err)
		return
	}
	st := billingState{
		Enabled: h.Billing.Enabled(), Plan: p, Usage: usage, Offers: billing.Offers, Region: billing.US,
		HasCustomer: u.StripeCustomerID != "",
		Tiers: map[plans.Tier]plans.Limits{
			plans.Free: plans.LimitsFor(plans.Free), plans.Trial: plans.LimitsFor(plans.Trial),
			plans.Starter: plans.LimitsFor(plans.Starter), plans.Pro: plans.LimitsFor(plans.Pro),
		},
	}
	var prof models.Profile
	if err := h.DB.WithContext(ctx).Select("country").Where("user_id = ?", u.ID).Limit(1).Find(&prof).Error; err != nil {
		dbError(c, err)
		return
	}
	if inIndia(prof.Country) {
		st.Region = billing.India
	}
	if err := h.DB.WithContext(ctx).Where("user_id = ?", u.ID).Order("id DESC").Limit(12).Find(&st.Payments).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, st)
}

func inIndia(country string) bool {
	switch strings.ToLower(strings.TrimSpace(country)) {
	case "in", "ind", "india", "bharat":
		return true
	}
	return false
}

type offerRequest struct {
	Region string `json:"region"`
	Plan   string `json:"plan"`
	Months int    `json:"months"`
}

func (h *BillingHandler) failed(c *gin.Context, err error) {
	var ue billing.UserError
	switch {
	case errors.As(err, &ue):
		c.JSON(http.StatusConflict, gin.H{"error": ue.Msg})
	case errors.Is(err, billing.ErrDisabled):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Payments aren't set up yet."})
	default:
		c.Error(err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "The payment service didn't answer. Try again in a minute."})
	}
}

// Checkout starts paying for a plan and returns Stripe's page.
// POST /billing/checkout {"region","plan","months"}
func (h *BillingHandler) Checkout(c *gin.Context) {
	var body offerRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "invalid body")
		return
	}
	o, ok := billing.FindOffer(body.Region, body.Plan, body.Months)
	if !ok {
		badRequest(c, "unknown plan")
		return
	}
	url, err := h.Billing.Checkout(c.Request.Context(), currentUser(c), o)
	if err != nil {
		h.failed(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"url": url})
}

// Portal returns Stripe's billing page (card, invoices, cancel).
// POST /billing/portal
func (h *BillingHandler) Portal(c *gin.Context) {
	url, err := h.Billing.Portal(c.Request.Context(), currentUser(c))
	if err != nil {
		h.failed(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"url": url})
}

// Change moves a US subscription to another plan or period.
// POST /billing/change {"plan","months"}
func (h *BillingHandler) Change(c *gin.Context) {
	var body offerRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "invalid body")
		return
	}
	o, ok := billing.FindOffer(billing.US, body.Plan, body.Months)
	if !ok {
		badRequest(c, "unknown plan")
		return
	}
	if err := h.Billing.ChangePlan(c.Request.Context(), currentUser(c), o); err != nil {
		h.failed(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Webhook receives Stripe's events. It answers 400 for a bad signature and
// 500 when the event couldn't be applied, so Stripe sends it again.
// POST /billing/webhook (no session)
func (h *BillingHandler) Webhook(c *gin.Context) {
	payload, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		badRequest(c, "unreadable body")
		return
	}
	err = h.Billing.HandleWebhook(c.Request.Context(), payload, c.GetHeader("Stripe-Signature"))
	var bad billing.BadSignature
	switch {
	case err == nil:
		c.Status(http.StatusOK)
	case errors.As(err, &bad):
		c.JSON(http.StatusBadRequest, gin.H{"error": "bad signature"})
	case errors.Is(err, billing.ErrDisabled):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "billing is off"})
	default:
		log.Printf("billing webhook: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "not applied"})
	}
}
