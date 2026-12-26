package router

import (
	"github.com/dsaxena-py/hunt_hq_backend/internal/apply"
	"github.com/dsaxena-py/hunt_hq_backend/internal/ghost"
	"github.com/dsaxena-py/hunt_hq_backend/internal/offer"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/auth"
	"github.com/dsaxena-py/hunt_hq_backend/internal/billing"
	"github.com/dsaxena-py/hunt_hq_backend/internal/colleges"
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/ingest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/interview"
	"github.com/dsaxena-py/hunt_hq_backend/internal/mail"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume"
	"github.com/dsaxena-py/hunt_hq_backend/internal/watch"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Deps struct {
	DB        *gorm.DB
	Ingest    *ingest.Service
	Auth      *auth.Service
	Apply     *apply.Service
	Resume    *resume.Service
	Watch     *watch.Service
	Interview *interview.Service
	Mock      *interview.MockService
	// Ghost judges whether jobs still look open; Offer writes negotiation plans.
	Ghost *ghost.Service
	Offer *offer.Service
	// College reads program pages for College hunt.
	College *colleges.Reader
	// Essays reviews and drafts College hunt essays.
	Essays         *colleges.Essays
	Catalog        *colleges.Catalog
	SignupsEnabled bool
	AdminEmails    []string
	// Mail sends password reset emails; AppURL is the dashboard's address
	// for their links.
	Mail   mail.Sender
	AppURL string
	// Loc is the app's time zone (FETCH_TIMEZONE), for the weekly report.
	Loc *time.Location
	// Billing takes payments through Stripe (nil or disabled without a key).
	Billing *billing.Service
}

func New(d Deps) *gin.Engine {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())
	r.MaxMultipartMemory = 8 << 20

	health := &handlers.HealthHandler{DB: d.DB}
	r.GET("/health", health.Health)

	api := r.Group("/api/v1")
	follow := &handlers.FollowUpHandler{DB: d.DB}

	// Client IPs come from X-Forwarded-For, which the dashboard sets from the
	// visitor's address (gin trusts it by default). The per-email limit
	// applies regardless.
	authH := &handlers.AuthHandler{
		Auth:               d.Auth,
		SignupsEnabled:     d.SignupsEnabled,
		SignInIPLimiter:    auth.NewLimiter(30, 15*time.Minute),
		SignInEmailLimiter: auth.NewLimiter(10, 15*time.Minute),
		SignUpLimiter:      auth.NewLimiter(10, time.Hour),
		Mail:               d.Mail,
		AppURL:             d.AppURL,
	}
	api.POST("/auth/signup", authH.SignUp)
	api.POST("/auth/signin", authH.SignIn)

	account := &handlers.AccountHandler{
		Auth:               d.Auth,
		Mail:               d.Mail,
		AppURL:             d.AppURL,
		ForgotIPLimiter:    auth.NewLimiter(10, time.Hour),
		ForgotEmailLimiter: auth.NewLimiter(3, time.Hour),
		ResetIPLimiter:     auth.NewLimiter(30, 15*time.Minute),
		DeleteLimiter:      auth.NewLimiter(5, 15*time.Minute),
	}
	if d.Billing.Enabled() {
		account.CancelBilling = d.Billing.CancelNow
	}
	if d.Resume != nil && d.Resume.Files.Enabled() {
		account.RemoveFiles = d.Resume.RemoveAll
	}
	api.POST("/auth/password/forgot", account.ForgotPassword)
	api.POST("/auth/password/check", account.CheckReset)
	api.POST("/auth/password/reset", account.ResetPassword)

	// Everything below needs a signed-in user. Routes that call the AI, add
	// searches or watched companies, or send applications check the user's
	// plan (quota, underLimit, canApply in auth.go).
	priv := api.Group("", requireUser(d.Auth), handlers.TrackCountry(d.DB))
	inRegion := handlers.RequireRegion(d.DB)
	priv.POST("/auth/signout", authH.SignOut)
	priv.GET("/auth/me", authH.Me)
	priv.DELETE("/account", account.DeleteAccount)

	// College hunt: the student profile, the university directory and the
	// shortlist (internal/colleges).
	college := &handlers.CollegeHandler{DB: d.DB, Reader: d.College, Essays: d.Essays, Catalog: d.Catalog}
	priv.PATCH("/account/mode", college.SetMode)
	priv.GET("/college/profile", college.GetProfile)
	priv.PUT("/college/profile", college.SaveProfile)
	priv.GET("/universities", college.Universities)
	priv.GET("/universities/:id", college.GetUniversity)
	priv.POST("/universities/:id/courses/read", college.ReadUniversity)
	priv.GET("/courses/:id", college.GetCourse)
	priv.POST("/courses/:id/read", college.ReadCourse)
	priv.POST("/courses/:id/add", underCollegeLimit(d.DB), college.AddCourse)
	priv.POST("/degrees/:id/add", underCollegeLimit(d.DB), college.AddDegree)
	priv.GET("/college/programs", college.Programs)
	priv.POST("/college/programs", underCollegeLimit(d.DB), college.AddProgram)
	priv.POST("/college/programs/from-link", underCollegeLimit(d.DB), college.AddFromLink)
	priv.GET("/college/programs/:id", college.GetProgram)
	priv.POST("/college/programs/:id/read", quota(d.DB, plans.PageRead), college.ReadPage)
	priv.POST("/college/programs/:id/confirm", college.ConfirmDetails)
	priv.PUT("/college/programs/:id/checklist", college.SaveChecklist)
	priv.PATCH("/college/programs/:id", college.UpdateProgram)
	priv.DELETE("/college/programs/:id", college.DeleteProgram)
	priv.GET("/college/essays", college.ListEssays)
	priv.POST("/college/essays", college.AddEssay)
	priv.GET("/college/essays/:id", college.GetEssay)
	priv.PATCH("/college/essays/:id", college.UpdateEssay)
	priv.DELETE("/college/essays/:id", college.DeleteEssay)
	priv.POST("/college/essays/:id/review", quota(d.DB, plans.EssayReview), college.ReviewEssay)
	priv.POST("/college/essays/:id/draft", quota(d.DB, plans.EssayReview), college.DraftEssay)
	priv.GET("/college/letters", college.Letters)
	priv.POST("/college/recommenders", college.AddRecommender)
	priv.PATCH("/college/recommenders/:id", college.UpdateRecommender)
	priv.DELETE("/college/recommenders/:id", college.DeleteRecommender)
	priv.POST("/college/letters", college.AddLetter)
	priv.PATCH("/college/letters/:id", college.UpdateLetter)
	priv.DELETE("/college/letters/:id", college.DeleteLetter)
	priv.GET("/college/visas", college.Visas)
	priv.GET("/college/visas/:country", college.Visa)
	priv.PUT("/college/visas/:country", college.SaveVisa)
	priv.GET("/college/scholarships", college.Scholarships)
	priv.POST("/college/scholarships", college.AddScholarship)
	priv.PATCH("/college/scholarships/:id", college.UpdateScholarship)
	priv.DELETE("/college/scholarships/:id", college.DeleteScholarship)
	priv.GET("/college/compare", college.Compare)

	trial := &handlers.TrialHandler{DB: d.DB, Admins: d.AdminEmails}
	priv.GET("/trial", trial.Get)
	priv.POST("/trial/extension", trial.RequestExtension)
	admin := priv.Group("/admin", trial.RequireAdmin)
	admin.GET("/trial-requests", trial.ListRequests)
	admin.POST("/trial-requests/:id", trial.Decide)
	admin.GET("/claude-usage", (&handlers.UsageHandler{DB: d.DB}).Get)
	admin.GET("/jsearch", (&handlers.PoolHandler{DB: d.DB, Ingest: d.Ingest}).Get)
	promos := &handlers.PromoHandler{DB: d.DB}
	admin.GET("/promo-codes", promos.List)
	admin.POST("/promo-codes", promos.Create)
	admin.PATCH("/promo-codes/:id", promos.Update)

	// The visitor's market (pricing before sign-in), and requests to open
	// in more countries.
	regions := &handlers.RegionHandler{DB: d.DB}
	api.GET("/region", regions.Visitor)
	priv.GET("/region-request", regions.Get)
	priv.POST("/region-request", regions.Request)
	admin.GET("/region-requests", regions.List)

	bill := &handlers.BillingHandler{DB: d.DB, Billing: d.Billing}
	api.POST("/billing/webhook", bill.Webhook)
	priv.GET("/billing", bill.Get)
	priv.GET("/billing/promo", bill.CheckPromo)
	priv.POST("/billing/checkout", bill.Checkout) // checks the market itself (College is open everywhere)
	priv.POST("/billing/portal", bill.Portal)
	priv.POST("/billing/change", bill.Change)

	profile := &handlers.ProfileHandler{DB: d.DB, Resume: d.Resume, Trial: trial}
	priv.GET("/profile", profile.Get)
	priv.PUT("/profile", profile.Update)
	priv.PUT("/profile/resume", quota(d.DB, plans.ResumeRead), profile.UploadResume)
	priv.GET("/profile/resume", profile.DownloadResume)
	priv.DELETE("/profile/resume", profile.DeleteResume)
	priv.PUT("/profile/avatar", profile.PutAvatar)
	priv.GET("/profile/avatar", profile.GetAvatar)
	priv.DELETE("/profile/avatar", profile.DeleteAvatar)
	priv.POST("/profile/resume/read", quota(d.DB, plans.ResumeRead), profile.ReadResume)
	priv.GET("/followups", follow.Due)
	priv.GET("/jobs/:id/follow-up", follow.Get)
	priv.POST("/jobs/:id/follow-up", follow.Sent)
	answers := &handlers.AnswersHandler{DB: d.DB}
	priv.GET("/answers", answers.List)
	priv.POST("/answers", answers.Save)
	priv.PATCH("/answers/:id", answers.Update)
	priv.DELETE("/answers/:id", answers.Delete)
	priv.GET("/resumes", profile.ListResumes)
	priv.POST("/resumes", quota(d.DB, plans.ResumeRead), profile.AddResume)
	priv.PUT("/resumes/:id", quota(d.DB, plans.ResumeRead), profile.ReplaceResume)
	priv.PATCH("/resumes/:id", profile.UpdateResume)
	priv.DELETE("/resumes/:id", profile.DeleteResume)
	priv.GET("/resumes/:id/file", profile.DownloadResume)
	priv.POST("/resumes/:id/read", quota(d.DB, plans.ResumeRead), profile.ReadResume)

	prefs := &handlers.PreferencesHandler{DB: d.DB}
	priv.GET("/preferences", prefs.Get)
	priv.PATCH("/preferences", prefs.Update)
	priv.POST("/hidden-companies", prefs.Hide)
	priv.DELETE("/hidden-companies/:id", prefs.Unhide)
	// The daily email's unsubscribe link (no session).
	api.POST("/email/unsubscribe", handlers.Unsubscribe(d.DB))
	// Answers to the "did they reply?" email (signed links, no session).
	api.GET("/email/reply", follow.ReplyInfo)
	api.POST("/email/reply", follow.Reply)

	gh := d.Ghost
	if gh == nil {
		gh = &ghost.Service{DB: d.DB}
	}
	jobs := &handlers.JobsHandler{DB: d.DB, Ghost: gh}
	priv.GET("/jobs", jobs.List)
	priv.GET("/jobs/:id", jobs.Get)
	priv.PATCH("/jobs/:id", jobs.Update)
	priv.GET("/jobs/:id/freshness", jobs.Freshness)
	priv.GET("/companies/replies", jobs.Replies)

	off := d.Offer
	if off == nil {
		off = &offer.Service{DB: d.DB}
	}
	offerH := &handlers.OfferHandler{DB: d.DB, Offer: off}
	priv.GET("/jobs/:id/offer", offerH.Get)
	priv.PUT("/jobs/:id/offer", offerH.Save)
	priv.PATCH("/jobs/:id/offer", offerH.Result)
	priv.DELETE("/jobs/:id/offer", offerH.Delete)
	priv.POST("/jobs/:id/offer/plan", quota(d.DB, plans.OfferPlan), offerH.Plan)
	priv.GET("/visa-data", jobs.VisaData)

	review := &handlers.ResumeReviewHandler{DB: d.DB, Resume: d.Resume}
	priv.GET("/jobs/:id/resume-review", review.Get)
	priv.POST("/jobs/:id/resume-review", quota(d.DB, plans.ResumeCheck), review.Start)
	priv.PUT("/jobs/:id/resume-review/selection", review.Select)
	priv.GET("/jobs/:id/resume.pdf", review.PDF)

	src := &handlers.SourcesHandler{DB: d.DB}
	if d.Ingest != nil {
		src.Match = d.Ingest.MatchNow
	}
	priv.GET("/search-queries", src.ListSearchQueries)
	priv.POST("/search-queries", inRegion, underLimit(d.DB, &models.SearchQuery{}, func(l plans.Limits) int { return l.Searches }, "saved search", "saved searches"), src.CreateSearchQuery)
	priv.PATCH("/search-queries/:id", src.UpdateSearchQuery)
	priv.DELETE("/search-queries/:id", src.DeleteSearchQuery)
	priv.GET("/workday-companies", src.ListWorkdayCompanies)
	priv.POST("/workday-companies", src.CreateWorkdayCompany)
	priv.PATCH("/workday-companies/:id", src.UpdateWorkdayCompany)
	priv.DELETE("/workday-companies/:id", src.DeleteWorkdayCompany)

	watchH := &handlers.WatchHandler{DB: d.DB, Watch: d.Watch}
	priv.GET("/watchlist", watchH.List)
	priv.POST("/watchlist", inRegion, underLimit(d.DB, &models.WatchedCompany{}, func(l plans.Limits) int { return l.Watchlist }, "watched company", "watched companies"), watchH.Create)
	priv.PATCH("/watchlist/:id", watchH.Update)
	priv.DELETE("/watchlist/:id", watchH.Delete)
	priv.POST("/watchlist/:id/check", watchH.Check)

	alerts := &handlers.AlertsHandler{DB: d.DB}
	priv.GET("/alerts", alerts.List)
	priv.POST("/alerts/read", alerts.MarkRead)

	prepH := &handlers.InterviewHandler{DB: d.DB, Interview: d.Interview}
	priv.GET("/jobs/:id/interview-prep", prepH.Get)
	priv.POST("/jobs/:id/interview-prep", quota(d.DB, plans.InterviewPrep), prepH.Start)

	mock := d.Mock
	if mock == nil {
		mock = &interview.MockService{DB: d.DB}
	}
	mockH := &handlers.MockHandler{DB: d.DB, Mock: mock}
	priv.GET("/jobs/:id/mock-interviews", mockH.List)
	priv.POST("/jobs/:id/mock-interviews", quota(d.DB, plans.MockInterview), mockH.Start)
	priv.GET("/mock-interviews/:id", mockH.Get)
	priv.POST("/mock-interviews/:id/answer", mockH.Answer)
	priv.DELETE("/mock-interviews/:id", mockH.Delete)

	optH := &handlers.OPTHandler{DB: d.DB}
	priv.GET("/opt", optH.Get)
	priv.PUT("/opt", optH.Save)
	priv.DELETE("/opt", optH.Delete)

	h1b := &handlers.H1BHandler{DB: d.DB}
	priv.GET("/h1b/employers", h1b.Employers)
	priv.GET("/h1b/wages", h1b.Wages)

	reportH := &handlers.ReportHandler{DB: d.DB, Loc: d.Loc}
	priv.GET("/report", reportH.Get)

	fetch := &handlers.FetchHandler{DB: d.DB, Service: d.Ingest}
	priv.GET("/fetch-runs", fetch.List)
	priv.GET("/fetch-runs/:id", fetch.Get)

	apps := &handlers.ApplicationHandler{DB: d.DB, Apply: d.Apply}
	priv.GET("/applications", apps.List)
	priv.POST("/applications/prepare", canApply, apps.Prepare)
	priv.POST("/applications/approve", canApply, apps.Approve)
	priv.GET("/applications/:id", apps.Get)
	priv.PATCH("/applications/:id", apps.Update)
	priv.DELETE("/applications/:id", apps.Delete)

	ext := &handlers.ExtensionHandler{DB: d.DB, Auth: d.Auth, Apply: d.Apply}
	priv.GET("/extension", ext.Status)
	priv.POST("/extension/token", ext.Connect)
	priv.DELETE("/extension/token", ext.Disconnect)
	priv.GET("/jobs/:id/auto-apply", ext.JobOptions)
	priv.POST("/jobs/:id/auto-apply", canApply, ext.AutoApply)

	// The browser extension, with its own token.
	extAPI := api.Group("/ext", requireExtension(d.Auth))
	extAPI.GET("/session", ext.Session)
	extAPI.GET("/queue", ext.Queue)
	extAPI.POST("/applications/:id/start", canApply, ext.Start)
	extAPI.POST("/applications/:id/resolve", canApply, ext.Resolve)
	extAPI.GET("/applications/:id/resume", ext.Resume)
	extAPI.GET("/applications/:id/cover-letter", ext.CoverLetter)
	extAPI.POST("/applications/:id/status", ext.Report)

	return r
}
