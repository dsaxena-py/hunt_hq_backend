package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/config"
	"github.com/dsaxena-py/hunt_hq_backend/internal/database"
	"github.com/dsaxena-py/hunt_hq_backend/internal/ingest"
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
	if cfg.APIToken == "" {
		log.Println("warning: API_TOKEN is not set; /api/v1 is open to anyone who can reach this server")
	}

	if cfg.FetchSchedule != "" {
		cr, err := scheduler.Start(cfg.FetchSchedule, cfg.FetchTimezone, svc)
		if err != nil {
			log.Fatalf("scheduler: %v", err)
		}
		defer cr.Stop()
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           router.New(router.Deps{DB: db, Ingest: svc, APIToken: cfg.APIToken}),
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
