import AxeBuilder from "@axe-core/playwright";
import { expect, test } from "@playwright/test";

// Slice 3 smoke: the shell's security posture (ADR-017 §2, §3, §7). The full
// journeys arrive with the auth and sweep slices.

test("login page: security headers, CSRF cookie, no CSP violations", async ({ page, context }) => {
  const violations: string[] = [];
  page.on("console", (m) => {
    if (m.type() === "error" && /Content Security Policy|Refused to/i.test(m.text())) violations.push(m.text());
  });
  const res = await page.goto("/login");
  expect(res?.status()).toBe(200);
  const h = res!.headers();
  expect(h["content-security-policy"]).toMatch(/script-src 'self' 'nonce-[^']+' 'strict-dynamic'/);
  expect(h["content-security-policy"]).toContain("frame-ancestors 'none'");
  expect(h["cache-control"]).toBe("no-store");
  expect(h["x-content-type-options"]).toBe("nosniff");
  expect(h["x-frame-options"]).toBe("DENY");
  expect(h["referrer-policy"]).toBe("strict-origin-when-cross-origin");
  expect(h["x-powered-by"]).toBeUndefined();
  await expect(page.getByRole("heading", { name: "Sign in to Notifex" })).toBeVisible();

  const csrf = (await context.cookies()).find((c) => c.name === "__Host-nfx_csrf");
  expect(csrf, "CSRF cookie issued").toBeDefined();
  expect(csrf!.secure).toBe(true);
  expect(csrf!.httpOnly).toBe(true);
  expect(csrf!.sameSite).toBe("Lax");
  expect(csrf!.path).toBe("/");

  // Every script Next emitted carries this response's nonce.
  const nonce = /'nonce-([^']+)'/.exec(h["content-security-policy"]!)![1];
  const scriptNonces = await page.locator("script").evaluateAll((els) => els.map((e) => (e as HTMLScriptElement).nonce));
  for (const n of scriptNonces) expect(n).toBe(nonce);
  expect(violations).toEqual([]);
});

test("signed out: console routes redirect to login", async ({ page }) => {
  await page.goto("/t/ten_123/runs");
  await expect(page).toHaveURL(/\/login\?next=%2Ft%2Ften_123%2Fruns$/);
});

test("login page has no accessibility violations", async ({ page }) => {
  await page.goto("/login");
  const results = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
  expect(results.violations.map((v) => `${v.id}: ${v.help}`)).toEqual([]);
});

test("health endpoint", async ({ request }) => {
  const res = await request.get("/healthz");
  expect(res.status()).toBe(200);
  expect(await res.json()).toEqual({ status: "ok" });
});
