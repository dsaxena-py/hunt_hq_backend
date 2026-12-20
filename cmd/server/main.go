package main

import (
	"context"
	"errors"
	"github.com/dsaxena-py/hunt_hq_backend/internal/apply"
	"github.com/dsaxena-py/hunt_hq_backend/internal/capexempt"
	"github.com/dsaxena-py/hunt_hq_backend/internal/colleges"
	"github.com/dsaxena-py/hunt_hq_backend/internal/companies"
	"github.com/dsaxena-py/hunt_hq_backend/internal/digest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/followup"
	"github.com/dsaxena-py/hunt_hq_backend/internal/ghost"
	"github.com/dsaxena-py/hunt_hq_backend/internal/india"
	"github.com/dsaxena-py/hunt_hq_backend/internal/match"
	"github.com/dsaxena-py/hunt_hq_backend/internal/offer"
	"github.com/dsaxena-py/hunt_hq_backend/internal/reminders"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/auth"
	"github.com/dsaxena-py/hunt_hq_backend/internal/billing"
	"github.com/dsaxena-py/hunt_hq_backend/internal/claude"
	"github.com/dsaxena-py/hunt_hq_backend/internal/config"
	"github.com/dsaxena-py/hunt_hq_backend/internal/database"
	"github.com/dsaxena-py/hunt_hq_backend/internal/files"
	"github.com/dsaxena-py/hunt_hq_backend/internal/ingest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/interview"
	"github.com/dsaxena-py/hunt_hq_backend/internal/mail"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
	"github.com/dsaxena-py/hunt_hq_backend/internal/report"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume"
	"github.com/dsaxena-py/hunt_hq_backend/internal/router"
	"github.com/dsaxena-py/hunt_hq_backend/internal/scheduler"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/boards"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/jsearch"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/workday"
	"github.com/dsaxena-py/hunt_hq_backend/internal/usage"
	"github.com/dsaxena-py/hunt_hq_backend/internal/watch"
	"github.com/gin-gonic/gin"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if cfg.Env == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	// Heroku stops a web process that hasn't bound $PORT within 60 seconds,
	// and migrating over the Supabase pooler can take longer than that. So
	// listen straight away and answer 503 until everything is set up.
	var app atomic.Pointer[http.Handler]
	srv := &http.Server{
		Addr: ":" + cfg.Port,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if h := app.Load(); h != nil {
				(*h).ServeHTTP(w, r)
				return
			}
			w.Header().Set("Retry-After", "5")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"The server is starting. Try again in a few seconds.","code":"starting"}`))
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		log.Printf("listening on :%s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server: %v", err)
		}
	}()

	db, err := database.Connect(cfg.DB, cfg.Env == "development")
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer database.Close(db)
	log.Println("connected to postgres")

	if err := database.Migrate(db); err != nil {
		log.Fatalf("migrate: %v", err)
	}

	log.Println("migrated")

	// Slow one-off work runs after the server is up.
	go func() {
		ctx := context.Background()
		if n, err := colleges.Seed(ctx, db); err != nil {
			log.Printf("seed universities: %v", err)
		} else if n > 0 {
			log.Printf("added %d universities to the directory", n)
		}
		if err := ingest.BackfillWorkSite(ctx, db); err != nil {
			log.Printf("backfill work site: %v", err)
		}
		if err := ingest.BackfillVisa(ctx, db); err != nil {
			log.Printf("backfill visa: %v", err)
		}
		if err := companies.BackfillStaffing(ctx, db); err != nil {
			log.Printf("backfill staffing: %v", err)
		}
		if err := india.Backfill(ctx, db); err != nil {
			log.Printf("notice period backfill: %v", err)
		}
		capexempt.Backfill(ctx, db)
		ghost.Backfill(ctx, db)
		if err := match.Backfill(ctx, db); err != nil {
			log.Printf("backfill match scores: %v", err)
		}
	}()

	svc := &ingest.Service{
		DB:                db,
		JSearch:           jsearch.New(cfg.JSearchAPIKey),
		Workday:           workday.New(),
		WorkdayMaxAgeDays: cfg.WorkdayMaxAgeDays,
		JobMaxAgeDays:     cfg.JobMaxAgeDays,
		Budget: ingest.Budget{Daily: cfg.JSearchDailyBudget, Monthly: cfg.JSearchMonthlyBudget,
			Reserve: cfg.JSearchReserve, MaxPages: cfg.JSearchMaxPages},
	}
	if err := ingest.CloseStaleRuns(context.Background(), db); err != nil {
		log.Printf("close unfinished fetch runs: %v", err)
	}
	if cfg.JSearchBaseURL != "" {
		svc.JSearch.BaseURL = cfg.JSearchBaseURL
	}
	if cfg.JSearchAPIKey == "" {
		log.Println("warning: JSEARCH_API_KEY is not set; JSearch queries will be skipped")
	}
	if os.Getenv("API_TOKEN") != "" {
		log.Println("note: API_TOKEN is no longer used; the API now uses account sign-in")
	}
	prep := &apply.Service{
		DB:                db,
		GreenhouseBaseURL: cfg.GreenhouseBaseURL,
		MaxPerRun:         cfg.PrepareMaxPerRun,
		MaxPerDay:         cfg.PrepareMaxPerDay,
		Allowance: func(ctx context.Context, userID uint) (int, string, error) {
			var u models.User
			if err := db.WithContext(ctx).First(&u, userID).Error; err != nil {
				return 0, "", err
			}
			left, p, err := plans.ApplicationsLeft(ctx, db, u, time.Now())
			return left, p.ApplicationsMessage(), err
		},
	}
	payments := &billing.Service{DB: db, WebhookSecret: cfg.StripeWebhookSecret, AppURL: cfg.AppURL}
	if cfg.StripeSecretKey != "" {
		payments.Stripe = billing.NewClient(cfg.StripeSecretKey, cfg.StripeBaseURL)
		if cfg.StripeWebhookSecret == "" {
			log.Println("warning: STRIPE_WEBHOOK_SECRET is not set; payments won't be applied")
		}
	} else {
		log.Println("note: STRIPE_SECRET_KEY is not set; plans can't be bought")
	}
	resumes := &resume.Service{DB: db}
	switch fc := cfg.Files; {
	case fc.Configured():
		store, err := files.New(fc)
		if err != nil {
			log.Fatalf("file storage: %v", err)
		}
		resumes.Files, prep.Files = store, store
		log.Printf("resume files are stored in the %s bucket", fc.Bucket)
	case fc.Endpoint != "" || fc.Bucket != "" || fc.AccessKey != "" || fc.SecretKey != "":
		log.Println("warning: some S3_* settings are missing (S3_ENDPOINT, S3_BUCKET, S3_ACCESS_KEY_ID, S3_SECRET_ACCESS_KEY); resume files stay in the database")
	default:
		log.Println("note: S3_BUCKET is not set; resume files are kept in the database")
	}
	interviews := &interview.Service{DB: db}
	mocks := &interview.MockService{DB: db}
	offers := &offer.Service{DB: db}
	pages := &colleges.Reader{DB: db, Fetch: colleges.NewFetcher()}
	essays := &colleges.Essays{DB: db}
	catalog := &colleges.Catalog{DB: db, Fetch: pages.Fetch}
	if cfg.AnthropicAPIKey != "" {
		costs := &usage.Recorder{DB: db}
		writer := apply.NewClaudeWriter(cfg.AnthropicAPIKey, cfg.ClaudeModel)
		writer.Usage = costs
		prep.Writer = writer
		prep.UseBatches = cfg.PrepareBatch
		resumeAI := claude.New(cfg.AnthropicAPIKey, cfg.ClaudeModel)
		resumeAI.Usage = costs
		resumes.AI = resume.ClaudeAI{Client: resumeAI}
		interviewAI := claude.New(cfg.AnthropicAPIKey, cfg.ClaudeModel)
		interviewAI.Usage = costs
		interviews.AI = interview.ClaudeAI{Client: interviewAI}
		mocks.AI = interview.ClaudeAI{Client: interviewAI}
		offers.AI = offer.ClaudeAI{Client: interviewAI}
		pages.AI = colleges.ClaudeAI{Client: interviewAI}
		essays.AI = colleges.ClaudeEssays{Client: interviewAI}
		catalog.AI = colleges.ClaudeCatalog{Client: interviewAI}
	} else {
		log.Println("note: ANTHROPIC_API_KEY is not set; applications get profile answers only (no cover letters), and resumes aren't read or tailored")
	}
	if err := resumes.ResumePending(context.Background()); err != nil {
		log.Printf("read pending resumes: %v", err)
	}
	if resumes.Files.Enabled() {
		// Files uploaded before the bucket was set up move there in the background.
		go func() {
			n, err := resumes.MoveToBucket(context.Background())
			if n > 0 {
				log.Printf("moved %d resume files to the bucket", n)
			}
			if err != nil {
				log.Printf("move resume files to the bucket: %v", err)
			}
		}()
	}
	if cfg.AutoPrepare {
		svc.AfterScheduledFetch = prep.PrepareNew
	}

	loc, err := time.LoadLocation(cfg.FetchTimezone)
	if err != nil {
		log.Fatalf("FETCH_TIMEZONE %q: %v", cfg.FetchTimezone, err)
	}
	brd := boards.New()
	if cfg.BoardsBaseURL != "" {
		brd.WithBaseURL(cfg.BoardsBaseURL)
	}
	ghosts := &ghost.Service{DB: db, Boards: brd}
	watcher := &watch.Service{DB: db, Boards: brd, Ingest: svc}
	watcher.Seen = func(ctx context.Context, atsName, slug string, jobs []sources.Job, err error) {
		if err := ghosts.Record(ctx, atsName, slug, jobs, err); err != nil {
			log.Printf("record board %s/%s: %v", atsName, slug, err)
		}
	}
	if cfg.AutoPrepare {
		watcher.AfterNew = func(userID uint, jobIDs []uint) {
			if _, err := prep.Start(userID, jobIDs); err != nil {
				log.Printf("prepare watched jobs for user %d: %v", userID, err)
			}
		}
	}
	rootCtx, cancelRoot := context.WithCancel(context.Background())
	defer cancelRoot()
	// Collect the morning's batched applications. Runs even with batches
	// turned off, so any still pending are finished.
	go prep.BatchLoop(rootCtx, 2*time.Minute)
	// Forget board postings that closed over a year ago, once a day.
	go func() {
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			if err := ghosts.Prune(rootCtx); err != nil && rootCtx.Err() == nil {
				log.Printf("prune board openings: %v", err)
			}
			select {
			case <-rootCtx.Done():
				return
			case <-t.C:
			}
		}
	}()
	if cfg.WatchInterval > 0 {
		go watcher.Loop(rootCtx, cfg.WatchInterval)
		log.Printf("checking watched companies every %s", cfg.WatchInterval)
	}
	if cfg.ReportSchedule != "" {
		cr, err := scheduler.Weekly(cfg.ReportSchedule, cfg.FetchTimezone, func(ctx context.Context, loc *time.Location) {
			report.SendWeekly(ctx, db, loc)
		})
		if err != nil {
			log.Fatalf("scheduler: %v", err)
		}
		defer cr.Stop()
	}

	authSvc := &auth.Service{DB: db}
	go func() {
		// Clean up expired sessions once a day.
		for ; ; time.Sleep(24 * time.Hour) {
			if err := authSvc.DeleteExpiredSessions(context.Background()); err != nil {
				log.Printf("delete expired sessions: %v", err)
			}
			if err := authSvc.DeleteExpiredResets(context.Background()); err != nil {
				log.Printf("delete expired password resets: %v", err)
			}
		}
	}()

	if cfg.FetchSchedule != "" {
		cr, err := scheduler.Start(cfg.FetchSchedule, cfg.FetchTimezone, svc)
		if err != nil {
			log.Fatalf("scheduler: %v", err)
		}
		defer cr.Stop()
	}

	var mailer mail.Sender = mail.Log{ShowBody: cfg.Env != "production"}
	if cfg.Mail.Host != "" {
		mailer = mail.SMTP{Host: cfg.Mail.Host, Port: cfg.Mail.Port, Username: cfg.Mail.Username,
			Password: cfg.Mail.Password, From: cfg.Mail.From}
		if cfg.Mail.Username == "" || cfg.Mail.Password == "" {
			log.Printf("SMTP_HOST is set but SMTP_USERNAME or SMTP_PASSWORD is empty: the mail server will likely refuse emails")
		}
	} else if cfg.Env == "production" {
		log.Printf("SMTP_HOST is not set: password reset emails won't be sent")
	}

	if cfg.DigestInterval > 0 {
		digests := &digest.Service{DB: db, Mail: mailer, AppURL: cfg.AppURL}
		go digests.Loop(rootCtx, cfg.DigestInterval)
		checkins := &followup.Service{DB: db, Mail: mailer, AppURL: cfg.AppURL}
		go checkins.Loop(rootCtx, cfg.DigestInterval)
		deadlines := &reminders.Service{DB: db, Mail: mailer, AppURL: cfg.AppURL}
		go deadlines.Loop(rootCtx, cfg.DigestInterval)
	}

	var h http.Handler = router.New(router.Deps{
		DB: db, Ingest: svc, Auth: authSvc, Apply: prep, Resume: resumes, Watch: watcher, Interview: interviews, Mock: mocks, Ghost: ghosts, Offer: offers, College: pages, Essays: essays, Catalog: catalog,
		SignupsEnabled: cfg.SignupsEnabled, AdminEmails: cfg.AdminEmails, Loc: loc,
		Mail: mailer, AppURL: cfg.AppURL, Billing: payments,
	})
	app.Store(&h)
	log.Println("ready")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	<-ctx.Done()
	log.Println("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}
