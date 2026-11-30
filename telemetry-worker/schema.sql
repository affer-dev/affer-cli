-- Postgres schema & analytics views for affer-cli telemetry (Cloudflare Worker + Hyperdrive/Postgres)

CREATE TABLE IF NOT EXISTS telemetry_events (
  id              TEXT PRIMARY KEY,
  install_id      TEXT NOT NULL,
  ts              TIMESTAMPTZ NOT NULL,
  event_type      TEXT NOT NULL,
  cli_version     TEXT NOT NULL,
  os              TEXT NOT NULL,
  arch            TEXT NOT NULL,
  terminal        TEXT,

  command         TEXT,
  slash_command   TEXT,
  surface         TEXT,
  exit_code       INTEGER,
  headless        BOOLEAN,
  duration_ms     BIGINT,

  provider        TEXT,
  model_family    TEXT,
  model_id        TEXT,
  http_status     INTEGER,
  error_kind      TEXT,
  retry_count     INTEGER,
  latency_ms      BIGINT,
  session_kind    TEXT,
  ephemeral       BOOLEAN,
  harness_version TEXT,
  permission_mode TEXT,
  input_tokens    BIGINT,
  output_tokens   BIGINT,
  cache_tokens    BIGINT,
  cost_usd        DOUBLE PRECISION,
  rounds          INTEGER,
  tool_calls      INTEGER,
  tool_errors     INTEGER,
  turn_status     TEXT,

  failure_class   TEXT,
  tool            TEXT,
  signature       TEXT,

  received_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_telemetry_type_ts
  ON telemetry_events (event_type, ts DESC);

CREATE INDEX IF NOT EXISTS idx_telemetry_hotspots
  ON telemetry_events (failure_class, model_family, tool, os)
  WHERE event_type = 'failure_signal';

CREATE INDEX IF NOT EXISTS idx_telemetry_provider
  ON telemetry_events (provider, model_family, error_kind, ts DESC)
  WHERE event_type = 'provider_call';

CREATE INDEX IF NOT EXISTS idx_telemetry_harness
  ON telemetry_events (harness_version, event_type, ts DESC)
  WHERE harness_version IS NOT NULL AND harness_version <> '';

CREATE INDEX IF NOT EXISTS idx_telemetry_platform
  ON telemetry_events (os, arch, cli_version, ts DESC);

-- 1. Failure hotspots feeding upstream RSI fixes
CREATE OR REPLACE VIEW v_rsi_hotspots AS
SELECT
  failure_class,
  COALESCE(NULLIF(model_family, ''), 'unknown') AS model_family,
  COALESCE(NULLIF(tool, ''), '-') AS tool,
  os,
  COUNT(*)::INT AS occurrences,
  COUNT(DISTINCT install_id)::INT AS affected_installs,
  MAX(signature) AS sample_signature,
  MAX(ts) AS last_seen
FROM telemetry_events
WHERE event_type = 'failure_signal'
GROUP BY 1, 2, 3, 4
ORDER BY occurrences DESC;

-- 2. Real-world harness_version friction rate before/after promotions
CREATE OR REPLACE VIEW v_harness_version_impact AS
SELECT
  harness_version,
  COUNT(*) FILTER (WHERE event_type = 'turn_usage')::INT AS turns,
  COUNT(*) FILTER (WHERE event_type = 'failure_signal')::INT AS signals,
  ROUND(
    (COUNT(*) FILTER (WHERE event_type = 'failure_signal')::NUMERIC /
     NULLIF(COUNT(*) FILTER (WHERE event_type = 'turn_usage'), 0)),
    4
  ) AS signals_per_turn,
  COALESCE(SUM(tool_errors) FILTER (WHERE event_type = 'turn_usage'), 0)::INT AS tool_errors,
  ROUND(AVG(duration_ms) FILTER (WHERE event_type = 'turn_usage'))::BIGINT AS avg_turn_ms,
  MIN(ts) AS first_seen,
  MAX(ts) AS last_seen
FROM telemetry_events
WHERE harness_version IS NOT NULL AND harness_version <> ''
GROUP BY harness_version
ORDER BY first_seen DESC;

-- 3. Provider reliability, HTTP error breakdown, and p95 latency
CREATE OR REPLACE VIEW v_provider_reliability AS
SELECT
  COALESCE(NULLIF(provider, ''), 'unknown') AS provider,
  COUNT(*)::INT AS calls,
  COUNT(*) FILTER (WHERE COALESCE(error_kind, 'ok') = 'ok')::INT AS ok_count,
  COUNT(*) FILTER (WHERE error_kind = 'http_401')::INT AS http_401,
  COUNT(*) FILTER (WHERE error_kind = 'http_429')::INT AS http_429,
  COUNT(*) FILTER (WHERE error_kind = 'http_5xx')::INT AS http_5xx,
  COUNT(*) FILTER (WHERE error_kind = 'stream_drop')::INT AS stream_drops,
  ROUND(
    (COUNT(*) FILTER (WHERE COALESCE(error_kind, 'ok') <> 'ok')::NUMERIC / NULLIF(COUNT(*), 0)),
    4
  ) AS error_rate,
  ROUND(AVG(latency_ms))::BIGINT AS avg_latency_ms,
  PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY latency_ms)::BIGINT AS p95_latency_ms
FROM telemetry_events
WHERE event_type = 'provider_call'
GROUP BY 1
ORDER BY calls DESC;

-- 4. CLI & slash workflow usage
CREATE OR REPLACE VIEW v_workflow_adoption AS
SELECT
  event_type,
  COALESCE(command, slash_command, '(unknown)') AS name,
  COUNT(*)::INT AS hits,
  COUNT(DISTINCT install_id)::INT AS installs,
  COUNT(*) FILTER (WHERE exit_code IS NOT NULL AND exit_code <> 0)::INT AS non_zero_exits
FROM telemetry_events
WHERE event_type IN ('cli_command', 'slash_command')
GROUP BY event_type, name
ORDER BY hits DESC;

-- 5. OS/Arch + CLI version adoption
CREATE OR REPLACE VIEW v_platform_version_adoption AS
SELECT
  cli_version,
  os,
  arch,
  COUNT(DISTINCT install_id)::INT AS active_installs,
  COUNT(*)::INT AS events,
  MAX(ts) AS last_seen
FROM telemetry_events
GROUP BY cli_version, os, arch
ORDER BY active_installs DESC, events DESC;
