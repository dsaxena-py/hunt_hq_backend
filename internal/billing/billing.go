// Package billing takes payments through Stripe and keeps users' paid plans
// (models.User.Plan*) in step with them.
//
// US prices are subscriptions (monthly or every 3 months). India prices are
// one-time passes in rupees for 1 or 3 months, with no renewal, because
// Indian card rules make recurring charges unreliable. India passes need an
// Indian card; others are refunded. College plans are one-time passes
// everywhere (1, 3 or 6 months), in rupees in India and US dollars elsewhere.
//
// Prices are defined here, not in the Stripe dashboard: Checkout gets
// inline price data for two products (hunthq_starter, hunthq_pro) that are
// created on first use. Plans are only ever granted from what Stripe says
// (webhooks, or reading a subscription back), never from the browser.
package billing

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
)

// Regions.
const (
	US    = "us"
	India = "in"
)

// Offer is one price.
type Offer struct {
	Region   string `json:"region"`
	Plan     string `json:"plan"`
	Months   int    `json:"months"`
	Amount   int64  `json:"amount"` // cents or paise
	Currency string `json:"currency"`
	Renews   bool   `json:"renews"`
}

// Offers are every price. The frontend's pricing (src/lib/plans.ts) shows
// the same numbers.
var Offers = []Offer{
	{US, models.PlanStarter, 1, 1900, "usd", true},
	{US, models.PlanStarter, 3, 4900, "usd", true},
	{US, models.PlanPro, 1, 3900, "usd", true},
	{US, models.PlanPro, 3, 9900, "usd", true},
	{India, models.PlanStarter, 1, 79900, "inr", false},
	{India, models.PlanStarter, 3, 199900, "inr", false},
	{India, models.PlanPro, 1, 149900, "inr", false},
	{India, models.PlanPro, 3, 399900, "inr", false},
	// College hunt: one-time passes for 1, 3 or 6 months (an application
	// season), never renewing. Students outside India pay in US dollars.
	{US, models.PlanCollegeStarter, 1, 900, "usd", false},
	{US, models.PlanCollegeStarter, 3, 2400, "usd", false},
	{US, models.PlanCollegeStarter, 6, 3900, "usd", false},
	{US, models.PlanCollegePro, 1, 1900, "usd", false},
	{US, models.PlanCollegePro, 3, 4900, "usd", false},
	{US, models.PlanCollegePro, 6, 7900, "usd", false},
	{India, models.PlanCollegeStarter, 1, 29900, "inr", false},
	{India, models.PlanCollegeStarter, 3, 79900, "inr", false},
	{India, models.PlanCollegeStarter, 6, 129900, "inr", false},
	{India, models.PlanCollegePro, 1, 59900, "inr", false},
	{India, models.PlanCollegePro, 3, 149900, "inr", false},
	{India, models.PlanCollegePro, 6, 249900, "inr", false},
}

// CollegeRegion is where a College student pays: India in rupees, everyone
// else in US dollars.
func CollegeRegion(market string) string {
	if market == India {
		return India
	}
	return US
}

// OffersFor lists a product's prices in a region.
func OffersFor(product, region string) []Offer {
	out := []Offer{}
	for _, o := range Offers {
		if _, prod := plans.TierOf(o.Plan); prod == product && o.Region == region {
			out = append(out, o)
		}
	}
	return out
}

// PlanTitle is a plan's name for people, e.g. "Hunt HQ College Pro".
func PlanTitle(plan string) string {
	t, prod := plans.TierOf(plan)
	name := "Starter"
	if t == plans.Pro {
		name = "Pro"
	}
	if prod == plans.College {
		return "Hunt HQ College " + name
	}
	return "Hunt HQ " + name
}

// FindOffer looks up a price.
func FindOffer(region, plan string, months int) (Offer, bool) {
	for _, o := range Offers {
		if o.Region == region && o.Plan == plan && o.Months == months {
			return o, true
		}
	}
	return Offer{}, false
}

// Grace: see plans.Grace.
const Grace = plans.Grace

// UserError is a refusal to show the user as is.
type UserError struct{ Msg string }

func (e UserError) Error() string { return e.Msg }

// ErrDisabled: no Stripe key is set.
var ErrDisabled = errors.New("payments aren't set up yet")

// Service talks to Stripe.
type Service struct {
	DB *gorm.DB
	// Stripe is nil when STRIPE_SECRET_KEY isn't set.
	Stripe        *stripe.Client
	WebhookSecret string
	// AppURL is the dashboard, for Checkout's return links.
	AppURL string

	products sync.Map // plan -> product ID, once it exists
}

// Enabled reports whether payments can be taken.
func (s *Service) Enabled() bool { return s != nil && s.Stripe != nil }

// productID is the Stripe product for a plan.
func productID(plan string) string { return "hunthq_" + plan }

func planOfProduct(id string) string {
	for _, p := range []string{models.PlanStarter, models.PlanPro, models.PlanCollegeStarter, models.PlanCollegePro} {
		if productID(p) == id {
			return p
		}
	}
	return ""
}

func isMissing(err error) bool {
	var se *stripe.Error
	return errors.As(err, &se) && (se.Code == stripe.ErrorCodeResourceMissing || se.HTTPStatusCode == 404)
}

// product makes sure the plan's product exists in Stripe.
func (s *Service) product(ctx context.Context, plan string) (string, error) {
	id := productID(plan)
	if _, ok := s.products.Load(plan); ok {
		return id, nil
	}
	_, err := s.Stripe.V1Products.Retrieve(ctx, id, nil)
	if isMissing(err) {
		_, err = s.Stripe.V1Products.Create(ctx, &stripe.ProductCreateParams{ID: stripe.String(id), Name: stripe.String(PlanTitle(plan))})
	}
	if err != nil {
		return "", fmt.Errorf("stripe product %s: %w", id, err)
	}
	s.products.Store(plan, true)
	return id, nil
}

// customer returns the user's Stripe customer, creating it the first time.
func (s *Service) customer(ctx context.Context, u *models.User) (string, error) {
	if u.StripeCustomerID != "" {
		return u.StripeCustomerID, nil
	}
	params := &stripe.CustomerCreateParams{Email: stripe.String(u.Email)}
	params.AddMetadata("user_id", strconv.FormatUint(uint64(u.ID), 10))
	params.SetIdempotencyKey(fmt.Sprintf("customer-%d", u.ID))
	c, err := s.Stripe.V1Customers.Create(ctx, params)
	if err != nil {
		return "", fmt.Errorf("stripe customer: %w", err)
	}
	if err := s.DB.WithContext(ctx).Model(u).Update("stripe_customer_id", c.ID).Error; err != nil {
		return "", err
	}
	u.StripeCustomerID = c.ID
	return c.ID, nil
}

// hasSubscription: the user has a subscription that hasn't ended.
func hasSubscription(u models.User, now time.Time) bool {
	return u.StripeSubscriptionID != "" && u.PlanRenews && u.PlanUntil != nil && u.PlanUntil.After(now)
}

// Checkout starts a Stripe Checkout for an offer and returns its URL. A
// promo code (checked with Promo) makes a subscription start with free days.
func (s *Service) Checkout(ctx context.Context, u *models.User, o Offer, promo *models.PromoCode) (string, error) {
	if !s.Enabled() {
		return "", ErrDisabled
	}
	now := time.Now()
	tier, product := plans.TierOf(o.Plan)
	cur, other, otherName := plans.Of(*u, now), plans.CollegeOf(*u, now), "College"
	if product == plans.College {
		cur, other, otherName = other, cur, "Jobs"
	}
	switch {
	case hasSubscription(*u, now):
		return "", UserError{"You already have a subscription. Change or cancel it on the Plans page."}
	case other.Paid:
		// One paid plan per account.
		return "", UserError{fmt.Sprintf("You have the %s %s until %s. An account holds one paid plan at a time, so you can buy this one after it ends.",
			otherName, cur.Tier.Name(), other.Until.Format("Jan 2, 2006"))}
	case o.Renews && cur.Paid:
		return "", UserError{fmt.Sprintf("Your %s pass runs until %s. You can subscribe after it ends.", cur.Tier.Name(), cur.Until.Format("Jan 2, 2006"))}
	case cur.Tier == plans.Pro && tier == plans.Starter:
		return "", UserError{fmt.Sprintf("You have Pro until %s. You can buy Starter after it ends.", cur.Until.Format("Jan 2, 2006"))}
	}
	if promo != nil && !o.Renews {
		return "", UserError{"Promo codes work on subscriptions, not one-time passes."}
	}
	product, err := s.product(ctx, o.Plan)
	if err != nil {
		return "", err
	}
	cust, err := s.customer(ctx, u)
	if err != nil {
		return "", err
	}
	uid := strconv.FormatUint(uint64(u.ID), 10)
	meta := map[string]string{"user_id": uid, "plan": o.Plan, "months": strconv.Itoa(o.Months), "region": o.Region}
	price := &stripe.CheckoutSessionCreateLineItemPriceDataParams{
		Currency:   stripe.String(o.Currency),
		Product:    stripe.String(product),
		UnitAmount: stripe.Int64(o.Amount),
	}
	params := &stripe.CheckoutSessionCreateParams{
		Customer:          stripe.String(cust),
		ClientReferenceID: stripe.String(uid),
		Metadata:          meta,
		SuccessURL:        stripe.String(s.AppURL + "/billing?checkout=done"),
		CancelURL:         stripe.String(s.AppURL + "/billing?checkout=canceled"),
		// Keep the listed currency; no automatic conversion.
		AdaptivePricing: &stripe.CheckoutSessionCreateAdaptivePricingParams{Enabled: stripe.Bool(false)},
		LineItems:       []*stripe.CheckoutSessionCreateLineItemParams{{PriceData: price, Quantity: stripe.Int64(1)}},
	}
	if o.Renews {
		price.Recurring = &stripe.CheckoutSessionCreateLineItemPriceDataRecurringParams{
			Interval: stripe.String("month"), IntervalCount: stripe.Int64(int64(o.Months)),
		}
		params.Mode = stripe.String(string(stripe.CheckoutSessionModeSubscription))
		params.SubscriptionData = &stripe.CheckoutSessionCreateSubscriptionDataParams{Metadata: meta}
		if promo != nil {
			meta["promo_id"] = strconv.FormatUint(uint64(promo.ID), 10)
			meta["promo"] = promo.Code
			// Free days first; the card is taken now and charged after them.
			params.SubscriptionData.TrialPeriodDays = stripe.Int64(int64(promo.TrialDays))
			params.SubscriptionData.TrialSettings = &stripe.CheckoutSessionCreateSubscriptionDataTrialSettingsParams{
				EndBehavior: &stripe.CheckoutSessionCreateSubscriptionDataTrialSettingsEndBehaviorParams{
					MissingPaymentMethod: stripe.String("cancel"),
				},
			}
			params.PaymentMethodCollection = stripe.String("always")
		}
	} else {
		params.Mode = stripe.String(string(stripe.CheckoutSessionModePayment))
		params.AllowedPaymentMethodTypes = []*string{stripe.String("card")}
		params.PaymentIntentData = &stripe.CheckoutSessionCreatePaymentIntentDataParams{
			Metadata:    meta,
			Description: stripe.String(fmt.Sprintf("%s, %d month pass", PlanTitle(o.Plan), o.Months)),
		}
	}
	sess, err := s.Stripe.V1CheckoutSessions.Create(ctx, params)
	if err != nil {
		return "", fmt.Errorf("stripe checkout: %w", err)
	}
	return sess.URL, nil
}

// Portal returns a Stripe customer portal link (cards, invoices, cancel).
func (s *Service) Portal(ctx context.Context, u *models.User) (string, error) {
	if !s.Enabled() {
		return "", ErrDisabled
	}
	if u.StripeCustomerID == "" {
		return "", UserError{"There's no billing account yet. It's made with your first payment."}
	}
	sess, err := s.Stripe.V1BillingPortalSessions.Create(ctx, &stripe.BillingPortalSessionCreateParams{
		Customer:  stripe.String(u.StripeCustomerID),
		ReturnURL: stripe.String(s.AppURL + "/billing"),
	})
	if err != nil {
		return "", fmt.Errorf("stripe portal: %w", err)
	}
	return sess.URL, nil
}

// ChangePlan moves a subscription to another US price. The difference is
// charged (or credited) straight away.
func (s *Service) ChangePlan(ctx context.Context, u *models.User, o Offer) error {
	if !s.Enabled() {
		return ErrDisabled
	}
	if !o.Renews {
		return UserError{"Subscriptions can only change to another US plan."}
	}
	if !hasSubscription(*u, time.Now()) {
		return UserError{"You don't have a subscription to change."}
	}
	sub, err := s.Stripe.V1Subscriptions.Retrieve(ctx, u.StripeSubscriptionID, nil)
	if err != nil {
		return fmt.Errorf("stripe subscription: %w", err)
	}
	if sub.Items == nil || len(sub.Items.Data) != 1 {
		return fmt.Errorf("subscription %s has %v items", sub.ID, sub.Items)
	}
	item := sub.Items.Data[0]
	if item.Price != nil && item.Price.Product != nil && planOfProduct(item.Price.Product.ID) == o.Plan &&
		item.Price.Recurring != nil && int(item.Price.Recurring.IntervalCount) == o.Months {
		return UserError{"You're already on that plan."}
	}
	product, err := s.product(ctx, o.Plan)
	if err != nil {
		return err
	}
	params := &stripe.SubscriptionUpdateParams{
		Items: []*stripe.SubscriptionUpdateItemParams{{
			ID: stripe.String(item.ID),
			PriceData: &stripe.SubscriptionUpdateItemPriceDataParams{
				Currency:   stripe.String(o.Currency),
				Product:    stripe.String(product),
				UnitAmount: stripe.Int64(o.Amount),
				Recurring: &stripe.SubscriptionUpdateItemPriceDataRecurringParams{
					Interval: stripe.String("month"), IntervalCount: stripe.Int64(int64(o.Months)),
				},
			},
		}},
		ProrationBehavior: stripe.String("always_invoice"),
		PaymentBehavior:   stripe.String("error_if_incomplete"),
		// Changing plans also undoes a pending cancellation.
		CancelAtPeriodEnd: stripe.Bool(false),
	}
	params.AddMetadata("plan", o.Plan)
	params.AddMetadata("months", strconv.Itoa(o.Months))
	if _, err := s.Stripe.V1Subscriptions.Update(ctx, sub.ID, params); err != nil {
		var se *stripe.Error
		if errors.As(err, &se) && se.Type == stripe.ErrorTypeCard {
			return UserError{"Your card was declined, so the plan didn't change. Update it with Manage billing."}
		}
		return fmt.Errorf("stripe update: %w", err)
	}
	return s.SyncSubscription(ctx, sub.ID)
}

// CancelNow ends the user's subscription straight away (account deletion).
func (s *Service) CancelNow(ctx context.Context, u *models.User) error {
	if u.StripeSubscriptionID == "" || u.SubscriptionStatus == string(stripe.SubscriptionStatusCanceled) {
		return nil
	}
	if !s.Enabled() {
		return ErrDisabled
	}
	_, err := s.Stripe.V1Subscriptions.Cancel(ctx, u.StripeSubscriptionID, nil)
	if err != nil && !isMissing(err) {
		var se *stripe.Error
		// Already canceled.
		if errors.As(err, &se) && se.HTTPStatusCode == 400 {
			return nil
		}
		return fmt.Errorf("stripe cancel: %w", err)
	}
	return nil
}

// HandleWebhook checks a webhook's signature and applies the event.
// Objects are read back from Stripe rather than trusted from the payload,
// so late or repeated deliveries can't undo newer state.
func (s *Service) HandleWebhook(ctx context.Context, payload []byte, sig string) error {
	if !s.Enabled() || s.WebhookSecret == "" {
		return ErrDisabled
	}
	ev, err := webhook.ConstructEventWithOptions(payload, sig, s.WebhookSecret, webhook.ConstructEventOptions{
		// The endpoint's API version may differ from the library's; only
		// IDs are read from the payload.
		IgnoreAPIVersionMismatch: true,
	})
	if err != nil {
		return BadSignature{err}
	}
	obj := ev.Data.Object
	id, _ := obj["id"].(string)
	switch ev.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded":
		return s.SessionCompleted(ctx, id)
	case "customer.subscription.created", "customer.subscription.updated", "customer.subscription.deleted",
		"customer.subscription.paused", "customer.subscription.resumed":
		return s.SyncSubscription(ctx, id)
	case "invoice.paid", "invoice.payment_failed", "invoice.payment_succeeded":
		if subID := invoiceSubscription(obj); subID != "" {
			return s.SyncSubscription(ctx, subID)
		}
	}
	return nil
}

// BadSignature: the webhook wasn't signed with our secret.
type BadSignature struct{ Err error }

func (e BadSignature) Error() string { return "bad webhook signature: " + e.Err.Error() }

// invoiceSubscription finds an invoice's subscription in either API shape.
func invoiceSubscription(obj map[string]any) string {
	if v, ok := obj["subscription"].(string); ok {
		return v
	}
	if parent, ok := obj["parent"].(map[string]any); ok {
		if d, ok := parent["subscription_details"].(map[string]any); ok {
			if v, ok := d["subscription"].(string); ok {
				return v
			}
		}
	}
	return ""
}

func userIDOf(meta map[string]string, ref string) uint {
	v := meta["user_id"]
	if v == "" {
		v = ref
	}
	n, _ := strconv.ParseUint(v, 10, 64)
	return uint(n)
}

// SessionCompleted grants what a finished Checkout paid for.
func (s *Service) SessionCompleted(ctx context.Context, sessionID string) error {
	params := &stripe.CheckoutSessionRetrieveParams{}
	params.AddExpand("payment_intent.latest_charge")
	sess, err := s.Stripe.V1CheckoutSessions.Retrieve(ctx, sessionID, params)
	if err != nil {
		return fmt.Errorf("stripe session %s: %w", sessionID, err)
	}
	paid := sess.PaymentStatus == stripe.CheckoutSessionPaymentStatusPaid ||
		// A subscription that starts with free days (promo code).
		(sess.Mode == stripe.CheckoutSessionModeSubscription && sess.PaymentStatus == stripe.CheckoutSessionPaymentStatusNoPaymentRequired)
	if sess.Status != stripe.CheckoutSessionStatusComplete || !paid {
		return nil // not paid (yet)
	}
	userID := userIDOf(sess.Metadata, sess.ClientReferenceID)
	months, _ := strconv.Atoi(sess.Metadata["months"])
	o, ok := FindOffer(sess.Metadata["region"], sess.Metadata["plan"], months)
	if userID == 0 || !ok {
		log.Printf("billing: session %s has no user or offer: %v", sess.ID, sess.Metadata)
		return nil
	}
	var u models.User
	if err := s.DB.WithContext(ctx).First(&u, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			log.Printf("billing: session %s is for deleted user %d", sess.ID, userID)
			return nil
		}
		return err
	}
	pay := models.Payment{
		UserID: userID, SessionID: sess.ID, Plan: o.Plan, Months: o.Months, Renews: o.Renews,
		Amount: sess.AmountTotal, Currency: string(sess.Currency), Status: models.PaymentPaid,
	}
	if sess.Mode == stripe.CheckoutSessionModeSubscription {
		if sess.Subscription == nil {
			return fmt.Errorf("session %s has no subscription", sess.ID)
		}
		updates := map[string]any{"stripe_subscription_id": sess.Subscription.ID}
		if sess.Customer != nil {
			updates["stripe_customer_id"] = sess.Customer.ID
		}
		if err := s.DB.WithContext(ctx).Model(&u).Updates(updates).Error; err != nil {
			return err
		}
		promoID, _ := strconv.ParseUint(sess.Metadata["promo_id"], 10, 64)
		if promoID > 0 {
			pay.Note = "Started with a free trial (promo code " + sess.Metadata["promo"] + ")."
		}
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&pay).Error; err != nil {
				return err
			}
			if promoID == 0 {
				return nil
			}
			return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.PromoRedemption{
				PromoCodeID: uint(promoID), UserID: userID, SessionID: sess.ID,
			}).Error
		})
		if err != nil {
			return err
		}
		return s.SyncSubscription(ctx, sess.Subscription.ID)
	}

	// A one-time pass. India prices need an Indian card.
	if o.Region == India {
		country := cardCountry(sess)
		if country != "IN" {
			return s.refund(ctx, sess, pay, country)
		}
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&pay)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error // already granted
		}
		var cur models.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&cur, userID).Error; err != nil {
			return err
		}
		return tx.Model(&cur).Updates(passGrant(cur, o, time.Now())).Error
	})
}

// passGrant is what buying a pass changes. A pass bought while another is
// running starts when that one ends; Pro bought over Starter starts now and
// keeps the Starter days, as Pro.
func passGrant(u models.User, o Offer, now time.Time) map[string]any {
	start := now
	plan := o.Plan
	curTier, curProduct := plans.TierOf(u.Plan)
	newTier, newProduct := plans.TierOf(o.Plan)
	// Checkout refuses a pass while another product's plan runs; should one
	// get through anyway, the new pass starts now and replaces it.
	running := u.Plan != "" && !u.PlanRenews && u.PlanUntil != nil && u.PlanUntil.After(now) && curProduct == newProduct
	if running {
		start = *u.PlanUntil
		if curTier == plans.Pro && newTier == plans.Starter {
			plan = u.Plan
		}
	}
	updates := map[string]any{
		"plan": plan, "plan_until": start.AddDate(0, o.Months, 0), "plan_months": o.Months,
		"plan_renews": false, "plan_cancels": false, "subscription_status": "",
	}
	if !running || u.Plan != plan {
		updates["plan_started_at"] = now
	}
	return updates
}

func cardCountry(sess *stripe.CheckoutSession) string {
	pi := sess.PaymentIntent
	if pi == nil || pi.LatestCharge == nil || pi.LatestCharge.PaymentMethodDetails == nil || pi.LatestCharge.PaymentMethodDetails.Card == nil {
		return ""
	}
	return pi.LatestCharge.PaymentMethodDetails.Card.Country
}

// refund gives back an India pass paid with a card from elsewhere.
func (s *Service) refund(ctx context.Context, sess *stripe.CheckoutSession, pay models.Payment, country string) error {
	if sess.PaymentIntent == nil {
		return fmt.Errorf("session %s has no payment", sess.ID)
	}
	params := &stripe.RefundCreateParams{PaymentIntent: stripe.String(sess.PaymentIntent.ID)}
	params.AddMetadata("reason", "india_price_non_indian_card")
	params.SetIdempotencyKey("refund-" + sess.ID)
	if _, err := s.Stripe.V1Refunds.Create(ctx, params); err != nil {
		return fmt.Errorf("stripe refund %s: %w", sess.ID, err)
	}
	pay.Status = models.PaymentRefunded
	pay.Note = "India prices need a card issued in India, so this payment was refunded. Choose the US prices instead."
	if country != "" {
		log.Printf("billing: refunded session %s (card from %s)", sess.ID, country)
	}
	return s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&pay).Error
}

// SyncSubscription copies a subscription's current state from Stripe to
// its user.
func (s *Service) SyncSubscription(ctx context.Context, subID string) error {
	if subID == "" {
		return nil
	}
	sub, err := s.Stripe.V1Subscriptions.Retrieve(ctx, subID, nil)
	if err != nil {
		return fmt.Errorf("stripe subscription %s: %w", subID, err)
	}
	db := s.DB.WithContext(ctx)
	var u models.User
	q := db.Where("stripe_subscription_id = ?", sub.ID)
	if id := userIDOf(sub.Metadata, ""); id != 0 {
		q = db.Where("id = ?", id)
	}
	if err := q.First(&u).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			log.Printf("billing: subscription %s has no user", sub.ID)
			return nil
		}
		return err
	}
	// An old subscription mustn't override a newer one.
	if u.StripeSubscriptionID != "" && u.StripeSubscriptionID != sub.ID {
		return nil
	}
	updates, ok := subscriptionState(u, sub, time.Now())
	if !ok {
		return nil
	}
	updates["stripe_subscription_id"] = sub.ID
	return db.Model(&u).Updates(updates).Error
}

// subscriptionState is what a subscription means for its user's plan.
func subscriptionState(u models.User, sub *stripe.Subscription, now time.Time) (map[string]any, bool) {
	if sub.Items == nil || len(sub.Items.Data) == 0 {
		return nil, false
	}
	item := sub.Items.Data[0]
	plan, months := "", 0
	if item.Price != nil {
		if item.Price.Product != nil {
			plan = planOfProduct(item.Price.Product.ID)
		}
		if item.Price.Recurring != nil {
			months = int(item.Price.Recurring.IntervalCount)
		}
	}
	if plan == "" {
		return nil, false
	}
	end := time.Unix(item.CurrentPeriodEnd, 0)
	start := time.Unix(item.CurrentPeriodStart, 0)
	updates := map[string]any{
		"plan": plan, "plan_months": months, "plan_renews": true,
		"subscription_status": string(sub.Status),
		"plan_cancels":        sub.CancelAtPeriodEnd || sub.CancelAt != 0,
	}
	switch sub.Status {
	case stripe.SubscriptionStatusActive, stripe.SubscriptionStatusTrialing, stripe.SubscriptionStatusPastDue:
		until := end.Add(Grace)
		if sub.CancelAtPeriodEnd {
			until = end
		} else if sub.CancelAt != 0 {
			until = time.Unix(sub.CancelAt, 0)
		}
		updates["plan_until"] = until
		// Monthly allowances restart with each billing period.
		updates["plan_started_at"] = start
	case stripe.SubscriptionStatusIncomplete:
		return nil, false // first payment not done
	default: // canceled, unpaid, incomplete_expired, paused
		ended := now
		if sub.EndedAt != 0 {
			ended = time.Unix(sub.EndedAt, 0)
		}
		if u.PlanUntil == nil || u.PlanUntil.After(ended) {
			updates["plan_until"] = ended
		}
		updates["plan_cancels"] = false
	}
	return updates, true
}

// NewClient makes a Stripe client. baseURL points it at a stand-in server
// in tests; empty means Stripe.
func NewClient(key, baseURL string) *stripe.Client {
	if baseURL == "" {
		return stripe.NewClient(key)
	}
	return stripe.NewClient(key, stripe.WithBackends(stripe.NewBackendsWithConfig(&stripe.BackendConfig{
		URL: stripe.String(baseURL), MaxNetworkRetries: stripe.Int64(0),
	})))
}
