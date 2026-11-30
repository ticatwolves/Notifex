import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { chromium, expect, test } from "@playwright/test";
import lighthouse from "lighthouse";
import desktop from "lighthouse/core/config/desktop-config.js";
import { asClient, shopApp } from "./helpers";

// Lighthouse CI for the console (docs/05, ADR-017 §5, slice 10): signed-out
// and signed-in pages against the production build, desktop preset. Scores
// are floors; a drop below one fails the run. Lighthouse drives a persistent
// browser profile holding the test user's session cookie, so signed-in pages
// are audited as that user sees them.

test.skip(!process.env.WEB_URL, "Lighthouse runs against the full stack: set WEB_URL (make web-e2e-stack)");
test.describe.configure({ mode: "serial" });

const FLOORS = { performance: 0.9, accessibility: 0.95, "best-practices": 0.9 } as const;
const PORT = 9333;

test("console pages meet the Lighthouse floors", async ({ page, context, baseURL }) => {
  test.setTimeout(240_000);
  await asClient(context);
  const { base } = await shopApp(page, baseURL!, "Lighthouse Co");
  // The session cookie exactly as the browser stored it at sign-in.
  const session = (await context.cookies()).find((c) => c.name === "__Host-nfx_session")!;
  const profile = mkdtempSync(join(tmpdir(), "nfx-lh-"));
  const browser = await chromium.launchPersistentContext(profile, { args: [`--remote-debugging-port=${PORT}`] });
  const results: string[] = [];
  try {
    // Signed out first, then with the session.
    const pages: [string, boolean][] = [["/login", false], [`${base}/runs`, true], [`${base}/metrics`, true]];
    for (const [path, signedIn] of pages) {
      if (signedIn) await browser.addCookies([session]);
      const r = await lighthouse(`${baseURL}${path}`, { port: PORT, output: "json", logLevel: "error" }, desktop);
      const lhr = r!.lhr;
      expect(lhr.finalDisplayedUrl, `${path} was redirected (signed out?)`).toContain(path);
      for (const [cat, floor] of Object.entries(FLOORS)) {
        const score = lhr.categories[cat]!.score ?? 0;
        results.push(`${path} ${cat} ${score.toFixed(2)} (floor ${floor})`);
        const failing = Object.values(lhr.audits).filter((a) => a.score !== null && a.score < 1 && lhr.categories[cat]!.auditRefs.some((ref) => ref.id === a.id && ref.weight > 0)).map((a) => a.id);
        expect.soft(score, `${path} ${cat}: failing audits ${failing.join(", ")}`).toBeGreaterThanOrEqual(floor);
      }
    }
  } finally {
    console.log(results.join("\n"));
    await browser.close();
    rmSync(profile, { recursive: true, force: true });
  }
});
