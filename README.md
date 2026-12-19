# Hunt HQ Backend

Go API built with [Gin](https://gin-gonic.com) and [Gorm](https://gorm.io), backed by PostgreSQL.

## Getting started

1. Copy the env file and adjust if needed:
   ```bash
   cp .env.example .env
   ```
2. Start Postgres (or point the `DB_*` / `DATABASE_URL` vars at an existing instance):
   ```bash
   make db-up
   ```
3. Run the server:
   ```bash
   make run
   ```
4. Check it's connected:
   ```bash
   curl localhost:8080/health
   # {"database":"up","status":"ok"}
   ```

## Job fetching

Six times a day at `FETCH_SCHEDULE` (default every 4 hours from 0:45, in `FETCH_TIMEZONE`), Hunt HQ checks for new jobs. Users can't start a fetch themselves; JSearch is only called by these runs and, once, for a search nobody has run before.

**Shared job pool.** JSearch (`JSEARCH_API_KEY`; LinkedIn, Indeed, Glassdoor, Naukri and company career sites through Google for Jobs, in the US and India) is not called per user. Each run:

1. Groups users' enabled searches (as many as each one's plan allows) into distinct searches (`pool_queries`): the role normalized (case, punctuation, "Sr."/"SWE"-style abbreviations, seniority words dropped), the country, the place (nearby cities and alternate names grouped, e.g. Gurugram and Noida are "Delhi NCR", Brooklyn is "New York"; remote searches look across the country) and the experience filter. 50 users with the same search cost one request.
2. Fetches the due ones, most-shared first, into `postings` (one row per opening, merged across searches; `posting_hits` records which search found it). A search asks only for jobs posted today (a week on its first run), and fetches its next page only when at least 6 of the page's 10 jobs were new (at most `JSEARCH_MAX_PAGES`). Searches that keep finding nothing run less often: every 4, 8, 16, then 24 hours.
3. Fills each user's board from the pool: postings found by their search, or whose title has every word of their role in the same place, filtered by work site, salary, job type and posting date. Skipping, applying and outcomes stay on the user's own copy (`jobs`).

**Budget.** Requests are counted per day in `jsearch_usages`. A run may spend its share of what's left of `JSEARCH_DAILY_BUDGET` (default 300) after `JSEARCH_RESERVE` (default 20), split across the day's remaining runs; nothing runs past `JSEARCH_MONTHLY_BUDGET` (default 9,500, for a 10,000-request plan). The reserve pays for up to three immediate requests (pages) when someone saves a search nobody has run before; any other new or changed search is matched against the pool straight away, at no cost. Admins see usage, pool size and every shared search at `GET /admin/jsearch`.

**Workday** careers sites of companies you add (e.g. `https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite`) are free and still fetched per user on each run.

A saved search has a job role, an optional location, a country (`us` or `in`), a work site (`any`, `remote`, `hybrid`, `onsite`), a yearly salary range (in the country's currency), job types (`FULLTIME`, `CONTRACTOR`, `PARTTIME`, `INTERN`) and experience levels. `num_pages` is no longer used. Hunt HQ filters these from the pool (counted as `filtered` on the fetch run):

- **Work site**: worked out from each posting (`work_site` on the job): hybrid if the title, location or description says so, remote if JSearch flags it or the title/location says remote, otherwise on-site. Jobs it can't place are kept.
- **Salary**: hourly, daily, weekly and monthly pay is converted to yearly; a job is kept if its range overlaps yours. Jobs that list no salary are kept unless `salary_required` is set.

Before fetching, the daily run deletes jobs posted more than `JOB_MAX_AGE_DAYS` days ago (default 10; by fetch date when a job has no posting date) that nobody acted on: still new or skipped, with no outcome, no interview prep and no application except a failed one. Applied jobs, prepared or approved applications and anything with an outcome stay, so the report keeps its history. Deleted jobs are remembered (`expired_jobs`, 180 days) and jobs posted longer ago aren't stored, so a search or a watched board can't bring them back as new. `0` turns this off.

Jobs are merged when the same company, title and location show up again. Each job gets an `apply_route`:

- `auto`: it has a Greenhouse, Lever or Ashby link on the employer's own board, so Hunt HQ can apply later.
- `manual`: LinkedIn, Indeed, Workday and other sites, which you apply to yourself.

### Accounts

Each user signs up with an email and password (hashed with bcrypt). Signing in returns a session token, valid for 30 days and extended while in use; send it as `Authorization: Bearer <token>`. Jobs, searches, Workday companies and fetches belong to the user who created them. The first account to sign up takes over any data created before accounts existed.

New accounts get a 14-day free trial (`users.trial_ends_at`, `models.TrialDays`). After it, users are on the **Free plan** unless they pay. `GET /profile` returns `trial` (`ends_at`, `days_left`, `active`) and `plan`.

### Plans and billing

Plans live in `internal/plans` (limits) and `internal/billing` (Stripe). The frontend's pricing (`src/lib/plans.ts`) and Terms must show the same numbers.

| | Free | Trial (14 days) | Starter | Pro |
|---|---|---|---|---|
| Saved searches | 1 | 3 | 3 | 10 |
| Prepared applications | none | 10 in total | 10 a day | 25 a day |
| Resume checks | 3 / 30 days | 5 in total | 30 / 30 days | 100 / 30 days |
| Interview preps | 1 / 30 days | 3 in total | 5 / 30 days | 20 / 30 days |
| Mock interviews | 1 / 30 days | 2 in total | 5 / 30 days | 20 / 30 days |
| Offer plans | 1 / 30 days | 2 in total | 5 / 30 days | 20 / 30 days |
| Resume reads (upload) | 3 / 30 days | 5 in total | 10 / 30 days | 20 / 30 days |
| Watchlist | 1 | 5 | 5 | 25 |

Prices (`billing.Offers`): US subscriptions, Starter $19 a month or $49 every 3 months, Pro $39 or $99. India one-time passes in rupees with no renewal (Indian card rules make recurring charges unreliable), Starter ₹799 for a month or ₹1,999 for 3, Pro ₹1,499 or ₹3,999. India passes need a card issued in India; any other card is refunded automatically. A pass bought while one is running starts when it ends (Pro over Starter starts now and keeps the Starter days, as Pro).

How limits are enforced (`internal/router/auth.go`, all answering `402` with `"code": "plan_limit"` and a message): `quota` counts resume checks, interview preps, mock interviews and resume reads in `quota_uses` (given back when the request fails); `underLimit` caps saved searches and watched companies; `canApply` and `apply.Service.Allowance` cap applications (per 24 hours on paid plans, in total during the trial, none on Free). Monthly allowances count from the later of 30 days ago and the plan's start (`plan_started_at`, the billing period start for subscriptions). Scheduled runs match every user's searches up to their plan's limit (the oldest first); pool searches of paid and trial users are fetched before Free users', and only they get reserve requests for a brand-new search. Watchlist checks follow the same limit. Nothing is deleted when a plan shrinks.

Stripe: no products or prices are set up in the dashboard. `POST /billing/checkout` (`{"region": "us"|"in", "plan", "months"}`) makes a Checkout Session with inline prices for two products the server creates on first use (`hunthq_starter`, `hunthq_pro`) and returns its `url`. `POST /billing/portal` opens Stripe's customer portal (card, invoices, cancel). `POST /billing/change` (`{"plan", "months"}`) moves a subscription to another US price, charging or crediting the difference now. `GET /billing` is the plan, usage, limits, prices and recent payments. Plans are only granted from Stripe: `POST /billing/webhook` checks the signature, then reads the session or subscription back from Stripe (so late or repeated events can't undo newer state); payments are recorded once per Checkout Session (`payments`). Subscriptions stay on for 2 days past a period end (`plans.Grace`) in case the renewal event is late. Deleting an account cancels its subscription first.

Webhook events to send: `checkout.session.completed`, `customer.subscription.created`, `customer.subscription.updated`, `customer.subscription.deleted`, `invoice.paid`, `invoice.payment_failed`.

Users can ask for more time (`GET /trial`, `POST /trial/extension` with an optional `reason`) in the trial's last 3 days or after it ends: one pending request at a time, at most 3 per account. Admins, listed in `ADMIN_EMAILS`, see them at `GET /admin/trial-requests` (`?status=decided` for the last 50 decisions) and answer with `POST /admin/trial-requests/:id` (`{"decision": "approve" | "decline", "days": 1-90, "response": "..."}`). Approving adds the days to the later of the trial's end and now. Admin routes answer 404 to everyone else.

Sign-in is limited to 10 attempts per email and 30 per IP address every 15 minutes. Reset emails are limited to 3 per address and 10 per IP address an hour (past the per-address limit the answer is still 202, so it doesn't reveal accounts), and account deletion to 5 tries per account every 15 minutes.

Emails (a welcome email on sign-up, and password resets) go out through any SMTP server, set with `SMTP_HOST`, `SMTP_PORT` (465 for TLS from the start, otherwise STARTTLS), `SMTP_USERNAME`, `SMTP_PASSWORD` and `MAIL_FROM`; links point at `APP_URL`. We use [Resend](https://resend.com): `SMTP_HOST=smtp.resend.com`, `SMTP_PORT=465`, `SMTP_USERNAME=resend`, `SMTP_PASSWORD` = a Resend API key, and `MAIL_FROM` on a domain verified in Resend. Without `SMTP_HOST`, emails are written to the log in development and dropped (with a warning) in production. The emails share one layout (`internal/mail/layout.html`, `templates.go`); their illustrations are PNGs served by the dashboard at `APP_URL/email/` (frontend repo: `public/email`, drawn in `email-art/`). To preview them in a browser: `MAIL_PREVIEW_DIR=/tmp/mail MAIL_PREVIEW_APP_URL=http://localhost:3000 go test -count=1 ./internal/mail`. Set `SIGNUPS_ENABLED=false` to stop new accounts.

### API

All routes are under `/api/v1`. Everything except sign-up, sign-in and the password reset routes needs a session token.

| Method | Path | Purpose |
|---|---|---|
| POST | `/auth/signup` | `{"email", "password", "first_name", "last_name"}` → `{"token", "expires_at", "user"}` |
| POST | `/auth/signin` | `{"email", "password"}` → `{"token", "expires_at", "user"}` |
| POST | `/auth/signout` | End this session |
| GET | `/auth/me` | The signed-in user |
| POST | `/auth/password/forgot` | `{"email"}` → 202 either way; emails a reset link (`APP_URL/reset-password?token=…`, one hour, single use) if an account has that address |
| POST | `/auth/password/check` | `{"token"}` → 204, or 410 if the link is invalid, used or expired |
| POST | `/auth/password/reset` | `{"token", "password"}` → a new session, like sign-in. Signs out every other session, the extension's included |
| DELETE | `/account` | `{"password"}` → 204. Deletes the user and every row they own; 403 if the password is wrong |
| GET, PUT | `/profile` | Contact details, personal details (date of birth, citizenship, address), links, work authorization, preferences and voluntary self-identification (PUT replaces all fields). GET also returns `completion`: what auto apply still needs |
| PUT, GET, DELETE | `/profile/resume` | Upload (multipart `file`, PDF or DOCX up to 5 MB), download or remove the resume. Uploading starts reading it with Claude (`parse_status`: `parsing`, `ready`, `failed`) |
| POST | `/profile/resume/read` | Read the resume again (after a failure) |
| GET | `/jobs?status=&route=&ats=&q=&limit=&offset=` | List jobs, newest first |
| GET | `/jobs/:id` | One job, with description |
| GET, POST | `/jobs/:id/resume-review` | The resume check for this job; POST starts (or reruns) it in the background |
| PUT | `/jobs/:id/resume-review/selection` | `{"add_skills": [...], "bullet_ids": [...], "use_summary": bool}`: the changes you accept |
| GET | `/jobs/:id/resume.pdf` | Your resume with the accepted changes, as a PDF |
| PATCH | `/jobs/:id` | `{"status": "new" \| "ready" \| "applied" \| "skipped"}` |
| GET, POST | `/search-queries` | Saved JSearch searches (`role`, `location`, `work_site`, `salary_min`, `salary_max`, `salary_required`, `employment_types`, `job_requirements`, `date_posted`, `country`, `num_pages`) |
| PATCH, DELETE | `/search-queries/:id` | |
| GET, POST | `/workday-companies` | Workday sites to check |
| PATCH, DELETE | `/workday-companies/:id` | |
| GET | `/fetch-runs`, `/fetch-runs/:id` | Run history and errors (`trigger`: `schedule` or `search`); the list includes `next_run_at` |
| GET | `/applications?status=` | Prepared applications, counts per status |
| POST | `/applications/prepare` | Prepare applications (`{"job_ids": [...]}`, or empty for every waiting auto-apply job) |
| GET, PATCH, DELETE | `/applications/:id` | View, edit answers and cover letter, discard |
| POST | `/applications/approve` | Approve ready applications for the extension to send (`{"ids": [...]}` or `{"all_ready": true}`, plus `"resume": "uploaded" \| "tailored"`; tailored is used where one exists). Needs a complete profile |
| GET, POST | `/jobs/:id/auto-apply` | GET: what auto apply needs for this job (supported site, profile completion, extension connected, tailored resume). POST `{"resume": "uploaded" \| "tailored"}`: prepare if needed and queue it for the extension |
| GET | `/extension` | Whether the browser extension is connected, and when it last checked in |
| POST, DELETE | `/extension/token` | Create the extension's token (replaces any earlier one) or disconnect it |

Example (`TOKEN` is the `token` returned by sign-up or sign-in):

```bash
curl -X POST localhost:8080/api/v1/search-queries \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"role": "growth engineer", "location": "New York, NY", "work_site": "hybrid", "salary_min": 140000, "date_posted": "3days"}'

curl -X POST localhost:8080/api/v1/workday-companies \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name": "NVIDIA", "careers_url": "https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite", "search_text": "growth"}'
```

## Resume

The resume is required when signing up (the frontend asks for it first). After upload, Claude reads it into structured data (contact details, skills, experience, education, projects) and fills empty profile fields from it; nothing you've already entered is overwritten.

On each job page you can run a **resume check**. Claude compares the resume with the job description and returns:

- a fit score and the skills that already match;
- skills the job asks for that the resume doesn't show, each with the quote from the posting;
- how relevant each skill already on the resume is to this job (high, medium, low). A tailored resume lists at most 25 skills, so you swap out the least relevant ones when adding new ones;
- rewordings of existing bullets toward the job's language (same facts, never new ones) and a suggested summary.

Nothing is added on its own: you tick the skills you really have and the rewrites you like. The tailored resume is built from those choices (no AI step), previewed live and downloadable as a PDF. Applications prepared for that job use it.

Cost: roughly $0.05 to $0.10 to read a resume, and about the same per check, with Claude Opus 5.5 at medium effort.

## Applications

For jobs routed `auto` (Greenhouse, Lever, Ashby), the backend prepares an application:

1. Reads the form's questions. Greenhouse publishes them (`boards-api.greenhouse.io`); Lever and Ashby don't, so their standard fields are prepared and custom questions are found when submitting (`questions_complete: false`).
2. Fills what the profile covers: name, email, phone, address, links, date of birth, citizenship, education, sponsorship, work authorization, relocation, start date, salary and, for Indian forms, notice period and CTC. Then the user's answer bank.
3. Sends the resume (the tailored one if you made one for this job), profile, job description and the remaining questions to Claude (`ANTHROPIC_API_KEY`), which writes a cover letter and drafts answers. Claude is skipped when the profile answered everything, and the cover letter is asked for only when the form has a field for one (or its questions aren't known yet). It is told never to invent facts; anything it isn't sure of is flagged for review. Voluntary self-identification (EEO) questions are answered only with the choice saved in the profile, "prefer not to say" included; Claude never answers them.
4. The application is `ready` if every required answer is filled, else `needs_review`. You approve ready ones (one tap for all of them).

With `AUTO_PREPARE=true`, new auto-apply jobs are prepared right after the daily fetch, at most `PREPARE_MAX_PER_RUN` per run. With `PREPARE_BATCH=true` (the default) that morning run goes through Claude's Message Batches API at half price: the applications stay `preparing` (with a hidden `batch_id`) and are finished by a loop that checks every 2 minutes, usually within an hour. Any request the batch fails is written directly, and so is everything if the batch can't be sent or its results can't be read for 26 hours. Applications the user starts by hand are always written directly.

Cost: roughly $0.05 to $0.10 per application with Claude Opus 5.5 at medium effort (half that in the morning batch); the resume and profile are cached across a batch.

Every Claude call is logged with its tokens and cost in `claude_usages` (kind `resume_parse`, `resume_review`, `application` or `interview_prep`). Admins see the totals at `GET /admin/claude-usage?days=30` (1-365): total and per-user cost, by kind, the top 50 users and by day.

### Sending (auto apply)

Applications are sent by the Hunt HQ browser extension (in the frontend repo), in the user's own browser, so the portals see a normal visit. Auto apply is only allowed once the profile is 100% complete (`completion` on `GET /profile`), so forms never go out with guessed details.

1. The user picks Auto apply on a job (or approves all ready ones) and chooses which resume to send: the uploaded one, or the one tailored for that job. That approval is what allows sending.
2. The extension polls `GET /ext/queue`, claims an application (`POST /ext/applications/:id/start`, status `submitting`) and opens the form.
3. It sends the form's questions to `POST /ext/applications/:id/resolve`. Answers come from the prepared application, then the profile, then Claude for open questions. File fields get the chosen resume (`GET .../resume`) and a cover letter PDF (`GET .../cover-letter`). Consent boxes and anything unanswered are left to the user.
4. It reports `POST .../status` with `submitted` (the job becomes `applied`) or `needs_you` with a note.

The extension has its own token (`sessions.kind = extension`, 180 days, one per user) that only works on `/api/v1/ext/*`; web session tokens don't work there, and the extension token doesn't work anywhere else.

## Visa sponsorship

Every job gets a sponsorship signal from its posting: `visa_posting` is `no` when the posting says it can't sponsor (or needs US citizenship or a clearance), `yes` when it offers sponsorship, else empty; `visa_quote` is the sentence it came from.

Jobs also carry the employer's H-1B history (`sponsor`) from the US Department of Labor's public LCA disclosure data: certified H-1B filings in a fiscal year and the most common job titles. Download the yearly LCA files (`.xlsx`) from the DOL's Foreign Labor Certification performance data page and import them:

```bash
go run ./cmd/import-lca -year FY2025 LCA_Disclosure_Data_FY2025_Q1.xlsx LCA_Disclosure_Data_FY2025_Q2.xlsx
```

On Heroku the command is built as `bin/import-lca`, so it can run in a one-off dyno that downloads the files itself (the files are large; a bigger dyno keeps it from running out of memory):

```bash
heroku run --size=performance-m -a hunt-hq bash
curl -fL -A "Mozilla/5.0" -o q1.xlsx "<link to the Q1 file>"   # and q2, q3, q4
bin/import-lca -year FY2025 q1.xlsx q2.xlsx q3.xlsx q4.xlsx
```

Pass all of one fiscal year's quarters in one run. A filing that appears in more than one file (same `CASE_NUMBER`) is counted once. It reads `.xlsx` or `.csv`, counts certified H-1B rows per employer and replaces that employer's data. It also keeps the offered pay (`WAGE_RATE_OF_PAY_FROM` and `WAGE_UNIT_OF_PAY`, turned into a yearly amount; amounts outside $15k to $2M are dropped) as `h1b_wages`: minimum, quartiles, median and maximum per employer and job title (up to 200 titles each) plus one row for all the employer's filings. Rerun the import after upgrading to fill it. Employer names are matched loosely (case, punctuation and suffixes like Inc, LLC or Corp are ignored), so a few employers that file under another legal name won't match. `GET /visa-data` says whether data is loaded. `GET /jobs?visa=likely` keeps jobs whose posting offers sponsorship or whose employer filed H-1Bs (and whose posting doesn't rule it out); `visa=open` hides postings that rule it out.

## OPT counter, H-1B pay and cap-exempt jobs

- **OPT counter** (`internal/opt`, `GET/PUT/DELETE /opt`): the user's OPT kind (`opt`: 90 unemployment days; `stem`: 150 in total), start and end dates and work periods (up to 30, `YYYY-MM-DD` text). Every day from the start through today (US Eastern) or the end date that no work period covers counts as unemployed. The answer has the days used and left, whether the user is employed today, and the last day within the limit if they stay unemployed. It's an estimate: the DSO and the SEVP Portal hold the official record.
- **H-1B pay** (`internal/visa/wages.go`): `GET /h1b/employers?q=` finds employers in the filings (8, most filings first; `loaded` says whether pay data exists); `GET /h1b/wages?key=&title=` gives an employer's pay for titles like `title` (word overlap, short forms like "Sr" and "Mgr" written out) and for all roles. US jobs carry `h1b_wages` on `GET /jobs/:id`: the 3 closest titles and the all-roles row.
- **Cap-exempt** (`internal/capexempt`): jobs get `cap_exempt` = `posting` when the posting says it's exempt from the H-1B cap (`cap_exempt_quote` is the sentence; "not cap-exempt" or "cap-subject" rules it out), else `university` or `research` from the employer's name (universities, colleges, research institutes, national labs, cancer centers; company words like Inc or LLC rule it out). Set when jobs are stored, and for older jobs at startup. `GET /jobs?cap_exempt=1` keeps only these.

## Mock interviews

`POST /jobs/:id/mock-interviews` starts a 5-question session (`quota`: mock interviews). The questions come from the job's interview prep pack when it has at least 5 (a mix of categories), else Claude writes them in the background. `POST /mock-interviews/:id/answer {index, answer}` (or `{index, skip: true}`) answers the questions in order; Claude grades each answer in the background (1-5 score, summary, up to 3 strengths and 3 things to improve, and a stronger answer built only from the user's own answer and resume, with missing details in [brackets]). The next question can be answered meanwhile. A session is done when every question is graded or skipped; its score is the average of the graded answers. A failed grade can be answered again. `GET /jobs/:id/mock-interviews` lists the last 10, `GET`/`DELETE /mock-interviews/:id`. Sessions stuck after a restart are marked failed when read.

## Ghost jobs, reply rates and the offer copilot

- **Is it still open?** (`internal/ghost`, no Claude): every full read of a Greenhouse, Lever or Ashby board (watchlist checks, and `GET /jobs/:id/freshness`, which reads the job's board at most every 6 hours, or after an hour when the last read failed) updates `board_openings` (first seen, last seen, closed) and `board_checks`. A failed or empty read closes nothing. Each job gets `freshness`: closed when the board no longer lists it, else signals (days open, a repost of a posting first seen 3+ weeks earlier, evergreen or "talent pool" wording with `evergreen_quote`, how often the company replies) adding up to `ok`, `caution` or `likely_ghost`. The forecast is the median days the company's openings stayed listed (5+ closed openings), else across all boards (20+), with `soon` when the job is three quarters of the way there. Openings not seen for a year are pruned daily. Only jobs with an auto route or a board source are checked.
- **Will they reply?** (`internal/replies`): an application counts once it has an outcome or is more than 21 days old; any outcome counts as a reply. Numbers for a company show only with 5+ applications from 3+ people, and are never tied to anyone. Jobs carry `replies` (with `mine`, the user's own record there); `GET /companies/replies?q=` lists companies. `PATCH /jobs/:id {"no_reply": true}` records "no reply yet" on a waiting application (409 otherwise); the 5-day "did they reply?" email asks the same.
- **Offer copilot** (`internal/offer`, `GET/PUT/PATCH/DELETE /jobs/:id/offer`, `POST /jobs/:id/offer/plan`, `quota`: offer plans): the user enters the offer (currency, base, bonus, sign-on, equity, dates, other offers, notes, up to 5 priorities). Benchmarks are the posting's range (same currency), H-1B pay for similar titles at the employer (US, USD) and the user's own target from the profile. Claude writes the plan in the background (summary, asks, talking points, email, call script, questions, what to avoid) using only those numbers, with [brackets] for anything missing. `PATCH {result, final_base}` records how it ended. Not financial or legal advice.

## Your board: match score, hidden companies, daily email

- **Match score** (`internal/match`): every job gets a 0-100 score against the user's parsed resume, without calling Claude: the share of the skills the posting asks for that the resume shows (a built-in list of a few hundred skills, plus the resume's own), how close the job title is to the resume's titles, and a small penalty when the level is far from the profile's years of experience. `match_hits` and `match_missing` list the skills behind it. Jobs are scored when stored, all of a user's jobs again when a resume is read or removed or the years of experience change, and older jobs at startup. `GET /jobs?sort=match` puts the best first.
- **Hidden companies and staffing agencies** (`internal/companies`): `POST /hidden-companies {name}` or `{job_id}`, `DELETE /hidden-companies/:id`; `PATCH /preferences {hide_staffing}` hides jobs from staffing agencies and job resellers (a list of known firms plus name patterns; `jobs.staffing`). Hiding only affects jobs the user hasn't acted on (new or ready), on the board, in the daily email and in auto-prepare; saved and applied jobs stay.
- **Pipeline**: jobs can be `saved` (shortlisted). `GET /jobs?status=saved,applied&sort=updated` gives the pipeline; moving a job out of applied clears `applied_at` and the outcome.
- **Daily email** (`internal/digest`): around 8am in the user's market (New York time for the US, India time for India), users with `digest_email` on (the default; `PATCH /preferences {digest_email}`) and new jobs since the last email get the best 8, best matches first. Checked every `DIGEST_INTERVAL` (default 10 minutes; `0` turns it off); `users.last_digest_at` is claimed before sending, so it goes out once a day. Its unsubscribe link opens the dashboard's `/unsubscribe` page, and mail apps' one-click unsubscribe (`List-Unsubscribe-Post`) posts through the dashboard; both end at `POST /email/unsubscribe?t=TOKEN` (no session; `users.email_token`).

## Resumes, answer bank, follow-ups and India details

- **Several resumes** (`internal/resume/pick`): up to 5 per user (`GET /resumes`, `POST /resumes` with `file` and `name`, `PUT /resumes/:id` for a new file, `PATCH /resumes/:id {name, is_default}`, `DELETE /resumes/:id`, `GET /resumes/:id/file`, `POST /resumes/:id/read`). One is the default (a partial unique index keeps it to one): it fills the profile and is used for jobs whose search doesn't pick another. A search's `resume_id` picks the resume its jobs are scored, checked, tailored, prepared and applied with. `/profile/resume` routes act on the default. Each upload is read by Claude, so it counts against the plan's resume reads.
- **Answer bank** (`internal/apply/bank.go`): `GET/POST /answers`, `PATCH/DELETE /answers/:id`, up to 300. Saved answers fill application questions after the profile and before Claude: the same question (normalized) is filled as is; a differently worded one with the same meaning (word overlap) is filled and marked for review. Self-identification questions, files and consent boxes never come from it. Saving the same question again replaces the answer.
- **Did they reply?** (`internal/followup`): about 5 days after applying, around 9am in the user's market, one email lists applications without an outcome (at most 6; each job is asked about once) with buttons: they replied, interview, rejected, no reply yet. The buttons open the dashboard's `/reply` page, which asks before saving (mail scanners open links) through `GET/POST /email/reply` (no session; each link is signed for its job with the user's `email_token`). Users turn it off with `PATCH /preferences {checkin_email}` or its unsubscribe link (`list=checkin`). Runs every `DIGEST_INTERVAL`.
- **Follow-ups**: a week after applying (and a week after the last follow-up, up to 2, within 45 days), `GET /followups` lists applications due for one, each with a draft email and a LinkedIn note (300 characters). Drafts come from a template, never Claude, and use only what the app knows: the job, the date, the user's name and contact details, and the skills from the posting that are on the resume. Nothing is sent for the user. `GET /jobs/:id/follow-up` drafts for one job; `POST` records that one was sent.
- **India**: the profile has `notice_period_days`, `serving_notice`, `last_working_day`, `current_ctc` and `expected_ctc` (yearly, in the profile's currency), used for those questions on application forms (in lakhs when the form asks for LPA; notice periods pick the closest option). Jobs get `notice_days` from their posting ("immediate joiners" is 0, "notice period up to 30 days" is 30; `internal/india`).

## Watchlist and alerts

Users can watch up to 25 companies by their Greenhouse, Lever or Ashby job board (`POST /watchlist` with the board link). The boards' public APIs are checked every `WATCH_INTERVAL` (default 20 minutes; `0` turns it off), once per board however many users watch it. Openings whose title matches the watch's keywords (or, if empty, the user's search roles and target titles) and location are stored like fetched jobs. The first check only records what's open; later checks create an alert per new job (`GET /alerts`, `POST /alerts/read`), and with `AUTO_PREPARE=true` the application is prepared straight away. `POST /watchlist/:id/check` checks one now.

## Interview prep

`POST /jobs/:id/interview-prep` asks Claude for a prep pack in the background: what the role will assess, likely questions by category, practice stories in STAR form, questions to ask and a checklist. Stories come only from the resume: each must name the resume entry it came from, stories that don't are dropped, and missing details (numbers, outcomes) are listed as gaps for the user to fill instead of being invented. `GET` returns the pack and whether it's still being written. Cost: roughly $0.05 to $0.10 per pack.

## Outcomes and the weekly report

Applied jobs can record what happened (`PATCH /jobs/:id` with `outcome`: `replied`, `interview`, `offer`, `rejected`, or empty). `GET /report?weeks_ago=0` returns a week's numbers (new jobs, applications, replies, interviews, by day, against the week before), the all-time funnel, which searches and watched companies lead to replies, uploaded vs tailored resume, and applications waiting 10+ days without a reply. Every week (`REPORT_SCHEDULE`, default Monday 8:41 in `FETCH_TIMEZONE`) each active user gets an alert that the report is ready.

## Deploying to Heroku

The repo is ready for Heroku's Go buildpack: `go.mod` tells it to build `cmd/server` (and `cmd/import-lca`), and the `Procfile` runs `bin/server`.

- Use a **Basic** dyno or higher. Eco dynos sleep after 30 minutes without traffic, and the daily fetch, watchlist checks and weekly report run inside the web process.
- Run **one** web dyno. A second one would run the scheduled work twice.
- Don't add the Heroku Postgres add-on: it replaces `DATABASE_URL`. Point `DATABASE_URL` at Supabase's session pooler (port 5432, `sslmode=require`).
- Set `APP_ENV=production`, plus the keys from `.env.example`. Keep `DB_MAX_OPEN_CONNS` below the Supabase pool size (for example 10), so there is room for other connections.
- Heroku restarts dynos about once a day; the server shuts down cleanly on `SIGTERM`.

## Layout

```
cmd/server/          entrypoint
internal/config/     env-based configuration
internal/database/   Postgres connection, pool settings, migrations
internal/auth/       accounts: password hashing, sessions, sign-in rate limits
internal/claude/     Claude API client (structured JSON output, resume blocks)
internal/interview/  interview prep packs and mock interviews
internal/opt/        OPT unemployment day counter
internal/capexempt/  cap-exempt hints from postings and employer names
internal/ghost/      board liveness, ghost-job signals and closing forecast
internal/replies/    anonymous reply rates per company
internal/offer/      offer details, benchmarks and the negotiation plan
internal/report/     weekly report numbers and alerts
internal/visa/       sponsorship signals, H-1B pay and DOL LCA import (cmd/import-lca)
internal/watch/      watchlist checks and new-job alerts
internal/resume/     reading resumes, resume checks, tailoring, PDF output
internal/docx/       text from DOCX files
internal/ats/        recognizes Greenhouse, Lever, Ashby, Workday, ... from apply links
internal/handlers/   HTTP handlers
internal/ingest/     stores jobs, merges duplicates, picks apply links, runs fetches
internal/models/     Gorm models (register them in models.All for AutoMigrate)
internal/plans/      plans (Free, trial, Starter, Pro), their limits and usage
internal/billing/    Stripe Checkout, portal, webhooks
internal/region/     US / India / not open yet, from the profile or the IP address
internal/files/      S3 bucket (DigitalOcean Spaces) for resume files
internal/router/     Gin routes and API token check
internal/scheduler/  daily fetch and weekly report schedules
internal/sources/    JSearch, Workday and job board (Greenhouse, Lever, Ashby) fetchers
```

## Promo codes and regions

Admins make promo codes at `POST /admin/promo-codes` (`{"code", "trial_days" (default 14), "max_uses" (0 = no limit), "expires_at" ("YYYY-MM-DD"), "note"}`), list them with their uses at `GET /admin/promo-codes`, and switch them off with `PATCH /admin/promo-codes/:id {"active": false}`. Users check a code with `GET /billing/promo?code=` and send it as `promo` to `POST /billing/checkout`: a US subscription then starts with that many free days (Stripe takes the card and charges after the trial). Each user can use a code once. Codes don't apply to India's one-time passes.

Hunt HQ is open in the US and India. A user's market is the country on their profile if it's one of those, else the country of their IP address (looked up in the `iploc` database built into the binary, IP2Location LITE data), else the US. The frontend's server passes the visitor's address in `X-Client-IP`. Searches are always for the user's market, `GET /billing` lists only its prices, and adding searches or watched companies and checkout answer 403 `region_unavailable` elsewhere. Those users can ask us to open in their country (`GET`/`POST /region-request`; admins read `GET /admin/region-requests`). `GET /region` (no sign-in) is the visitor's market, for the landing page.

## Resume files

With `S3_ENDPOINT`, `S3_BUCKET`, `S3_ACCESS_KEY_ID` and `S3_SECRET_ACCESS_KEY` set, uploaded resumes go to that bucket under `resumes/<user id>/`, private, and the `resumes` row keeps only `file_key` and `file_url`. The app reads them back with its keys (`resume.Load`), so the bucket never needs to be public. A new upload deletes the old file, removing the resume deletes it, and deleting the account deletes the user's folder. On start, files still in the database (`resumes.data`) are moved to the bucket. Without these settings, files stay in `resumes.data`.

## Configuration

Set `DATABASE_URL`, or the individual `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`, `DB_NAME`, `DB_SSLMODE` vars.
For hosted Postgres (Neon, Supabase, RDS, etc.) you'll usually want `sslmode=require`.
See `.env.example` for all options.

### Supabase

Use the **pooler** connection string from *Project Settings → Database → Connection string*:

```
DATABASE_URL=postgresql://postgres.<project-ref>:<password>@aws-0-<region>.pooler.supabase.com:6543/postgres?sslmode=require
DB_PREFER_SIMPLE_PROTOCOL=true
```

Port `6543` is transaction mode, which doesn't support prepared statements, so
`DB_PREFER_SIMPLE_PROTOCOL=true` is required there. On session mode (port `5432`
on the pooler host) it can be left `false`.
