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

## Layout

```
cmd/server/          entrypoint
internal/config/     env-based configuration
internal/database/   Postgres connection, pool settings, migrations
internal/handlers/   HTTP handlers
internal/models/     Gorm models (register them in models.All for AutoMigrate)
internal/router/     Gin routes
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
