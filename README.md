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

Every day at `FETCH_SCHEDULE` (default 8:45 in `FETCH_TIMEZONE`), Hunt HQ fetches new jobs from:

- **JSearch**, which covers LinkedIn, Indeed, Glassdoor, Monster, ZipRecruiter and company career sites through Google for Jobs. Each saved search runs once; each page (up to 10 jobs) costs one JSearch credit. Needs `JSEARCH_API_KEY`.
- **Workday** careers sites of companies you add, e.g. `https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite`.

A saved search has a job role, an optional location, a work site (`any`, `remote`, `hybrid`, `onsite`), a yearly salary range, job types (`FULLTIME`, `CONTRACTOR`, `PARTTIME`, `INTERN`) and experience levels. JSearch only filters role, location, remote, job type and experience itself, so Hunt HQ filters the rest after fetching (counted as `filtered` on the fetch run):

- **Work site**: worked out from each posting (`work_site` on the job): hybrid if the title, location or description says so, remote if JSearch flags it or the title/location says remote, otherwise on-site. Jobs it can't place are kept.
- **Salary**: hourly, daily, weekly and monthly pay is converted to yearly; a job is kept if its range overlaps yours. Jobs that list no salary are kept unless `salary_required` is set.

Jobs are merged when the same company, title and location show up again. Each job gets an `apply_route`:

- `auto`: it has a Greenhouse, Lever or Ashby link on the employer's own board, so Hunt HQ can apply later.
- `manual`: LinkedIn, Indeed, Workday and other sites, which you apply to yourself.

### Accounts

Each user signs up with an email and password (hashed with bcrypt). Signing in returns a session token, valid for 30 days and extended while in use; send it as `Authorization: Bearer <token>`. Jobs, searches, Workday companies and fetches belong to the user who created them. The first account to sign up takes over any data created before accounts existed.

Sign-in is limited to 10 attempts per email and 30 per IP address every 15 minutes. Set `SIGNUPS_ENABLED=false` to stop new accounts.

### API

All routes are under `/api/v1`. Everything except sign-up and sign-in needs a session token.

| Method | Path | Purpose |
|---|---|---|
| POST | `/auth/signup` | `{"email", "password", "first_name", "last_name"}` → `{"token", "expires_at", "user"}` |
| POST | `/auth/signin` | `{"email", "password"}` → `{"token", "expires_at", "user"}` |
| POST | `/auth/signout` | End this session |
| GET | `/auth/me` | The signed-in user |
| GET, PUT | `/profile` | Contact details, links, work authorization, preferences (PUT replaces all fields) |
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
| POST | `/fetch-runs` | Fetch now (runs in the background) |
| GET | `/fetch-runs`, `/fetch-runs/:id` | Fetch history and errors |
| GET | `/applications?status=` | Prepared applications, counts per status |
| POST | `/applications/prepare` | Prepare applications (`{"job_ids": [...]}`, or empty for every waiting auto-apply job) |
| GET, PATCH, DELETE | `/applications/:id` | View, edit answers and cover letter, discard |
| POST | `/applications/approve` | Approve ready applications (`{"ids": [...]}` or `{"all_ready": true}`) |

Example (`TOKEN` is the `token` returned by sign-up or sign-in):

```bash
curl -X POST localhost:8080/api/v1/search-queries \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"role": "growth engineer", "location": "New York, NY", "work_site": "hybrid", "salary_min": 140000, "date_posted": "3days"}'

curl -X POST localhost:8080/api/v1/workday-companies \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name": "NVIDIA", "careers_url": "https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite", "search_text": "growth"}'

curl -X POST localhost:8080/api/v1/fetch-runs -H "Authorization: Bearer $TOKEN"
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
2. Fills what the profile covers: name, email, phone, links, sponsorship, work authorization, relocation.
3. Sends the resume (the tailored one if you made one for this job), profile, job description and the remaining questions to Claude (`ANTHROPIC_API_KEY`), which writes a cover letter and drafts answers. It is told never to invent facts; anything it isn't sure of is flagged for review. Demographic/EEO questions are never answered for you.
4. The application is `ready` if every required answer is filled, else `needs_review`. You approve ready ones (one tap for all of them).

Nothing is submitted yet: `approved` applications wait for the submitter (next step). With `AUTO_PREPARE=true`, new auto-apply jobs are prepared right after the daily fetch, at most `PREPARE_MAX_PER_RUN` per run.

Cost: roughly $0.05 to $0.10 per application with Claude Opus 5.5 at medium effort; the resume and profile are cached across a batch.

## Layout

```
cmd/server/          entrypoint
internal/config/     env-based configuration
internal/database/   Postgres connection, pool settings, migrations
internal/auth/       accounts: password hashing, sessions, sign-in rate limits
internal/claude/     Claude API client (structured JSON output, resume blocks)
internal/resume/     reading resumes, resume checks, tailoring, PDF output
internal/docx/       text from DOCX files
internal/ats/        recognizes Greenhouse, Lever, Ashby, Workday, ... from apply links
internal/handlers/   HTTP handlers
internal/ingest/     stores jobs, merges duplicates, picks apply links, runs fetches
internal/models/     Gorm models (register them in models.All for AutoMigrate)
internal/router/     Gin routes and API token check
internal/scheduler/  daily fetch schedule
internal/sources/    JSearch and Workday fetchers
```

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
