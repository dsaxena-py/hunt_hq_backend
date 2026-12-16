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

- **JSearch**, which covers LinkedIn, Indeed, Glassdoor, Monster, ZipRecruiter and company career sites through Google for Jobs. Each saved search query runs once; each page (up to 10 jobs) costs one JSearch credit. Needs `JSEARCH_API_KEY`.
- **Workday** careers sites of companies you add, e.g. `https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite`.

Jobs are merged when the same company, title and location show up again. Each job gets an `apply_route`:

- `auto`: it has a Greenhouse, Lever or Ashby link on the employer's own board, so Hunt HQ can apply later.
- `manual`: LinkedIn, Indeed, Workday and other sites, which you apply to yourself.

### API

All routes are under `/api/v1` and need `Authorization: Bearer $API_TOKEN` when `API_TOKEN` is set.

| Method | Path | Purpose |
|---|---|---|
| GET | `/jobs?status=&route=&ats=&q=&limit=&offset=` | List jobs, newest first |
| GET | `/jobs/:id` | One job, with description |
| PATCH | `/jobs/:id` | `{"status": "new" \| "ready" \| "applied" \| "skipped"}` |
| GET, POST | `/search-queries` | Saved JSearch searches |
| PATCH, DELETE | `/search-queries/:id` | |
| GET, POST | `/workday-companies` | Workday sites to check |
| PATCH, DELETE | `/workday-companies/:id` | |
| POST | `/fetch-runs` | Fetch now (runs in the background) |
| GET | `/fetch-runs`, `/fetch-runs/:id` | Fetch history and errors |

Example:

```bash
curl -X POST localhost:8080/api/v1/search-queries \
  -H "Authorization: Bearer $API_TOKEN" \
  -d '{"query": "growth engineer in new york", "date_posted": "3days", "num_pages": 1}'

curl -X POST localhost:8080/api/v1/workday-companies \
  -H "Authorization: Bearer $API_TOKEN" \
  -d '{"name": "NVIDIA", "careers_url": "https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite", "search_text": "growth"}'

curl -X POST localhost:8080/api/v1/fetch-runs -H "Authorization: Bearer $API_TOKEN"
```

## Layout

```
cmd/server/          entrypoint
internal/config/     env-based configuration
internal/database/   Postgres connection, pool settings, migrations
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
