package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stripe/stripe-go/v87/webhook"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
)

const secret = "whsec_test"

// fakeStripe stands in for the parts of Stripe's API the service uses.
type fakeStripe struct {
	mu       sync.Mutex
	sessions map[string]map[string]any
	subs     map[string]map[string]any
	products map[string]bool
	created  []url.Values // checkout session create forms
	refunds  []url.Values
	updates  []url.Values // subscription updates
	canceled []string
}

func newFake() *fakeStripe {
	return &fakeStripe{sessions: map[string]map[string]any{}, subs: map[string]map[string]any{}, products: map[string]bool{}}
}

func (f *fakeStripe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = r.ParseForm()
	path := strings.TrimPrefix(r.URL.Path, "/v1/")
	parts := strings.Split(path, "/")
	send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	missing := func() {
		w.WriteHeader(404)
		send(map[string]any{"error": map[string]any{"type": "invalid_request_error", "code": "resource_missing", "message": "No such object"}})
	}
	switch {
	case r.Method == "GET" && parts[0] == "products":
		if !f.products[parts[1]] {
			missing()
			return
		}
		send(map[string]any{"id": parts[1], "object": "product"})
	case r.Method == "POST" && path == "products":
		f.products[r.PostForm.Get("id")] = true
		send(map[string]any{"id": r.PostForm.Get("id"), "object": "product"})
	case r.Method == "POST" && path == "customers":
		send(map[string]any{"id": "cus_1", "object": "customer"})
	case r.Method == "POST" && path == "checkout/sessions":
		f.created = append(f.created, r.PostForm)
		send(map[string]any{"id": "cs_new", "object": "checkout.session", "url": "https://checkout.stripe.test/cs_new"})
	case r.Method == "GET" && parts[0] == "checkout":
		s, ok := f.sessions[parts[2]]
		if !ok {
			missing()
			return
		}
		send(s)
	case r.Method == "GET" && parts[0] == "subscriptions":
		s, ok := f.subs[parts[1]]
		if !ok {
			missing()
			return
		}
		send(s)
	case r.Method == "POST" && parts[0] == "subscriptions":
		f.updates = append(f.updates, r.PostForm)
		send(f.subs[parts[1]])
	case r.Method == "DELETE" && parts[0] == "subscriptions":
		f.canceled = append(f.canceled, parts[1])
		send(f.subs[parts[1]])
	case r.Method == "POST" && path == "refunds":
		f.refunds = append(f.refunds, r.PostForm)
		send(map[string]any{"id": "re_1", "object": "refund"})
	case r.Method == "POST" && path == "billing_portal/sessions":
		send(map[string]any{"id": "bps_1", "object": "billing_portal.session", "url": "https://billing.stripe.test/p"})
	default:
		w.WriteHeader(400)
		send(map[string]any{"error": map[string]any{"type": "invalid_request_error", "message": "unexpected " + r.Method + " " + path}})
	}
}

func passSession(id string, userID uint, plan string, months int, country string) map[string]any {
	return map[string]any{
		"id": id, "object": "checkout.session", "mode": "payment", "status": "complete", "payment_status": "paid",
		"client_reference_id": fmt.Sprint(userID), "amount_total": 149900, "currency": "inr",
		"metadata": map[string]any{"user_id": fmt.Sprint(userID), "plan": plan, "months": fmt.Sprint(months), "region": India},
		"payment_intent": map[string]any{
			"id": "pi_" + id, "object": "payment_intent",
			"latest_charge": map[string]any{"id": "ch_" + id, "object": "charge",
				"payment_method_details": map[string]any{"type": "card", "card": map[string]any{"country": country}}},
		},
	}
}

func subscription(id string, userID uint, plan string, months int, status string, periodEnd time.Time) map[string]any {
	return map[string]any{
		"id": id, "object": "subscription", "status": status, "customer": "cus_1",
		"metadata": map[string]any{"user_id": fmt.Sprint(userID)},
		"items": map[string]any{"object": "list", "data": []any{map[string]any{
			"id": "si_1", "object": "subscription_item",
			"current_period_start": periodEnd.AddDate(0, -months, 0).Unix(), "current_period_end": periodEnd.Unix(),
			"price": map[string]any{"id": "price_1", "object": "price", "product": productID(plan),
				"recurring": map[string]any{"interval": "month", "interval_count": months}},
		}}},
	}
}

func signed(t *testing.T, typ string, obj map[string]any) ([]byte, string) {
	t.Helper()
	ev := map[string]any{"id": "evt_1", "object": "event", "type": typ, "api_version": "2020-01-01", "data": map[string]any{"object": obj}}
	payload, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	sp := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: secret})
	return payload, sp.Header
}

func setup(t *testing.T) (*Service, *fakeStripe, *gorm.DB) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(models.All()...); err != nil {
		t.Fatal(err)
	}
	f := newFake()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &Service{DB: db, Stripe: NewClient("sk_test_x", srv.URL), WebhookSecret: secret, AppURL: "https://app.test"}, f, db
}

func newUser(t *testing.T, db *gorm.DB, email string) models.User {
	t.Helper()
	var old []models.User
	db.Where("email = ?", email).Find(&old)
	for _, o := range old {
		db.Where("user_id = ?", o.ID).Delete(&models.Payment{})
		db.Delete(&o)
	}
	ended := time.Now().Add(-time.Hour)
	u := models.User{Email: email, PasswordHash: "x", TrialEndsAt: &ended}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("user_id = ?", u.ID).Delete(&models.Payment{})
		db.Delete(&u)
	})
	return u
}

func reload(t *testing.T, db *gorm.DB, id uint) models.User {
	t.Helper()
	var u models.User
	if err := db.First(&u, id).Error; err != nil {
		t.Fatal(err)
	}
	return u
}

func TestIndiaPass(t *testing.T) {
	s, f, db := setup(t)
	ctx := context.Background()
	u := newUser(t, db, "billing-india@example.com")
	sid := fmt.Sprintf("cs_in_%d", u.ID)
	f.sessions[sid] = passSession(sid, u.ID, models.PlanPro, 1, "IN")

	payload, sig := signed(t, "checkout.session.completed", map[string]any{"id": sid, "object": "checkout.session"})
	if err := s.HandleWebhook(ctx, payload, sig); err != nil {
		t.Fatal(err)
	}
	got := reload(t, db, u.ID)
	p := plans.Of(got, time.Now())
	if p.Tier != plans.Pro || p.Renews || got.PlanUntil == nil || got.PlanUntil.Before(time.Now().AddDate(0, 1, -1)) {
		t.Fatalf("after pass: %+v until %v", p, got.PlanUntil)
	}
	// Stripe can send the same event again: no second month.
	until := *got.PlanUntil
	if err := s.HandleWebhook(ctx, payload, sig); err != nil {
		t.Fatal(err)
	}
	if again := reload(t, db, u.ID); !again.PlanUntil.Equal(until) {
		t.Errorf("a repeated event extended the pass: %v -> %v", until, again.PlanUntil)
	}
	// A second pass starts when the first ends.
	sid2 := sid + "_b"
	f.sessions[sid2] = passSession(sid2, u.ID, models.PlanPro, 3, "IN")
	p2, sig2 := signed(t, "checkout.session.completed", map[string]any{"id": sid2})
	if err := s.HandleWebhook(ctx, p2, sig2); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, db, u.ID); !got.PlanUntil.Equal(until.AddDate(0, 3, 0)) {
		t.Errorf("second pass: until %v, want %v", got.PlanUntil, until.AddDate(0, 3, 0))
	}
	var n int64
	db.Model(&models.Payment{}).Where("user_id = ? AND status = ?", u.ID, models.PaymentPaid).Count(&n)
	if n != 2 {
		t.Errorf("%d payments recorded, want 2", n)
	}
	if len(f.refunds) != 0 {
		t.Errorf("refunded an Indian card")
	}
}

func TestIndiaPassForeignCard(t *testing.T) {
	s, f, db := setup(t)
	u := newUser(t, db, "billing-foreign@example.com")
	sid := fmt.Sprintf("cs_us_card_%d", u.ID)
	f.sessions[sid] = passSession(sid, u.ID, models.PlanStarter, 1, "US")
	payload, sig := signed(t, "checkout.session.completed", map[string]any{"id": sid})
	if err := s.HandleWebhook(context.Background(), payload, sig); err != nil {
		t.Fatal(err)
	}
	if got := reload(t, db, u.ID); plans.Of(got, time.Now()).Tier != plans.Free {
		t.Errorf("a non-Indian card got the India price: %+v", got)
	}
	if len(f.refunds) != 1 || f.refunds[0].Get("payment_intent") != "pi_"+sid {
		t.Errorf("refunds = %v", f.refunds)
	}
	var pay models.Payment
	if err := db.Where("session_id = ?", sid).First(&pay).Error; err != nil || pay.Status != models.PaymentRefunded || pay.Note == "" {
		t.Errorf("payment = %+v, %v", pay, err)
	}
}

func TestSubscription(t *testing.T) {
	s, f, db := setup(t)
	ctx := context.Background()
	u := newUser(t, db, "billing-us@example.com")
	subID := fmt.Sprintf("sub_%d", u.ID)
	periodEnd := time.Now().AddDate(0, 1, 0).Truncate(time.Second)
	f.subs[subID] = subscription(subID, u.ID, models.PlanStarter, 1, "active", periodEnd)
	sid := fmt.Sprintf("cs_sub_%d", u.ID)
	f.sessions[sid] = map[string]any{
		"id": sid, "object": "checkout.session", "mode": "subscription", "status": "complete", "payment_status": "paid",
		"client_reference_id": fmt.Sprint(u.ID), "amount_total": 1900, "currency": "usd",
		"customer":     "cus_1",
		"subscription": subID,
		"metadata":     map[string]any{"user_id": fmt.Sprint(u.ID), "plan": "starter", "months": "1", "region": US},
	}
	payload, sig := signed(t, "checkout.session.completed", map[string]any{"id": sid})
	if err := s.HandleWebhook(ctx, payload, sig); err != nil {
		t.Fatal(err)
	}
	got := reload(t, db, u.ID)
	if got.Plan != models.PlanStarter || !got.PlanRenews || got.StripeSubscriptionID != subID || got.StripeCustomerID != "cus_1" ||
		!got.PlanUntil.Equal(periodEnd.Add(Grace)) {
		t.Fatalf("after subscribing: %+v", got)
	}

	// An upgrade arrives as an update (out-of-date payload; read back).
	f.subs[subID] = subscription(subID, u.ID, models.PlanPro, 3, "active", periodEnd.AddDate(0, 2, 0))
	f.subs[subID]["cancel_at_period_end"] = true
	payload, sig = signed(t, "customer.subscription.updated", map[string]any{"id": subID, "status": "stale"})
	if err := s.HandleWebhook(ctx, payload, sig); err != nil {
		t.Fatal(err)
	}
	got = reload(t, db, u.ID)
	if got.Plan != models.PlanPro || got.PlanMonths != 3 || !got.PlanCancels || !got.PlanUntil.Equal(periodEnd.AddDate(0, 2, 0)) {
		t.Fatalf("after update: %+v", got)
	}

	// While subscribed, Checkout is refused.
	o, _ := FindOffer(US, models.PlanPro, 1)
	var ue UserError
	if _, err := s.Checkout(ctx, &got, o, nil); !errors.As(err, &ue) {
		t.Errorf("checkout while subscribed: %v", err)
	}

	// Ended.
	ended := time.Now().Add(-time.Minute).Truncate(time.Second)
	f.subs[subID]["status"] = "canceled"
	f.subs[subID]["ended_at"] = ended.Unix()
	payload, sig = signed(t, "customer.subscription.deleted", map[string]any{"id": subID})
	if err := s.HandleWebhook(ctx, payload, sig); err != nil {
		t.Fatal(err)
	}
	got = reload(t, db, u.ID)
	if plans.Of(got, time.Now()).Tier != plans.Free || !got.PlanUntil.Equal(ended) {
		t.Fatalf("after cancel: %+v", got)
	}
	if err := s.CancelNow(ctx, &got); err != nil || len(f.canceled) != 0 {
		t.Errorf("canceling an ended subscription: %v %v", err, f.canceled)
	}
}

func TestCheckout(t *testing.T) {
	s, f, db := setup(t)
	ctx := context.Background()
	u := newUser(t, db, "billing-checkout@example.com")
	o, _ := FindOffer(US, models.PlanPro, 3)
	url, err := s.Checkout(ctx, &u, o, nil)
	if err != nil || url == "" {
		t.Fatalf("checkout: %q %v", url, err)
	}
	form := f.created[len(f.created)-1]
	want := map[string]string{
		"mode": "subscription", "line_items[0][price_data][currency]": "usd",
		"line_items[0][price_data][unit_amount]": "9900", "line_items[0][price_data][product]": "hunthq_pro",
		"line_items[0][price_data][recurring][interval_count]": "3", "client_reference_id": fmt.Sprint(u.ID),
		"adaptive_pricing[enabled]": "false", "subscription_data[metadata][plan]": "pro",
	}
	for k, v := range want {
		if form.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, form.Get(k), v)
		}
	}
	if !f.products["hunthq_pro"] {
		t.Error("product wasn't created")
	}
	if got := reload(t, db, u.ID); got.StripeCustomerID != "cus_1" {
		t.Errorf("customer not saved: %q", got.StripeCustomerID)
	}

	in, _ := FindOffer(India, models.PlanStarter, 1)
	if _, err := s.Checkout(ctx, &u, in, nil); err != nil {
		t.Fatal(err)
	}
	form = f.created[len(f.created)-1]
	if form.Get("mode") != "payment" || form.Get("line_items[0][price_data][currency]") != "inr" ||
		form.Get("line_items[0][price_data][unit_amount]") != "79900" || form.Get("allowed_payment_method_types[0]") != "card" ||
		form.Get("line_items[0][price_data][recurring][interval]") != "" {
		t.Errorf("india checkout form: %v", form)
	}
}

func TestBadSignature(t *testing.T) {
	s, _, _ := setup(t)
	payload, _ := signed(t, "checkout.session.completed", map[string]any{"id": "cs_x"})
	var bad BadSignature
	if err := s.HandleWebhook(context.Background(), payload, "t=1,v1=deadbeef"); !errors.As(err, &bad) {
		t.Errorf("err = %v", err)
	}
}

func TestPassGrant(t *testing.T) {
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	end := now.AddDate(0, 0, 10)
	starter := models.User{Plan: models.PlanStarter, PlanUntil: &end}
	pro, _ := FindOffer(India, models.PlanPro, 1)
	g := passGrant(starter, pro, now)
	if g["plan"] != models.PlanPro || !g["plan_until"].(time.Time).Equal(end.AddDate(0, 1, 0)) || g["plan_started_at"] != now {
		t.Errorf("starter -> pro: %v", g)
	}
	fresh := passGrant(models.User{}, pro, now)
	if !fresh["plan_until"].(time.Time).Equal(now.AddDate(0, 1, 0)) {
		t.Errorf("fresh: %v", fresh)
	}
	same := passGrant(models.User{Plan: models.PlanPro, PlanUntil: &end}, pro, now)
	if _, ok := same["plan_started_at"]; ok {
		t.Errorf("extending the same plan keeps its start: %v", same)
	}
}

func TestInvoiceSubscription(t *testing.T) {
	if got := invoiceSubscription(map[string]any{"parent": map[string]any{"subscription_details": map[string]any{"subscription": "sub_9"}}}); got != "sub_9" {
		t.Errorf("new shape: %q", got)
	}
	if got := invoiceSubscription(map[string]any{"subscription": "sub_8"}); got != "sub_8" {
		t.Errorf("old shape: %q", got)
	}
}

func TestPromo(t *testing.T) {
	s, f, db := setup(t)
	ctx := context.Background()
	u := newUser(t, db, "billing-promo@example.com")
	other := newUser(t, db, "billing-promo-2@example.com")
	db.Where("code IN ?", []string{"FREE14", "ONCE", "OLD", "OFF"}).Delete(&models.PromoCode{})
	past := time.Now().Add(-time.Hour)
	codes := []models.PromoCode{
		{Code: "FREE14", TrialDays: 14, Active: true},
		{Code: "ONCE", TrialDays: 7, MaxUses: 1, Active: true},
		{Code: "OLD", TrialDays: 14, Active: true, ExpiresAt: &past},
		{Code: "OFF", TrialDays: 14, Active: false},
	}
	if err := db.Create(&codes).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("promo_code_id IN ?", []uint{codes[0].ID, codes[1].ID}).Delete(&models.PromoRedemption{})
		db.Delete(&codes)
	})

	var ue UserError
	for code, msg := range map[string]string{"nope": "isn't valid", "OLD": "expired", "OFF": "isn't valid", "bad code!": "isn't valid"} {
		if _, err := s.Promo(ctx, u.ID, code); !errors.As(err, &ue) || !strings.Contains(ue.Msg, msg) {
			t.Errorf("Promo(%q) = %v, want %q", code, err, msg)
		}
	}
	p, err := s.Promo(ctx, u.ID, " free14 ")
	if err != nil || p.Code != "FREE14" {
		t.Fatalf("Promo(free14) = %+v, %v", p, err)
	}

	// Not on one-time passes.
	pass, _ := FindOffer(India, models.PlanPro, 1)
	if _, err := s.Checkout(ctx, &u, pass, p); !errors.As(err, &ue) {
		t.Errorf("promo on a pass: %v", err)
	}
	// On a subscription: free days first, card taken now.
	o, _ := FindOffer(US, models.PlanStarter, 1)
	if _, err := s.Checkout(ctx, &u, o, p); err != nil {
		t.Fatal(err)
	}
	form := f.created[len(f.created)-1]
	for k, v := range map[string]string{
		"subscription_data[trial_period_days]": "14", "payment_method_collection": "always",
		"subscription_data[trial_settings][end_behavior][missing_payment_method]": "cancel",
		"metadata[promo]": "FREE14", "subscription_data[metadata][promo_id]": fmt.Sprint(p.ID),
	} {
		if form.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, form.Get(k), v)
		}
	}

	// Checkout completes with nothing to pay yet; the plan runs through the trial.
	subID := fmt.Sprintf("sub_promo_%d", u.ID)
	trialEnd := time.Now().AddDate(0, 0, 14).Truncate(time.Second)
	f.subs[subID] = subscription(subID, u.ID, models.PlanStarter, 1, "trialing", trialEnd)
	sid := fmt.Sprintf("cs_promo_%d", u.ID)
	f.sessions[sid] = map[string]any{
		"id": sid, "object": "checkout.session", "mode": "subscription", "status": "complete",
		"payment_status": "no_payment_required", "client_reference_id": fmt.Sprint(u.ID), "amount_total": 0,
		"currency": "usd", "customer": "cus_1", "subscription": subID,
		"metadata": map[string]any{"user_id": fmt.Sprint(u.ID), "plan": "starter", "months": "1", "region": US,
			"promo": "FREE14", "promo_id": fmt.Sprint(p.ID)},
	}
	for range 2 { // a repeated event changes nothing
		payload, sig := signed(t, "checkout.session.completed", map[string]any{"id": sid})
		if err := s.HandleWebhook(ctx, payload, sig); err != nil {
			t.Fatal(err)
		}
	}
	got := reload(t, db, u.ID)
	if got.Plan != models.PlanStarter || !got.PlanRenews || got.PlanUntil == nil || !got.PlanUntil.Equal(trialEnd.Add(Grace)) {
		t.Fatalf("after promo checkout: %+v", got)
	}
	var pays []models.Payment
	db.Where("user_id = ?", u.ID).Find(&pays)
	if len(pays) != 1 || pays[0].Amount != 0 || !strings.Contains(pays[0].Note, "FREE14") {
		t.Fatalf("payments = %+v", pays)
	}
	if _, err := s.Promo(ctx, u.ID, "FREE14"); !errors.As(err, &ue) || !strings.Contains(ue.Msg, "already used") {
		t.Errorf("second use: %v", err)
	}
	if _, err := s.Promo(ctx, other.ID, "FREE14"); err != nil {
		t.Errorf("another user: %v", err)
	}

	// A code with one use is gone once someone used it.
	once := codes[1]
	db.Create(&models.PromoRedemption{PromoCodeID: once.ID, UserID: u.ID, SessionID: "cs_once"})
	if _, err := s.Promo(ctx, other.ID, "ONCE"); !errors.As(err, &ue) || !strings.Contains(ue.Msg, "used up") {
		t.Errorf("used-up code: %v", err)
	}
}
