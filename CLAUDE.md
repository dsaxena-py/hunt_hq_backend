# Hunt HQ Backend

Go API for Hunt HQ, built with Gin and Gorm on PostgreSQL (hosted on Supabase). The frontend is a separate repo: `dsaxena-py/hunt_hq_frontend` (Next.js + TypeScript).

## Git workflow

- Work directly on `main`: commit and push to `main`.
- Don't create feature branches or pull requests unless the user asks for them.

## Layout

- `cmd/server/`: entrypoint
- `internal/config/`: env-based config (`.env` loaded via godotenv; real env vars take precedence)
- `internal/database/`: Gorm connection, pool settings, AutoMigrate
- `internal/models/`: Gorm models; register each in `models.All()` so it's auto-migrated
- `internal/handlers/`, `internal/router/`: Gin handlers and routes; API routes go under `/api/v1`. All but sign-up/sign-in need a session token (`internal/auth`).
- Multi-user: every Job, SearchQuery, WorkdayCompany, FetchRun and Application has a `user_id`. Always filter queries by `uid(c)`; return 404 (not 403) for other users' records.
- Keep `go 1.25.0` in go.mod: when adding dependencies, run `GOTOOLCHAIN=go1.25.0 go get ...` and pin versions that don't need a newer Go.
- `internal/sources/`: job fetchers (JSearch, Workday); `internal/ingest/`: storing, merging duplicates, apply routing; `internal/scheduler/`: scheduled runs (6 a day)
- Shared job pool (`internal/ingest/pool.go`, `normalize.go`): JSearch is called only by scheduled runs and for a search nobody has run before (`MatchNow`, after a search is saved: up to `newSearchPages` (3) requests from `JSEARCH_RESERVE`); never per user and never on a user's request (there is no fetch-now route; keep it that way). Distinct searches are `pool_queries` keyed by `KeyFor` (normalized role, country, place group, remote, experience); results go to `postings` (shared, deleted after `JOB_MAX_AGE_DAYS`) and are copied to users' `jobs` by `matchSearch`. Every request goes through `spend` and the budget (`JSEARCH_DAILY_BUDGET`, `JSEARCH_MONTHLY_BUDGET`). Copy only posting fields between users, never status, applications or outcomes.
- Apply routing: only Greenhouse, Lever and Ashby links whose board slug matches the employer are `auto`. Google for Jobs sometimes attaches other companies' postings to a job, and JSearch marks job boards like Indeed as `is_direct`, so don't relax this.
- `internal/apply/`: preparing applications (Greenhouse questions, profile filling, Claude writer). Applications never go out without the user's approval (Auto apply or approve), and auto apply needs a 100% complete profile (`apply.ProfileCompletion`). EEO/self-identification questions are answered only from the user's saved choice in the profile (`selfIDOption`, whole-word matching so "male" never matches "female"); Claude never answers them. Claude calls use the official Go SDK (`anthropic-sdk-go/v2`); tests use `testdata/` and stand-in servers (`GREENHOUSE_BASE_URL`, `ANTHROPIC_BASE_URL`).
- Extension API (`internal/handlers/extension.go`, `/api/v1/ext/*`): used by the browser extension (frontend repo, `extension/`). It authenticates with an extension token (`Session.Kind = "extension"`, `requireExtension`); web tokens are rejected there and extension tokens everywhere else. Keep the extension's message shapes (`PageField`, `FieldValue`) in step with `extension/filler.js`.
- Claude cost (`internal/usage`, `claude_usages`): tag every Claude call's context with `usage.For(ctx, userID, kind)` so `claude.Client`/`ClaudeWriter` record its cost; admins read `GET /admin/claude-usage`. The morning auto-prepare goes through the Message Batches API (`apply/batch.go`, `PREPARE_BATCH`) and must always fall back to a direct write; skip Claude when nothing needs writing, and ask for a cover letter only when the form has a field for one.
- `internal/resume/`: Claude reads the uploaded resume into `ResumeDoc` (`resumes.parsed`) and checks it against a job (`resume_reviews`). Claude only suggests: skills are added only when the user ticks them, and bullet rewrites must keep the same facts. `Tailor` builds the tailored resume from the user's selection without calling Claude, and `pdf.go` renders it. Background work is keyed by resume version (`resumes.created_at`), so a newer upload wins.
- Accounts (`internal/auth/account.go`, `internal/handlers/account.go`): password reset tokens are stored hashed (`password_resets`), last an hour and are claimed by deleting them, and a reset deletes all the user's sessions. `/auth/password/forgot` answers 202 whether or not the account exists; keep it that way. `DeleteAccount` deletes from `userTables()`: add every new model with a `UserID` there (`TestUserTablesCoverModels` checks). Wrong passwords answer 403, not 401, which would sign the dashboard out.
- Email (`internal/mail`): SMTP (Resend in production, `SMTP_*`, `MAIL_FROM`, `APP_URL`). Never log reset links in production: `mail.Log` prints bodies only outside production. Emails (welcome on sign-up, password reset) use the shared table layout in `layout.html` with inline styles, a plain-text twin, and images from `APP_URL/email/` (frontend `public/email`; mail clients don't show SVG). Send them with `sendLater` so a slow mail server never holds up a request. Their claims follow the landing page's rule: they must match what the app does.
- Resume files (`internal/files`, `internal/resume/files.go`): with `S3_*` set they live in a private S3-compatible bucket (DigitalOcean Spaces, `minio-go` v7.3.0, the last for Go 1.25) and `resumes` keeps `file_key`/`file_url`; without it, in `resumes.data`. Always read the file with `resume.Load`, never `r.Data`, and save or remove it through `resume.Service` (`Save`, `Remove`, `RemoveAll`) so the bucket and the row stay in step. Tests use `files.NewFake()`.
- Gorm `datatypes.JSONType` columns need `not null;default:'{}'`: scanning NULL fails.
- Plans (`internal/plans`): Free, the 14-day trial (`models.TrialDays`, `User.TrialAt`), Starter and Pro (`User.Plan`, `PlanUntil`, set only from Stripe). Routes that call Claude, add searches or watched companies, or send applications go through `quota`, `underLimit` or `canApply` (`internal/router/auth.go`, 402 `plan_limit`); put new paid routes behind one of them. Scheduled runs and watchlist checks cover every user up to their plan's limits. The limits and prices must match the frontend's `src/lib/plans.ts` and Terms (`src/lib/legal.ts`). Trial extension requests: `internal/handlers/trial.go`; admins come from `ADMIN_EMAILS`.
- Billing (`internal/billing`, Stripe via `stripe-go/v87`): prices are inline in `billing.Offers` (no dashboard products); US plans are subscriptions, India plans one-time INR passes that need an Indian card (others are refunded). Grant plans only from what Stripe says: the webhook verifies the signature and reads objects back from Stripe; `payments.session_id` keeps grants idempotent. Never take a plan or a price from the browser. Tests use a stand-in Stripe server (`STRIPE_BASE_URL`, `billing.NewClient`) and signed test payloads.
- Promo codes (`internal/billing/promo.go`, `handlers/promo.go`, admin `/admin/promo-codes`): a code gives free days on a US subscription (`subscription_data.trial_period_days`, card taken at checkout, cancel if none); never on India passes. A trial checkout completes with `payment_status: no_payment_required`, which `SessionCompleted` accepts only for subscriptions; the use is recorded in `promo_redemptions` (one per user per code, `max_uses` counts them). Gorm skips zero values on create, so bool columns written as `false` (like `promo_codes.active`) must not have a `default:true`.
- Regions (`internal/region`, `handlers/region.go`): the user's market is a US or India profile country, else the country of their IP (`iploc`, built into the binary; no outside lookup), else the US. The frontend's server sends the visitor's address in `X-Client-IP`; `TrackCountry` stores it as `users.ip_country`. `RequireRegion` (403 `region_unavailable`) guards adding searches and watched companies and checkout; searches always get the user's market as their country, and `/billing` shows only that market's prices. Elsewhere users can ask us to open (`region_requests`, admin `/admin/region-requests`). `GET /region` (no session) is the visitor's market for the landing page's pricing.
- Old jobs (`internal/ingest/cleanup.go`, `JOB_MAX_AGE_DAYS`): the daily run deletes only untouched jobs (new/skipped, no outcome, no interview prep, no application but a failed one) and remembers them in `expired_jobs` so `storeOne` never stores them again; keep both halves together. DB tests use `TEST_DATABASE_URL` and share one database, so run them with `go test -p 1 ./...`.
- Search filters (`internal/ingest/filter.go`): work site and salary are filtered after fetching; jobs with unknown work site or no salary are kept (unless `salary_required`).
- Visa (`internal/visa/`): `Scan` checks "no sponsorship" patterns before "yes" ones; `Key` normalizes employer names for matching DOL LCA data (`sponsor_employers`, loaded with `cmd/import-lca`). Cut quotes on rune boundaries: Postgres rejects invalid UTF-8.
- Watchlist (`internal/watch/`, `internal/sources/boards/`): each board is fetched once per check for all its watchers; the first check of a watch only seeds (no alerts). Jobs it stores carry `watch_id`. Tests use `BOARDS_BASE_URL` and fixtures.
- Interview prep (`internal/interview/`): stories must cite a real resume entry (`E0`, `P0`, ...); `Sanitize` drops the rest and returns empty slices, never null.
- Outcomes and report (`internal/report/`): `applied_at` and `outcome_at` drive the report; set `applied_at` wherever a job becomes applied. Report weeks are in `FETCH_TIMEZONE`.
- This cloud session can't reach api.openwebninja.com or myworkdayjobs.com; test with the fixtures in `internal/sources/*/testdata` and `JSEARCH_BASE_URL` pointed at a stand-in server.

- Hosting: Heroku (Go buildpack). The `// +heroku install` line in `go.mod` lists the binaries to build, and `Procfile` runs `bin/server`; keep both when adding commands. Scheduled work runs in the web process, so it must stay one dyno and not an Eco (sleeping) dyno.

## Database

- Connection comes from `DATABASE_URL` (or `DB_*` vars); see `.env.example`. Never commit `.env`.
- The user connects through Supabase's session pooler (port 5432), so `DB_PREFER_SIMPLE_PROTOCOL` stays `false`. Set it to `true` only for transaction mode (port 6543).
- For local testing, `make db-up` starts Postgres 16 in Docker.

## Commands

- `make run`: run the server (`GET /health` reports DB status)
- `make build`, `go vet ./...`: check before committing
- Requires Go 1.25+.
