package config

import (
	"errors"
	"fmt"
	"github.com/dsaxena-py/hunt_hq_backend/internal/files"
	"io/fs"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	Env  string
	Port string
	DB   DBConfig

	// SignupsEnabled allows new accounts. Turn it off once everyone who needs
	// an account has one.
	SignupsEnabled bool

	JSearchAPIKey  string
	JSearchBaseURL string // override for testing; defaults to the public API

	// FetchSchedule is a cron expression (minute hour day month weekday) for
	// the daily job fetch, in FetchTimezone. Empty disables the schedule.
	FetchSchedule     string
	FetchTimezone     string
	WorkdayMaxAgeDays int
	// JobMaxAgeDays: the daily fetch deletes untouched jobs posted longer ago (0 keeps them).
	JobMaxAgeDays int
	// JSearch request budget: per day, per calendar month, and the part of
	// each day kept for brand-new searches. JSearchMaxPages caps pages per
	// search per run.
	JSearchDailyBudget   int
	JSearchMonthlyBudget int
	JSearchReserve       int
	JSearchMaxPages      int
	PrepareMaxPerDay     int // applications auto-prepared per user per day

	// Preparing applications. Without AnthropicAPIKey, forms are still filled
	// from the profile but there are no cover letters or drafted answers.
	AnthropicAPIKey   string
	ClaudeModel       string
	GreenhouseBaseURL string // override for testing
	PrepareMaxPerRun  int    // applications prepared per batch (cost control)
	AutoPrepare       bool   // prepare new auto-apply jobs after the daily fetch
	PrepareBatch      bool   // write the morning's applications through the Batch API (half price)
	// WatchInterval is how often watched companies' boards are checked; 0 turns it off.
	WatchInterval time.Duration
	// DigestInterval is how often due daily emails are looked for (they go
	// out around 8am in each user's market), and the "did they reply?"
	// check-ins (around 9am); 0 turns both off.
	DigestInterval time.Duration
	// BoardsBaseURL points the Greenhouse, Lever and Ashby board readers at a
	// stand-in server (tests only).
	BoardsBaseURL string
	// ReportSchedule is a cron expression, in FetchTimezone, for the weekly
	// report alert. Empty turns it off.
	ReportSchedule string

	// AdminEmails can approve or decline trial extension requests
	// (ADMIN_EMAILS, comma-separated).
	AdminEmails []string

	// AppURL is the dashboard's address, for links in emails (APP_URL).
	AppURL string
	// Mail is the SMTP server emails go out through. Without SMTP_HOST,
	// emails are written to the log in development and dropped in production.
	Mail MailConfig

	// Stripe (STRIPE_SECRET_KEY, STRIPE_WEBHOOK_SECRET; optional
	// STRIPE_BASE_URL for tests). Without the key, nothing can be bought.
	StripeSecretKey     string
	StripeWebhookSecret string
	StripeBaseURL       string

	// Files is the S3-compatible bucket (DigitalOcean Spaces) for resume
	// files: S3_ENDPOINT, S3_REGION (optional), S3_BUCKET, S3_ACCESS_KEY_ID,
	// S3_SECRET_ACCESS_KEY. Without it, files are kept in the database.
	Files files.Config
}

type MailConfig struct {
	Host     string // SMTP_HOST
	Port     int    // SMTP_PORT: 465 for TLS from the start, otherwise STARTTLS (587)
	Username string // SMTP_USERNAME
	Password string // SMTP_PASSWORD
	From     string // MAIL_FROM, e.g. "Hunt HQ <no-reply@hunthq.tech>"
}

type DBConfig struct {
	// URL, if set, is used as-is and takes precedence over the individual fields.
	URL             string
	Host            string
	Port            string
	User            string
	Password        string
	Name            string
	SSLMode         string
	TimeZone        string
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	// PreferSimpleProtocol disables prepared statements. Required when connecting
	// through a transaction-mode pooler such as Supabase's Supavisor (port 6543)
	// or PgBouncer, which can't keep prepared statements across transactions.
	PreferSimpleProtocol bool
}

// DSN returns the Postgres connection string.
func (c DBConfig) DSN() string {
	if c.URL != "" {
		return c.URL
	}
	return fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s TimeZone=%s",
		c.Host, c.Port, c.User, c.Password, c.Name, c.SSLMode, c.TimeZone,
	)
}

// Load reads configuration from the environment, loading a .env file first if present.
func Load() (*Config, error) {
	// .env is optional, but if it exists it must parse: godotenv ignores the
	// whole file on a single bad line, which would silently fall back to defaults.
	// Variables already set in the environment take precedence over .env.
	if err := godotenv.Load(); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("could not parse .env: %w", err)
		}
	} else {
		log.Println("loaded .env")
	}

	cfg := &Config{
		Env:  getEnv("APP_ENV", "development"),
		Port: getEnv("PORT", "8080"),

		SignupsEnabled:       getEnvBool("SIGNUPS_ENABLED", true),
		JSearchAPIKey:        os.Getenv("JSEARCH_API_KEY"),
		JSearchBaseURL:       os.Getenv("JSEARCH_BASE_URL"),
		FetchSchedule:        getEnvAllowEmpty("FETCH_SCHEDULE", "45 0,4,8,12,16,20 * * *"),
		FetchTimezone:        getEnv("FETCH_TIMEZONE", "UTC"),
		WorkdayMaxAgeDays:    getEnvInt("WORKDAY_MAX_AGE_DAYS", 7),
		JobMaxAgeDays:        getEnvInt("JOB_MAX_AGE_DAYS", 10),
		JSearchDailyBudget:   getEnvInt("JSEARCH_DAILY_BUDGET", 300),
		JSearchMonthlyBudget: getEnvInt("JSEARCH_MONTHLY_BUDGET", 9500),
		JSearchReserve:       getEnvInt("JSEARCH_RESERVE", 20),
		JSearchMaxPages:      getEnvInt("JSEARCH_MAX_PAGES", 5),
		PrepareMaxPerDay:     getEnvInt("PREPARE_MAX_PER_DAY", 25),
		AnthropicAPIKey:      os.Getenv("ANTHROPIC_API_KEY"),
		ClaudeModel:          getEnv("CLAUDE_MODEL", "claude-opus-5-5"),
		GreenhouseBaseURL:    os.Getenv("GREENHOUSE_BASE_URL"),
		PrepareMaxPerRun:     getEnvInt("PREPARE_MAX_PER_RUN", 25),
		AutoPrepare:          getEnvBool("AUTO_PREPARE", true),
		PrepareBatch:         getEnvBool("PREPARE_BATCH", true),
		WatchInterval:        getEnvDuration("WATCH_INTERVAL", 20*time.Minute),
		DigestInterval:       getEnvDuration("DIGEST_INTERVAL", 10*time.Minute),
		BoardsBaseURL:        os.Getenv("BOARDS_BASE_URL"),
		ReportSchedule:       getEnvAllowEmpty("REPORT_SCHEDULE", "41 8 * * 1"),
		AdminEmails:          emailList(os.Getenv("ADMIN_EMAILS")),
		AppURL:               strings.TrimRight(getEnv("APP_URL", "http://localhost:3000"), "/"),
		StripeSecretKey:      os.Getenv("STRIPE_SECRET_KEY"),
		StripeWebhookSecret:  os.Getenv("STRIPE_WEBHOOK_SECRET"),
		StripeBaseURL:        os.Getenv("STRIPE_BASE_URL"),
		Files: files.Config{
			Endpoint:  strings.TrimRight(strings.TrimSpace(os.Getenv("S3_ENDPOINT")), "/"),
			Region:    strings.TrimSpace(os.Getenv("S3_REGION")),
			Bucket:    strings.TrimSpace(os.Getenv("S3_BUCKET")),
			AccessKey: strings.TrimSpace(os.Getenv("S3_ACCESS_KEY_ID")),
			SecretKey: strings.TrimSpace(os.Getenv("S3_SECRET_ACCESS_KEY")),
		},
		Mail: MailConfig{
			Host:     strings.TrimSpace(os.Getenv("SMTP_HOST")),
			Port:     getEnvInt("SMTP_PORT", 587),
			Username: strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
			Password: strings.TrimSpace(os.Getenv("SMTP_PASSWORD")),
			From:     getEnv("MAIL_FROM", "Hunt HQ <no-reply@hunthq.tech>"),
		},
		DB: DBConfig{
			URL:                  os.Getenv("DATABASE_URL"),
			Host:                 getEnv("DB_HOST", "localhost"),
			Port:                 getEnv("DB_PORT", "5432"),
			User:                 getEnv("DB_USER", "postgres"),
			Password:             getEnv("DB_PASSWORD", "postgres"),
			Name:                 getEnv("DB_NAME", "hunt_hq"),
			SSLMode:              getEnv("DB_SSLMODE", "disable"),
			TimeZone:             getEnv("DB_TIMEZONE", "UTC"),
			MaxOpenConns:         getEnvInt("DB_MAX_OPEN_CONNS", 25),
			MaxIdleConns:         getEnvInt("DB_MAX_IDLE_CONNS", 5),
			ConnMaxLifetime:      getEnvDuration("DB_CONN_MAX_LIFETIME", 30*time.Minute),
			PreferSimpleProtocol: getEnvBool("DB_PREFER_SIMPLE_PROTOCOL", false),
		},
	}
	return cfg, nil
}

func getEnv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

// getEnvAllowEmpty is like getEnv but keeps an explicitly empty value.
func getEnvAllowEmpty(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return fallback
}

func getEnvDuration(key string, fallback time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(key)); err == nil {
		return v
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	if v, err := strconv.ParseBool(os.Getenv(key)); err == nil {
		return v
	}
	return fallback
}

// emailList splits "a@x.com, B@y.com" into lowercased addresses.
func emailList(v string) []string {
	var out []string
	for _, e := range strings.Split(v, ",") {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			out = append(out, e)
		}
	}
	return out
}
