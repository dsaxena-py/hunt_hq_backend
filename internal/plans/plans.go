// Package plans works out what each user may do: their plan (Free, the
// free trial, Starter or Pro), its limits, and how much of them is used.
// Paid plans come from Stripe (internal/billing); the frontend's pricing
// and Terms (src/lib/plans.ts, src/lib/legal.ts) must match these numbers.
package plans

import (
	"context"
	"fmt"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

// Tier is a plan's name.
type Tier string

const (
	Free    Tier = "free"
	Trial   Tier = "trial"
	Starter Tier = models.PlanStarter
	Pro     Tier = models.PlanPro
)

// Limits are what a plan allows. Searches and Watchlist are how many can
// be saved at once. Applications are per 24 hours on paid plans and in
// total during the trial. The rest are per 30 days (in total during the
// trial).
type Limits struct {
	Searches       int `json:"searches"`
	Watchlist      int `json:"watchlist"`
	Applications   int `json:"applications"`
	ResumeChecks   int `json:"resume_checks"`
	InterviewPreps int `json:"interview_preps"`
	ResumeReads    int `json:"resume_reads"`
	MockInterviews int `json:"mock_interviews"`
	OfferPlans     int `json:"offer_plans"`
}

var limits = map[Tier]Limits{
	Free:    {Searches: 1, Watchlist: 1, Applications: 0, ResumeChecks: 3, InterviewPreps: 1, ResumeReads: 3, MockInterviews: 1, OfferPlans: 1},
	Trial:   {Searches: 3, Watchlist: 5, Applications: 10, ResumeChecks: 5, InterviewPreps: 3, ResumeReads: 5, MockInterviews: 2, OfferPlans: 2},
	Starter: {Searches: 3, Watchlist: 5, Applications: 10, ResumeChecks: 30, InterviewPreps: 5, ResumeReads: 10, MockInterviews: 5, OfferPlans: 5},
	Pro:     {Searches: 10, Watchlist: 25, Applications: 25, ResumeChecks: 100, InterviewPreps: 20, ResumeReads: 20, MockInterviews: 20, OfferPlans: 20},
}

// LimitsFor returns a tier's limits.
func LimitsFor(t Tier) Limits { return limits[t] }

// Kinds of counted uses (models.QuotaUse.Kind).
const (
	ResumeCheck   = "resume_check"
	InterviewPrep = "interview_prep"
	ResumeRead    = "resume_read"
	MockInterview = "mock_interview"
	OfferPlan     = "offer_plan"
)

// Month is the window for monthly allowances.
const Month = 30 * 24 * time.Hour

// Grace keeps a renewing subscription's plan on for a little while past
// the period end, so a renewal webhook that's late doesn't pause anyone.
const Grace = 2 * 24 * time.Hour

// Plan is where a user stands now.
type Plan struct {
	Tier   Tier   `json:"tier"`
	Limits Limits `json:"limits"`
	// Until: when a paid plan or the trial ends (nil on Free). For a
	// renewing subscription, the next renewal date (access runs Grace
	// past it).
	Until *time.Time `json:"until"`
	// Paid plans: 1 or 3 months; Renews for subscriptions; Cancels when a
	// subscription is set to end at Until.
	Months  int    `json:"months,omitempty"`
	Renews  bool   `json:"renews"`
	Cancels bool   `json:"cancels"`
	Status  string `json:"status,omitempty"`
	Paid    bool   `json:"paid"`
	// Monthly allowances (and the trial's totals) count from PeriodStart;
	// applications from AppsStart.
	PeriodStart time.Time `json:"period_start"`
	AppsStart   time.Time `json:"-"`
}

// Of works out a user's plan as of now.
func Of(u models.User, now time.Time) Plan {
	if u.Plan != "" && u.PlanUntil != nil && u.PlanUntil.After(now) && (u.Plan == models.PlanStarter || u.Plan == models.PlanPro) {
		t := Tier(u.Plan)
		start := now.Add(-Month)
		if u.PlanStartedAt != nil && u.PlanStartedAt.After(start) {
			start = *u.PlanStartedAt
		}
		until := *u.PlanUntil
		if u.PlanRenews && !u.PlanCancels {
			until = until.Add(-Grace)
		}
		return Plan{
			Tier: t, Limits: limits[t], Until: &until, Paid: true,
			Months: u.PlanMonths, Renews: u.PlanRenews, Cancels: u.PlanCancels, Status: u.SubscriptionStatus,
			PeriodStart: start, AppsStart: now.Add(-24 * time.Hour),
		}
	}
	trial := u.TrialAt(now)
	if trial.Active {
		end := trial.EndsAt
		return Plan{Tier: Trial, Limits: limits[Trial], Until: &end, PeriodStart: u.CreatedAt, AppsStart: u.CreatedAt}
	}
	start := now.Add(-Month)
	if trial.EndsAt.After(start) {
		start = trial.EndsAt
	}
	// A paid plan that ended also starts a fresh month.
	if u.PlanUntil != nil && u.PlanUntil.After(start) && !u.PlanUntil.After(now) {
		start = *u.PlanUntil
	}
	return Plan{Tier: Free, Limits: limits[Free], PeriodStart: start, AppsStart: now.Add(-24 * time.Hour)}
}

// Limit is the allowance for a counted kind.
func (p Plan) Limit(kind string) int {
	switch kind {
	case ResumeCheck:
		return p.Limits.ResumeChecks
	case InterviewPrep:
		return p.Limits.InterviewPreps
	case ResumeRead:
		return p.Limits.ResumeReads
	case MockInterview:
		return p.Limits.MockInterviews
	case OfferPlan:
		return p.Limits.OfferPlans
	}
	return 0
}

// Name is the plan's display name.
func (t Tier) Name() string {
	switch t {
	case Trial:
		return "free trial"
	case Starter:
		return "Starter plan"
	case Pro:
		return "Pro plan"
	}
	return "Free plan"
}

var kindNames = map[string][2]string{
	ResumeCheck:   {"resume check", "resume checks"},
	InterviewPrep: {"interview prep", "interview preps"},
	ResumeRead:    {"resume read", "resume reads"},
	MockInterview: {"mock interview", "mock interviews"},
	OfferPlan:     {"offer plan", "offer plans"},
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (p Plan) period() string {
	if p.Tier == Trial {
		return "during the trial"
	}
	return "in 30 days"
}

func (p Plan) upgrade() string {
	if p.Tier == Pro {
		return "It frees up as older ones pass 30 days."
	}
	return "Upgrade on the Plans page for more."
}

// UsedUpMessage explains that a counted kind's allowance is used up.
func (p Plan) UsedUpMessage(kind string) string {
	n := kindNames[kind]
	limit := p.Limit(kind)
	if limit == 0 {
		return fmt.Sprintf("The %s doesn't include %s. %s", p.Tier.Name(), n[1], p.upgrade())
	}
	return fmt.Sprintf("You've used all %s on the %s %s. %s", plural(limit, n[0], n[1]), p.Tier.Name(), p.period(), p.upgrade())
}

// CountMessage explains that a saved-items limit is reached.
func (p Plan) CountMessage(limit int, one, many string) string {
	more := "Upgrade on the Plans page to add more, or remove one first."
	if p.Tier == Pro {
		more = "Remove one to add another."
	}
	return fmt.Sprintf("The %s allows %s. %s", p.Tier.Name(), plural(limit, one, many), more)
}

// ApplicationsMessage explains that no more applications can be prepared.
func (p Plan) ApplicationsMessage() string {
	switch {
	case p.Limits.Applications == 0:
		return fmt.Sprintf("The %s doesn't include preparing or sending applications. Upgrade on the Plans page to use auto apply.", p.Tier.Name())
	case p.Tier == Trial:
		return fmt.Sprintf("You've used all %d applications in the free trial. Upgrade on the Plans page to keep applying.", p.Limits.Applications)
	}
	return fmt.Sprintf("You've prepared %d applications in the last 24 hours, the most the %s allows. More can be prepared as that frees up.", p.Limits.Applications, p.Tier.Name())
}

// Used counts uses of a kind since the plan's period start.
func Used(ctx context.Context, db *gorm.DB, userID uint, kind string, since time.Time) (int, error) {
	var n int64
	err := db.WithContext(ctx).Model(&models.QuotaUse{}).
		Where("user_id = ? AND kind = ? AND created_at >= ?", userID, kind, since).Count(&n).Error
	return int(n), err
}

// Take records one use of kind if the plan has any left, and returns its
// ID (0 when used up). A per-user lock keeps two requests from both taking
// the last one.
func Take(ctx context.Context, db *gorm.DB, u models.User, kind string, now time.Time) (uint, Plan, error) {
	p := Of(u, now)
	limit := p.Limit(kind)
	var id uint
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", fmt.Sprintf("quota:%d:%s", u.ID, kind)).Error; err != nil {
			return err
		}
		used, err := Used(ctx, tx, u.ID, kind, p.PeriodStart)
		if err != nil || used >= limit {
			return err
		}
		use := models.QuotaUse{UserID: u.ID, Kind: kind}
		if err := tx.Create(&use).Error; err != nil {
			return err
		}
		id = use.ID
		return nil
	})
	return id, p, err
}

// Release gives back a use whose request failed.
func Release(ctx context.Context, db *gorm.DB, id uint) error {
	return db.WithContext(ctx).Delete(&models.QuotaUse{}, id).Error
}

// ApplicationsUsed counts applications created since the plan's AppsStart.
func ApplicationsUsed(ctx context.Context, db *gorm.DB, userID uint, p Plan) (int, error) {
	var n int64
	err := db.WithContext(ctx).Model(&models.Application{}).
		Where("user_id = ? AND created_at >= ?", userID, p.AppsStart).Count(&n).Error
	return int(n), err
}

// ApplicationsLeft is how many more applications the user may prepare now.
func ApplicationsLeft(ctx context.Context, db *gorm.DB, u models.User, now time.Time) (int, Plan, error) {
	p := Of(u, now)
	if p.Limits.Applications == 0 {
		return 0, p, nil
	}
	used, err := ApplicationsUsed(ctx, db, u.ID, p)
	if err != nil {
		return 0, p, err
	}
	return max(0, p.Limits.Applications-used), p, nil
}

// ApplicationsLeftFor loads the user and returns ApplicationsLeft.
func ApplicationsLeftFor(ctx context.Context, db *gorm.DB, userID uint) (int, error) {
	var u models.User
	if err := db.WithContext(ctx).First(&u, userID).Error; err != nil {
		return 0, err
	}
	n, _, err := ApplicationsLeft(ctx, db, u, time.Now())
	return n, err
}

// ForUsers works out the plans of the given users (all users when ids is
// nil).
func ForUsers(ctx context.Context, db *gorm.DB, ids []uint) (map[uint]Plan, error) {
	var users []models.User
	q := db.WithContext(ctx)
	if ids != nil {
		if len(ids) == 0 {
			return map[uint]Plan{}, nil
		}
		q = q.Where("id IN ?", ids)
	}
	if err := q.Find(&users).Error; err != nil {
		return nil, err
	}
	now := time.Now()
	out := make(map[uint]Plan, len(users))
	for _, u := range users {
		out[u.ID] = Of(u, now)
	}
	return out, nil
}

// Usage is what the user has used of their plan.
type Usage struct {
	Searches       int `json:"searches"`
	Watchlist      int `json:"watchlist"`
	Applications   int `json:"applications"`
	ResumeChecks   int `json:"resume_checks"`
	InterviewPreps int `json:"interview_preps"`
	ResumeReads    int `json:"resume_reads"`
	MockInterviews int `json:"mock_interviews"`
	OfferPlans     int `json:"offer_plans"`
}

// UsageOf counts the user's use of each limit.
func UsageOf(ctx context.Context, db *gorm.DB, u models.User, p Plan) (Usage, error) {
	var us Usage
	var n int64
	d := db.WithContext(ctx)
	if err := d.Model(&models.SearchQuery{}).Where("user_id = ?", u.ID).Count(&n).Error; err != nil {
		return us, err
	}
	us.Searches = int(n)
	if err := d.Model(&models.WatchedCompany{}).Where("user_id = ?", u.ID).Count(&n).Error; err != nil {
		return us, err
	}
	us.Watchlist = int(n)
	var err error
	if us.Applications, err = ApplicationsUsed(ctx, db, u.ID, p); err != nil {
		return us, err
	}
	for kind, dst := range map[string]*int{ResumeCheck: &us.ResumeChecks, InterviewPrep: &us.InterviewPreps, ResumeRead: &us.ResumeReads, MockInterview: &us.MockInterviews, OfferPlan: &us.OfferPlans} {
		if *dst, err = Used(ctx, db, u.ID, kind, p.PeriodStart); err != nil {
			return us, err
		}
	}
	return us, nil
}
