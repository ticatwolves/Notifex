// Client bundle gate (ADR-017 §5, slice 10), run after `next build`:
//  1. budget: gzipped client JS, in total and per chunk, may grow at most
//     about 10% over the recorded baseline (charter §6); raise the baseline
//     deliberately, in the same change that needs it;
//  2. leak scan: no server-only configuration or code in client chunks
//     (docs/05: "no secrets in client bundles").
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { gzipSync } from "node:zlib";

const BASELINE_KB = { total: 214, largestChunk: 71 }; // 2026-11-29, Phase 6 slice 10
const BUDGET_KB = { total: Math.round(BASELINE_KB.total * 1.1), largestChunk: Math.round(BASELINE_KB.largestChunk * 1.1) };

// Strings that only server code holds. Finding one in a client chunk means a
// server module (or its configuration) was bundled for the browser.
const FORBIDDEN = [
  "NOTIFEX_API_URL", "CONSOLE_ORIGINS", "CONSOLE_OAUTH_PROVIDERS", "CONSOLE_PUBLIC_API_URL", // server configuration names
  process.env.NOTIFEX_API_URL, "http://api:8080",                  // the API's address
  "Authorization", "Bearer ",                                      // the API client's credential header
  "__Host-nfx_session", "__Host-nfx_oauth",                        // HttpOnly cookies JavaScript never reads
].filter(Boolean);

const files = [];
(function walk(dir) {
  for (const f of readdirSync(dir)) {
    const p = join(dir, f);
    if (statSync(p).isDirectory()) walk(p);
    else if (p.endsWith(".js")) files.push(p);
  }
})(".next/static");
if (files.length === 0) throw new Error("no client chunks under .next/static: run `next build` first");

let total = 0;
let largest = { kb: 0, file: "" };
const leaks = [];
for (const f of files) {
  const src = readFileSync(f);
  const kb = gzipSync(src).length / 1024;
  total += kb;
  if (kb > largest.kb) largest = { kb, file: f };
  const text = src.toString("utf8");
  for (const s of FORBIDDEN) if (text.includes(s)) leaks.push(`${f}: contains ${JSON.stringify(s)}`);
}

console.log(`client JS: ${files.length} chunks, ${total.toFixed(1)} KB gzipped (budget ${BUDGET_KB.total}); largest ${largest.kb.toFixed(1)} KB (budget ${BUDGET_KB.largestChunk}) ${largest.file}`);
const failures = [...leaks];
if (total > BUDGET_KB.total) failures.push(`total ${total.toFixed(1)} KB exceeds the ${BUDGET_KB.total} KB budget`);
if (largest.kb > BUDGET_KB.largestChunk) failures.push(`largest chunk ${largest.kb.toFixed(1)} KB exceeds the ${BUDGET_KB.largestChunk} KB budget`);
if (failures.length) {
  console.error(failures.join("\n"));
  process.exit(1);
}
