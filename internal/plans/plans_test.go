package plans

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func ptr(t time.Time) *time.Time { return &t }

func TestOf(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	signup := now.AddDate(0, 0, -5)

	trial := models.User{CreatedAt: signup, TrialEndsAt: ptr(signup.AddDate(0, 0, models.TrialDays))}
	if p := Of(trial, now); p.Tier != Trial || p.Limits.Applications != 10 || !p.PeriodStart.Equal(signup) || !p.AppsStart.Equal(signup) {
		t.Errorf("trial: %+v", p)
	}

	ended := models.User{CreatedAt: now.AddDate(0, 0, -20), TrialEndsAt: ptr(now.AddDate(0, 0, -6))}
	p := Of(ended, now)
	if p.Tier != Free || p.Limits.Searches != 1 || p.Limits.Applications != 0 {
		t.Errorf("after trial: %+v", p)
	}
	if !p.PeriodStart.Equal(*ended.TrialEndsAt) {
		t.Errorf("free month starts at the trial's end, got %v", p.PeriodStart)
	}

	long := models.User{CreatedAt: now.AddDate(0, -6, 0), TrialEndsAt: ptr(now.AddDate(0, -5, 0))}
	if p := Of(long, now); !p.PeriodStart.Equal(now.Add(-Month)) {
		t.Errorf("free: rolling 30 days, got %v", p.PeriodStart)
	}

	started := now.AddDate(0, 0, -3)
	pro := ended
	pro.Plan, pro.PlanUntil, pro.PlanStartedAt, pro.PlanMonths = models.PlanPro, ptr(now.AddDate(0, 1, 0)), &started, 1
	p = Of(pro, now)
	if p.Tier != Pro || !p.Paid || p.Limits.Searches != 10 || !p.PeriodStart.Equal(started) || !p.AppsStart.Equal(now.Add(-24*time.Hour)) {
		t.Errorf("pro: %+v", p)
	}

	lapsed := pro
	lapsed.PlanUntil = ptr(now.Add(-time.Hour))
	if p := Of(lapsed, now); p.Tier != Free || !p.PeriodStart.Equal(*lapsed.PlanUntil) {
		t.Errorf("lapsed pro: %+v", p)
	}

	bogus := ended
	bogus.Plan, bogus.PlanUntil = "platinum", ptr(now.AddDate(1, 0, 0))
	if p := Of(bogus, now); p.Tier != Free {
		t.Errorf("unknown plan names give nothing: %+v", p)
	}
}

func TestMessages(t *testing.T) {
	free := Plan{Tier: Free, Limits: LimitsFor(Free)}
	if m := free.UsedUpMessage(ResumeCheck); !strings.Contains(m, "all 3 resume checks on the Free plan in 30 days") || !strings.Contains(m, "Upgrade") {
		t.Errorf("free: %q", m)
	}
	if m := free.ApplicationsMessage(); !strings.Contains(m, "doesn't include") {
		t.Errorf("free apps: %q", m)
	}
	pro := Plan{Tier: Pro, Limits: LimitsFor(Pro)}
	if m := pro.UsedUpMessage(InterviewPrep); strings.Contains(m, "Upgrade") {
		t.Errorf("pro has nothing to upgrade to: %q", m)
	}
	if m := (Plan{Tier: Trial, Limits: LimitsFor(Trial)}).CountMessage(3, "saved search", "saved searches"); !strings.Contains(m, "free trial allows 3 saved searches") {
		t.Errorf("count: %q", m)
	}
}

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := gorm.Open(postgres.Open(url), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(models.All()...); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestTake(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	now := time.Now()
	u := models.User{Email: "quota-take@example.com", PasswordHash: "x", TrialEndsAt: ptr(now.Add(-time.Hour))}
	db.Where("email = ?", u.Email).Delete(&models.User{})
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("user_id = ?", u.ID).Delete(&models.QuotaUse{})
		db.Delete(&u)
	})
	// Free: 1 interview prep. Uses from before the plan's period don't count.
	db.Create(&models.QuotaUse{UserID: u.ID, Kind: InterviewPrep, CreatedAt: now.Add(-2 * time.Hour)})
	id, _, err := Take(ctx, db, u, InterviewPrep, now)
	if err != nil || id == 0 {
		t.Fatalf("first: %d %v", id, err)
	}
	if id2, _, _ := Take(ctx, db, u, InterviewPrep, now); id2 != 0 {
		t.Fatal("second interview prep on Free was allowed")
	}
	if err := Release(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	if id3, _, _ := Take(ctx, db, u, InterviewPrep, now); id3 == 0 {
		t.Fatal("a released use should be available again")
	}
	if id4, _, _ := Take(ctx, db, u, "unknown", now); id4 != 0 {
		t.Fatal("unknown kinds have no allowance")
	}

	left, p, err := ApplicationsLeft(ctx, db, u, now)
	if err != nil || left != 0 || p.Tier != Free {
		t.Errorf("free applications: %d %v %v", left, p.Tier, err)
	}
	usage, err := UsageOf(ctx, db, u, Of(u, now))
	if err != nil || usage.InterviewPreps != 1 {
		t.Errorf("usage: %+v %v", usage, err)
	}
}

func TestCollegePlans(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	until := now.AddDate(0, 1, 0)
	old := now.AddDate(0, -2, 0) // trial long over

	// The trial covers both products.
	trial := models.User{CreatedAt: now.AddDate(0, 0, -1)}
	if Of(trial, now).Tier != Trial || CollegeOf(trial, now).Tier != Trial {
		t.Error("the trial covers Jobs and College")
	}
	if c := CollegeOf(trial, now); c.Product != College || c.College == nil || c.College.Programs != 15 || c.Limits != (Limits{}) {
		t.Errorf("college trial: %+v", c)
	}
	if j := Of(trial, now); j.Product != Jobs || j.College != nil {
		t.Errorf("jobs trial: %+v", j)
	}

	// A paid plan covers only its own product.
	college := models.User{CreatedAt: old, Plan: models.PlanCollegePro, PlanUntil: &until}
	if c, j := CollegeOf(college, now), Of(college, now); c.Tier != Pro || !c.Paid || j.Tier != Free || j.Paid {
		t.Errorf("college pro: college %s, jobs %s", c.Tier, j.Tier)
	}
	jobs := models.User{CreatedAt: old, Plan: models.PlanStarter, PlanUntil: &until}
	if c, j := CollegeOf(jobs, now), Of(jobs, now); c.Tier != Free || j.Tier != Starter {
		t.Errorf("jobs starter: college %s, jobs %s", c.Tier, j.Tier)
	}

	// ForMode follows the user's mode; ForKind the kind's product.
	college.Mode = models.ModeCollege
	if ForMode(college, now).Tier != Pro || ForMode(jobs, now).Tier != Starter {
		t.Error("ForMode")
	}
	if ForKind(college, PageRead, now).Limit(PageRead) != 100 || ForKind(college, ResumeCheck, now).Limit(ResumeCheck) != limits[Free].ResumeChecks {
		t.Error("ForKind")
	}
	if Of(college, now).Limit(PageRead) != 0 {
		t.Error("a Jobs plan has no page reads")
	}
	for plan, want := range map[string][2]string{
		models.PlanStarter: {"starter", Jobs}, models.PlanCollegePro: {"pro", College}, "": {"", ""}, "gold": {"", ""},
	} {
		if tier, prod := TierOf(plan); string(tier) != want[0] || prod != want[1] {
			t.Errorf("TierOf(%q) = %s %s", plan, tier, prod)
		}
	}
	if PlanName(Pro, College) != models.PlanCollegePro || PlanName(Starter, Jobs) != models.PlanStarter {
		t.Error("PlanName")
	}
	if msg := CollegeOf(models.User{CreatedAt: old}, now).UsedUpMessage(EssayReview); !strings.Contains(msg, "1 essay review") {
		t.Errorf("message: %s", msg)
	}
}
