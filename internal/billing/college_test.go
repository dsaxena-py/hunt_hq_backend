package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
)

func TestCollegeOffers(t *testing.T) {
	if CollegeRegion(India) != India || CollegeRegion(US) != US || CollegeRegion("") != US {
		t.Error("College students outside India pay in US dollars")
	}
	for _, region := range []string{US, India} {
		os := OffersFor(plans.College, region)
		if len(os) != 6 {
			t.Fatalf("%s: %d college offers", region, len(os))
		}
		for _, o := range os {
			// One-time passes everywhere: an application season, no renewal.
			if !strings.HasPrefix(o.Plan, "college_") || o.Renews || (o.Months != 1 && o.Months != 3 && o.Months != 6) {
				t.Errorf("offer %+v", o)
			}
		}
		for _, o := range OffersFor(plans.Jobs, region) {
			if strings.HasPrefix(o.Plan, "college_") {
				t.Errorf("jobs offers include %s", o.Plan)
			}
		}
	}
	if PlanTitle(models.PlanCollegePro) != "Hunt HQ College Pro" || PlanTitle(models.PlanStarter) != "Hunt HQ Starter" {
		t.Error("plan titles")
	}
	if planOfProduct(productID(models.PlanCollegeStarter)) != models.PlanCollegeStarter {
		t.Error("college products map back to their plans")
	}
}

func TestCollegePassGrant(t *testing.T) {
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	end := now.AddDate(0, 0, 10)
	cpro, _ := FindOffer(India, models.PlanCollegePro, 1)
	cstarter, _ := FindOffer(India, models.PlanCollegeStarter, 1)
	// Starter bought while College Pro runs: stays Pro, starts at its end.
	g := passGrant(models.User{Plan: models.PlanCollegePro, PlanUntil: &end}, cstarter, now)
	if g["plan"] != models.PlanCollegePro || !g["plan_until"].(time.Time).Equal(end.AddDate(0, 1, 0)) {
		t.Errorf("college pro + starter: %v", g)
	}
	// A College pass over a running Jobs pass (Checkout refuses this) starts now.
	g = passGrant(models.User{Plan: models.PlanPro, PlanUntil: &end}, cpro, now)
	if g["plan"] != models.PlanCollegePro || !g["plan_until"].(time.Time).Equal(now.AddDate(0, 1, 0)) {
		t.Errorf("jobs pro -> college pro: %v", g)
	}
	// A season pass lasts six months.
	season, ok := FindOffer(US, models.PlanCollegeStarter, 6)
	if g = passGrant(models.User{}, season, now); !ok || !g["plan_until"].(time.Time).Equal(now.AddDate(0, 6, 0)) || g["plan_renews"] != false {
		t.Errorf("season pass: %v", g)
	}
}

func TestCollegeCheckout(t *testing.T) {
	s, f, db := setup(t)
	ctx := context.Background()
	u := newUser(t, db, "billing-college@example.com")
	o, _ := FindOffer(US, models.PlanCollegePro, 1)
	if _, err := s.Checkout(ctx, &u, o, nil); err != nil {
		t.Fatal(err)
	}
	form := f.created[len(f.created)-1]
	if form.Get("line_items[0][price_data][product]") != "hunthq_college_pro" || form.Get("metadata[plan]") != "college_pro" ||
		form.Get("mode") != "payment" || form.Get("line_items[0][price_data][recurring][interval]") != "" {
		t.Errorf("college checkout form: %v", form)
	}
	if !f.products["hunthq_college_pro"] {
		t.Error("college product wasn't created")
	}

	// One paid plan per account: a running Jobs pass blocks a College one.
	end := time.Now().AddDate(0, 0, 20)
	db.Model(&u).Updates(map[string]any{"plan": models.PlanStarter, "plan_until": end, "plan_renews": false})
	u = reload(t, db, u.ID)
	in, _ := FindOffer(India, models.PlanCollegeStarter, 1)
	_, err := s.Checkout(ctx, &u, in, nil)
	var ue UserError
	if !errors.As(err, &ue) || !strings.Contains(ue.Msg, "one paid plan at a time") {
		t.Errorf("college over a jobs pass: %v", err)
	}
	// The pass gives Jobs Starter, not a College plan (the trial has ended).
	if p, c := plans.Of(u, time.Now()), plans.CollegeOf(u, time.Now()); p.Tier != plans.Starter || c.Paid || c.Tier != plans.Free {
		t.Errorf("jobs %s, college %s", p.Tier, c.Tier)
	}

	// A College pass grants a College plan through the webhook.
	db.Model(&u).Updates(map[string]any{"plan": "", "plan_until": nil})
	sid := fmt.Sprintf("cs_college_%d", u.ID)
	f.sessions[sid] = passSession(sid, u.ID, models.PlanCollegeStarter, 1, "IN")
	payload, sig := signed(t, "checkout.session.completed", map[string]any{"id": sid})
	if err := s.HandleWebhook(ctx, payload, sig); err != nil {
		t.Fatal(err)
	}
	got := reload(t, db, u.ID)
	if c := plans.CollegeOf(got, time.Now()); c.Tier != plans.Starter || !c.Paid || c.College == nil || c.College.Programs != 15 {
		t.Errorf("college plan after pass: %+v", c)
	}
	if p := plans.Of(got, time.Now()); p.Paid {
		t.Errorf("a College pass mustn't give a Jobs plan: %+v", p)
	}
}
