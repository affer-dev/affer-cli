import { existsSync, readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import postgres from "postgres";

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "..");

function loadDatabaseUrl() {
  if (process.env.DATABASE_URL?.trim()) {
    return process.env.DATABASE_URL.trim();
  }
  const devVars = resolve(root, ".dev.vars");
  if (existsSync(devVars)) {
    for (const rawLine of readFileSync(devVars, "utf8").split(/\r?\n/)) {
      const line = rawLine.trim();
      if (!line || line.startsWith("#")) continue;
      const eq = line.indexOf("=");
      if (eq === -1) continue;
      const key = line.slice(0, eq).trim();
      let val = line.slice(eq + 1).trim();
      if ((val.startsWith('"') && val.endsWith('"')) || (val.startsWith("'") && val.endsWith("'"))) {
        val = val.slice(1, -1);
      }
      if (key === "DATABASE_URL" && val) return val;
    }
  }
  throw new Error("Set DATABASE_URL in the environment or telemetry-worker/.dev.vars before running db:migrate");
}

const url = loadDatabaseUrl();
const schemaPath = resolve(root, "schema.sql");
const sql = postgres(url, { max: 1, fetch_types: false });

try {
  await sql.file(schemaPath);
  const views = await sql`
    SELECT table_name, table_type
    FROM information_schema.tables
    WHERE table_schema = 'public'
      AND table_name IN (
        'telemetry_events',
        'v_rsi_hotspots',
        'v_harness_version_impact',
        'v_provider_reliability',
        'v_workflow_adoption',
        'v_platform_version_adoption'
      )
    ORDER BY table_type, table_name
  `;
  console.log("Applied schema.sql successfully. Verified objects:");
  for (const row of views) {
    console.log(`- ${row.table_type}: ${row.table_name}`);
  }
} finally {
  await sql.end({ timeout: 5 });
}
