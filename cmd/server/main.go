package main

import (
	"context"
	"errors"
	"github.com/dsaxena-py/hunt_hq_backend/internal/apply"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/auth"
	"github.com/dsaxena-py/hunt_hq_backend/internal/claude"
	"github.com/dsaxena-py/hunt_hq_backend/internal/config"
	"github.com/dsaxena-py/hunt_hq_backend/internal/database"
	"github.com/dsaxena-py/hunt_hq_backend/internal/ingest"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume"
	"github.com/dsaxena-py/hunt_hq_backend/internal/router"
	"github.com/dsaxena-py/hunt_hq_backend/internal/scheduler"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/jsearch"
	"github.com/dsaxena-py/hunt_hq_backend/internal/sources/workday"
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

	db, err := database.Connect(cfg.DB, cfg.Env == "development")
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer database.Close(db)
	log.Println("connected to postgres")

	if err := database.Migrate(db); err != nil {
		log.Fatalf("migrate: %v", err)
	}

	if err := ingest.BackfillWorkSite(context.Background(), db); err != nil {
		log.Printf("backfill work site: %v", err)
	}

	svc := &ingest.Service{
		DB:                db,
		JSearch:           jsearch.New(cfg.JSearchAPIKey),
		Workday:           workday.New(),
		WorkdayMaxAgeDays: cfg.WorkdayMaxAgeDays,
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
	}
	resumes := &resume.Service{DB: db}
	if cfg.AnthropicAPIKey != "" {
		prep.Writer = apply.NewClaudeWriter(cfg.AnthropicAPIKey, cfg.ClaudeModel)
		resumes.AI = resume.ClaudeAI{Client: claude.New(cfg.AnthropicAPIKey, cfg.ClaudeModel)}
	} else {
		log.Println("note: ANTHROPIC_API_KEY is not set; applications get profile answers only (no cover letters), and resumes aren't read or tailored")
	}
	if err := resumes.ResumePending(context.Background()); err != nil {
		log.Printf("read pending resumes: %v", err)
	}
	if cfg.AutoPrepare {
		svc.AfterScheduledFetch = prep.PrepareNew
	}

	authSvc := &auth.Service{DB: db}
	go func() {
		// Clean up expired sessions once a day.
		for ; ; time.Sleep(24 * time.Hour) {
			if err := authSvc.DeleteExpiredSessions(context.Background()); err != nil {
				log.Printf("delete expired sessions: %v", err)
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

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router.New(router.Deps{DB: db, Ingest: svc, Auth: authSvc, Apply: prep, Resume: resumes, SignupsEnabled: cfg.SignupsEnabled, AdminEmails: cfg.AdminEmails}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("listening on :%s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}
