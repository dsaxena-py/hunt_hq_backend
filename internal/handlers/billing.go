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
	"github.com/dsaxena-py/hunt_hq_backend/internal/region"
)

// BillingHandler serves plans, Stripe Checkout and Stripe's webhooks.
type BillingHandler struct {
	DB      *gorm.DB
	Billing *billing.Service
}

type billingState struct {
	Enabled bool `json:"enabled"`
	// Product is the user's mode: "jobs" or "college". Plan, Offers and
	// Region are for that product.
	Product string                      `json:"product"`
	Plan    plans.Plan                  `json:"plan"`
	Usage   plans.Usage                 `json:"usage"`
	Tiers   map[plans.Tier]plans.Limits `json:"tiers"`
	// College: usage and limits of College plans (College mode only).
	CollegeUsage *plans.CollegeUsage                `json:"college_usage,omitempty"`
	CollegeTiers map[plans.Tier]plans.CollegeLimits `json:"college_tiers,omitempty"`
	// Offers are the prices of the user's market (none where Hunt HQ isn't open).
	Offers []billing.Offer `json:"offers"`
	// Region is the user's market: "us", "in", or "" (not open yet).
	Region      string           `json:"region"`
	Country     string           `json:"country"`
	HasCustomer bool             `json:"has_customer"`
	Payments    []models.Payment `json:"payments"`
}

// Get is the user's plan, usage and prices. GET /billing
func (h *BillingHandler) Get(c *gin.Context) {
	ctx := c.Request.Context()
	u := currentUser(c)
	info, err := RegionOf(h.DB, c)
	if err != nil {
		dbError(c, err)
		return
	}
	if u.Mode == models.ModeCollege {
		h.getCollege(c, u, info.Region, info.Country)
		return
	}
	p := plans.Of(*u, time.Now())
	usage, err := plans.UsageOf(ctx, h.DB, *u, p)
	if err != nil {
		dbError(c, err)
		return
	}
	st := billingState{
		Enabled: h.Billing.Enabled(), Product: plans.Jobs, Plan: p, Usage: usage, Offers: []billing.Offer{},
		Region: info.Region, Country: info.Country, HasCustomer: u.StripeCustomerID != "",
		Tiers: map[plans.Tier]plans.Limits{
			plans.Free: plans.LimitsFor(plans.Free), plans.Trial: plans.LimitsFor(plans.Trial),
			plans.Starter: plans.LimitsFor(plans.Starter), plans.Pro: plans.LimitsFor(plans.Pro),
		},
	}
	if info.Region != "" {
		st.Offers = billing.OffersFor(plans.Jobs, info.Region)
	}
	h.respond(c, u, st)
}

// getCollege is GET /billing in College mode: College plans, which anyone
// can buy (India in rupees, everywhere else in US dollars).
func (h *BillingHandler) getCollege(c *gin.Context, u *models.User, market, country string) {
	p := plans.CollegeOf(*u, time.Now())
	usage, err := plans.CollegeUsageOf(c.Request.Context(), h.DB, *u, p)
	if err != nil {
		dbError(c, err)
		return
	}
	region := billing.CollegeRegion(market)
	st := billingState{
		Enabled: h.Billing.Enabled(), Product: plans.College, Plan: p, CollegeUsage: &usage,
		Offers: billing.OffersFor(plans.College, region), Region: region, Country: country, HasCustomer: u.StripeCustomerID != "",
		CollegeTiers: map[plans.Tier]plans.CollegeLimits{
			plans.Free: plans.CollegeLimitsFor(plans.Free), plans.Trial: plans.CollegeLimitsFor(plans.Trial),
			plans.Starter: plans.CollegeLimitsFor(plans.Starter), plans.Pro: plans.CollegeLimitsFor(plans.Pro),
		},
	}
	h.respond(c, u, st)
}

func (h *BillingHandler) respond(c *gin.Context, u *models.User, st billingState) {
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", u.ID).Order("id DESC").Limit(12).Find(&st.Payments).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, st)
}

type offerRequest struct {
	Promo  string `json:"promo"` // optional promo code (subscriptions)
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
	// Prices of the user's own market only: Jobs plans only where Hunt HQ
	// is open for jobs, College plans everywhere (India in rupees, else USD).
	info, err := RegionOf(h.DB, c)
	if err != nil {
		dbError(c, err)
		return
	}
	market := info.Region
	if _, product := plans.TierOf(body.Plan); product == plans.College {
		market = billing.CollegeRegion(info.Region)
	} else if !region.Open(info.Region) {
		RegionUnavailable(c, info)
		return
	}
	o, ok := billing.FindOffer(market, body.Plan, body.Months)
	if !ok {
		badRequest(c, "unknown plan")
		return
	}
	var promo *models.PromoCode
	if strings.TrimSpace(body.Promo) != "" {
		p, err := h.Billing.Promo(c.Request.Context(), uid(c), body.Promo)
		if err != nil {
			h.failed(c, err)
			return
		}
		promo = p
	}
	url, err := h.Billing.Checkout(c.Request.Context(), currentUser(c), o, promo)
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

// CheckPromo tells the user what a promo code gives before they pay.
// GET /billing/promo?code=
func (h *BillingHandler) CheckPromo(c *gin.Context) {
	p, err := h.Billing.Promo(c.Request.Context(), uid(c), c.Query("code"))
	var ue billing.UserError
	switch {
	case errors.As(err, &ue):
		c.JSON(http.StatusNotFound, gin.H{"error": ue.Msg})
	case err != nil:
		dbError(c, err)
	default:
		c.JSON(http.StatusOK, gin.H{"code": p.Code, "trial_days": p.TrialDays})
	}
}
