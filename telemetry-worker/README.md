# affer Telemetry Worker (Cloudflare Worker + Postgres)

Zero-PII ingest collector and SQL analytics backend for `affer-cli`.

## Endpoints
- `POST /v1/events` — Accepts batches `{ schema: 1, events: [...] }` (max 100 events / 256 KB), strictly allowlists fields, and upserts into Postgres `telemetry_events`.
- `GET /health` — Health probe.
- `GET /v1/summary` — Protected by `Authorization: Bearer $ADMIN_TOKEN`; returns aggregated RSI hotspots, `harness_version` friction rates, provider reliability/latency, workflow usage, and OS/version splits.

## Deployed

- Worker: `https://affer-telemetry-worker.affer.workers.dev`
- Ingest: `POST /v1/events` (attach this full URL to `affer telemetry enable --endpoint`)
- Health: `GET /health`
- Summary: `GET /v1/summary` with `Authorization: Bearer $ADMIN_TOKEN`
- Hyperdrive: `affer-telemetry-pg` → Neon direct endpoint (no `-pooler` host)
- Rate limits: ingest 60 req/min per IP, summary 30 req/min per IP
- Retention: daily `17 3 * * *` UTC cron deletes events older than 90 days

## Setup

1. **Apply Postgres schema** (works with Neon, Supabase, RDS, or self-hosted Postgres):
   ```bash
   cd telemetry-worker
   npm install
   # Option A (Node, no psql needed; reads DATABASE_URL env var or .dev.vars):
   npm run db:migrate
   # Option B (psql):
   psql "$DATABASE_URL" -f schema.sql
   ```

2. **Configure Hyperdrive:**
   ```bash
   npx wrangler hyperdrive create affer-telemetry-pg --connection-string="$DATABASE_URL"
   ```
   Put the returned Hyperdrive ID in `wrangler.jsonc`.

3. **Deploy, then set the admin secret:**
   ```bash
   npx wrangler deploy
   npx wrangler secret put ADMIN_TOKEN   # creates a new version with the secret
   ```

4. **Point `affer` at your deployed worker** (only needed for a self-hosted or renamed worker — the CLI already defaults to the hosted collector above):
   ```bash
   affer telemetry enable --mode remote --endpoint https://<your-worker>.workers.dev/v1/events --global
   ```

## CLI behavior

Telemetry ships **on by default** in remote mode against the hosted collector. No config file is required on first run.

- Turn it off from the TUI: `/telemetry off` (writes `telemetry.enabled=false` to the global `affer.json` and stops the live recorder immediately).
- Turn it back on: `/telemetry on`; switch modes with `/telemetry local` or `/telemetry remote`; inspect with `/telemetry` or `/telemetry status`.
- CLI equivalents: `affer telemetry disable --global`, `affer telemetry enable --global [--mode local|remote] [--endpoint URL]`.
- Privacy overrides still win over every file: `AFFER_TELEMETRY=off`, `DO_NOT_TRACK=1`, or `--no-telemetry` for a single invocation.

Layered config applies: a project `affer.json` that explicitly sets `telemetry.enabled` overrides the global opt-out for that project.
