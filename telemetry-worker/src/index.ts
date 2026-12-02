import postgres from "postgres";

const VALID_TYPES = new Set([
  "cli_command",
  "slash_command",
  "provider_call",
  "turn_usage",
  "failure_signal",
]);

const MAX_BODY_BYTES = 256 * 1024;
const MAX_BATCH_EVENTS = 100;
const MIN_TS_MS = Date.UTC(2020, 0, 1);
// Public collector: reject events stamped far in the future so junk rows can
// never evade the 90-day retention prune or skew time-windowed analytics.
const MAX_FUTURE_SKEW_MS = 24 * 60 * 60 * 1000;

interface TelemetryEventRow {
  id: string;
  install_id: string;
  ts: string;
  event_type: string;
  cli_version: string;
  os: string;
  arch: string;
  terminal: string | null;
  command: string | null;
  slash_command: string | null;
  surface: string | null;
  exit_code: number | null;
  headless: boolean | null;
  duration_ms: number | null;
  provider: string | null;
  model_family: string | null;
  model_id: string | null;
  http_status: number | null;
  error_kind: string | null;
  retry_count: number | null;
  latency_ms: number | null;
  session_kind: string | null;
  ephemeral: boolean | null;
  harness_version: string | null;
  permission_mode: string | null;
  input_tokens: number | null;
  output_tokens: number | null;
  cache_tokens: number | null;
  cost_usd: number | null;
  rounds: number | null;
  tool_calls: number | null;
  tool_errors: number | null;
  turn_status: string | null;
  failure_class: string | null;
  tool: string | null;
  signature: string | null;
}

function getConnStr(env: Cloudflare.Env): string {
  const cs = env.HYPERDRIVE?.connectionString || env.DATABASE_URL;
  if (!cs) {
    throw new Error("Neither HYPERDRIVE nor DATABASE_URL binding is configured");
  }
  return cs;
}

function createSqlClient(env: Cloudflare.Env): postgres.Sql {
  return postgres(getConnStr(env), {
    max: 5,
    fetch_types: false,
    prepare: true,
    connection: {
      application_name: "Cloudflare Hyperdrive",
    },
  });
}

function closeSql(ctx: ExecutionContext, sql: postgres.Sql): void {
  ctx.waitUntil(
    sql.end({ timeout: 2 }).catch((err) => {
      console.error(
        JSON.stringify({
          message: "sql.end failed",
          error: err instanceof Error ? err.message : String(err),
        }),
      );
    }),
  );
}

const RETENTION_DAYS = 90;

interface RateLimitBinding {
  limit(options: { key: string }): Promise<{ success: boolean }>;
}

async function rateLimitOk(
  binding: RateLimitBinding | undefined,
  request: Request,
  scope: string,
): Promise<boolean> {
  if (!binding) return true;
  const ip = request.headers.get("cf-connecting-ip") || "unknown";
  const { success } = await binding.limit({ key: `${scope}:${ip}` });
  return success;
}

function clampStr(val: unknown, maxLen = 120): string | null {
  if (typeof val !== "string") return null;
  const s = val.trim();
  if (!s) return null;
  return s.slice(0, maxLen);
}

function optInt(val: unknown): number | null {
  if (typeof val !== "number" || !Number.isFinite(val)) return null;
  return Math.trunc(val);
}

function optNum(val: unknown): number | null {
  if (typeof val !== "number" || !Number.isFinite(val)) return null;
  return val;
}

function sanitizeEvent(raw: unknown): TelemetryEventRow | null {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
  const o = raw as Record<string, unknown>;

  const id = clampStr(o.id, 64);
  const installId = clampStr(o.installId, 64);
  const type = clampStr(o.type, 32);
  const cliVersion = clampStr(o.cliVersion, 32);
  const os = clampStr(o.os, 24);
  const arch = clampStr(o.arch, 24);
  const tsNum = optInt(o.ts);

  if (
    !id ||
    !installId ||
    !type ||
    !VALID_TYPES.has(type) ||
    !cliVersion ||
    !os ||
    !arch ||
    tsNum === null ||
    tsNum < MIN_TS_MS ||
    tsNum > Date.now() + MAX_FUTURE_SKEW_MS
  ) {
    return null;
  }

  return {
    id,
    install_id: installId,
    ts: new Date(tsNum).toISOString(),
    event_type: type,
    cli_version: cliVersion,
    os,
    arch,
    terminal: clampStr(o.terminal, 32),
    command: clampStr(o.command, 48),
    slash_command: clampStr(o.slashCommand, 48),
    surface: clampStr(o.surface, 24),
    exit_code: optInt(o.exitCode),
    headless: typeof o.headless === "boolean" ? o.headless : null,
    duration_ms: optInt(o.durationMs),
    provider: clampStr(o.provider, 48),
    model_family: clampStr(o.modelFamily, 48),
    model_id: clampStr(o.modelId, 96),
    http_status: optInt(o.httpStatus),
    error_kind: clampStr(o.errorKind, 32),
    retry_count: optInt(o.retryCount),
    latency_ms: optInt(o.latencyMs),
    session_kind: clampStr(o.sessionKind, 24),
    ephemeral: typeof o.ephemeral === "boolean" ? o.ephemeral : null,
    harness_version: clampStr(o.harnessVersion, 32),
    permission_mode: clampStr(o.permissionMode, 32),
    input_tokens: optInt(o.inputTokens),
    output_tokens: optInt(o.outputTokens),
    cache_tokens: optInt(o.cacheTokens),
    cost_usd: optNum(o.costUsd),
    rounds: optInt(o.rounds),
    tool_calls: optInt(o.toolCalls),
    tool_errors: optInt(o.toolErrors),
    turn_status: clampStr(o.turnStatus, 32),
    failure_class: clampStr(o.failureClass, 48),
    tool: clampStr(o.tool, 48),
    signature: clampStr(o.signature, 120),
  };
}

class PayloadTooLargeError extends Error {}

async function readTextBounded(request: Request, maxBytes: number): Promise<string> {
  const lenHeader = Number(request.headers.get("content-length") || "0");
  if (Number.isFinite(lenHeader) && lenHeader > maxBytes) {
    throw new PayloadTooLargeError();
  }
  if (!request.body) {
    return "";
  }

  const reader = request.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;

  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    if (!value) continue;
    total += value.byteLength;
    if (total > maxBytes) {
      await reader.cancel("payload too large");
      throw new PayloadTooLargeError();
    }
    chunks.push(value);
  }

  const combined = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    combined.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return new TextDecoder().decode(combined);
}

async function verifyToken(provided: string, expected: string): Promise<boolean> {
  const encoder = new TextEncoder();
  const [providedHash, expectedHash] = await Promise.all([
    crypto.subtle.digest("SHA-256", encoder.encode(provided)),
    crypto.subtle.digest("SHA-256", encoder.encode(expected)),
  ]);
  return crypto.subtle.timingSafeEqual(providedHash, expectedHash);
}

export default {
  async fetch(request: Request, env: Cloudflare.Env, ctx: ExecutionContext): Promise<Response> {
    const url = new URL(request.url);

    try {
      if (request.method === "GET" && url.pathname === "/health") {
        return Response.json({
          ok: true,
          dbConfigured: Boolean(env.HYPERDRIVE?.connectionString || env.DATABASE_URL),
        });
      }

      if (request.method === "POST" && url.pathname === "/v1/events") {
        if (!(await rateLimitOk(env.INGEST_RATE_LIMITER, request, "events"))) {
          return Response.json(
            { error: "rate limit exceeded" },
            { status: 429, headers: { "retry-after": "60" } },
          );
        }

        let rawText: string;
        try {
          rawText = await readTextBounded(request, MAX_BODY_BYTES);
        } catch (err) {
          if (err instanceof PayloadTooLargeError) {
            return Response.json({ error: "payload too large" }, { status: 413 });
          }
          throw err;
        }

        let body: { schema?: number; events?: unknown[] };
        try {
          body = JSON.parse(rawText);
        } catch {
          return Response.json({ error: "invalid JSON" }, { status: 400 });
        }
        if (body.schema !== 1 || !Array.isArray(body.events)) {
          return Response.json({ error: "expected { schema: 1, events: [] }" }, { status: 400 });
        }
        if (body.events.length > MAX_BATCH_EVENTS) {
          return Response.json(
            { error: `max ${MAX_BATCH_EVENTS} events per batch` },
            { status: 400 },
          );
        }

        const rows = body.events
          .map(sanitizeEvent)
          .filter((r): r is TelemetryEventRow => r !== null);
        if (rows.length === 0) {
          return Response.json({ accepted: 0 }, { status: 202 });
        }

        const sql = createSqlClient(env);
        try {
          const inserted = await sql`
            INSERT INTO telemetry_events ${sql(rows)}
            ON CONFLICT (id) DO NOTHING
          `;
          return Response.json({ accepted: Number(inserted.count ?? rows.length) }, { status: 202 });
        } finally {
          closeSql(ctx, sql);
        }
      }

      if (request.method === "GET" && url.pathname === "/v1/summary") {
        // Rate limit before checking credentials: an unauthenticated flood
        // must not get free unlimited token verification attempts.
        if (!(await rateLimitOk(env.SUMMARY_RATE_LIMITER, request, "summary"))) {
          return Response.json(
            { error: "rate limit exceeded" },
            { status: 429, headers: { "retry-after": "60" } },
          );
        }
        const token = env.ADMIN_TOKEN || "";
        const auth = request.headers.get("authorization") || "";
        const supplied = auth.startsWith("Bearer ") ? auth.slice(7) : "";
        if (!token || !supplied || !(await verifyToken(supplied, token))) {
          return Response.json({ error: "unauthorized" }, { status: 401 });
        }

        const sql = createSqlClient(env);
        try {
          const [hotspots, harnessImpact, providers, workflows, platforms] = await Promise.all([
            sql`SELECT * FROM v_rsi_hotspots LIMIT 25`,
            sql`SELECT * FROM v_harness_version_impact LIMIT 25`,
            sql`SELECT * FROM v_provider_reliability LIMIT 25`,
            sql`SELECT * FROM v_workflow_adoption LIMIT 30`,
            sql`SELECT * FROM v_platform_version_adoption LIMIT 30`,
          ]);
          return Response.json({
            hotspots,
            harnessImpact,
            providers,
            workflows,
            platforms,
          });
        } finally {
          closeSql(ctx, sql);
        }
      }

      return Response.json({ error: "not found" }, { status: 404 });
    } catch (err) {
      console.error(
        JSON.stringify({
          message: "unhandled error",
          method: request.method,
          path: url.pathname,
          error: err instanceof Error ? err.message : String(err),
        }),
      );
      return Response.json({ error: "Internal server error" }, { status: 500 });
    }
  },

  async scheduled(
    _controller: ScheduledController,
    env: Cloudflare.Env,
    ctx: ExecutionContext,
  ): Promise<void> {
    const sql = createSqlClient(env);
    ctx.waitUntil(
      sql`DELETE FROM telemetry_events WHERE ts < NOW() - (${RETENTION_DAYS} * INTERVAL '1 day')`
        .then((res) => {
          console.log(
            JSON.stringify({
              message: "retention prune",
              deleted: res.count,
              retentionDays: RETENTION_DAYS,
            }),
          );
        })
        .catch((err) => {
          console.error(
            JSON.stringify({
              message: "retention prune failed",
              error: err instanceof Error ? err.message : String(err),
            }),
          );
        })
        .finally(() => sql.end({ timeout: 5 }).catch(() => {})),
    );
  },
} satisfies ExportedHandler<Cloudflare.Env>;
