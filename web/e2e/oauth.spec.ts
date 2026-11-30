import { execFileSync } from "node:child_process";
import { expect, test, type BrowserContext, type Page } from "@playwright/test";
import { asClient } from "./helpers";

// The console's half of the OAuth flow (ADR-017 slice 10): starting binds the
// API's state to this browser, and the callback refuses a state the browser
// didn't start before the API is asked to exchange anything. Compose enables
// GitHub with a placeholder client; the redirect to github.com is intercepted
// and answered locally, so nothing leaves the machine and no code exchange happens.
// The exchange itself is covered by the API's fake-IdP tests (oauth_test.go).

test.skip(!process.env.WEB_URL, "OAuth journeys need the full stack: set WEB_URL (make web-e2e-stack)");
test.beforeEach(async ({ context }) => {
  await asClient(context);
  await context.route(/^https:\/\/github\.com\//, (r) => r.fulfill({ status: 200, contentType: "text/plain", body: "intercepted" }));
});

const callbacks = () =>
  execFileSync("docker", ["compose", "logs", "api", "--no-log-prefix"], { cwd: "..", encoding: "utf8", maxBuffer: 256 * 1024 * 1024 })
    .split("\n").filter((l) => l.includes("route=/v1/auth/oauth/:provider/callback")).length;

// start clicks "GitHub" on the login page and returns the provider URL the
// browser was sent to (answered locally, never sent).
async function start(page: Page): Promise<URL> {
  await page.goto("/login");
  const req = page.waitForRequest(/^https:\/\/github\.com\/login\/oauth\/authorize/);
  await page.getByRole("button", { name: /GitHub/ }).click();
  const url = new URL((await req).url());
  await expect(page.getByText("intercepted")).toBeVisible();
  return url;
}

const oauthCookie = async (context: BrowserContext) => (await context.cookies()).find((c) => c.name === "__Host-nfx_oauth");

test("starting binds the state to this browser", async ({ page, context, baseURL }) => {
  const url = await start(page);
  expect(url.searchParams.get("client_id")).toBe("e2e-placeholder");
  expect(url.searchParams.get("redirect_uri")).toBe(`${baseURL}/oauth/callback/github`);
  expect(url.searchParams.get("code_challenge_method")).toBe("S256");
  expect(url.searchParams.get("code_challenge")).toMatch(/^[A-Za-z0-9_-]{43}$/);
  const state = url.searchParams.get("state")!;
  expect(state.length).toBeGreaterThanOrEqual(32);
  const c = await oauthCookie(context);
  expect(c?.value).toBe(state);
  expect(c).toMatchObject({ httpOnly: true, secure: true, sameSite: "Lax", path: "/" });
  expect(c!.expires - Date.now() / 1000).toBeLessThanOrEqual(600);
  // Each start issues a fresh state.
  expect((await start(page)).searchParams.get("state")).not.toBe(state);
});

test("a callback this browser didn't start never reaches the API", async ({ page, browser, baseURL }) => {
  const state = (await start(page)).searchParams.get("state")!;
  const before = callbacks();

  // Login CSRF: the attacker's link carries a valid state, but the victim's
  // browser has no matching cookie.
  const victim = await browser.newContext({ baseURL });
  await asClient(victim);
  const v = await victim.newPage();
  await v.goto(`/oauth/callback/github?code=attacker-code&state=${state}`);
  await expect(v).toHaveURL(/\/login\?oauth_error=state_mismatch$/);
  await expect(v.getByText("That sign-in didn't start in this browser")).toBeVisible();
  expect((await victim.cookies()).find((c) => c.name === "__Host-nfx_session")).toBeUndefined();
  await victim.close();

  // This browser, but a different state, or no code.
  await page.goto(`/oauth/callback/github?code=x&state=${state}x`);
  await expect(page).toHaveURL(/oauth_error=state_mismatch/);
  expect(await oauthCookie(page.context())).toBeUndefined(); // any callback clears the binding
  await start(page);
  await page.goto(`/oauth/callback/github?state=${state}`);
  await expect(page).toHaveURL(/oauth_error=state_mismatch/);

  // Declined at the provider; a provider that isn't enabled.
  await page.goto("/oauth/callback/github?error=access_denied");
  await expect(page.getByText("Sign-in was cancelled at the provider.")).toBeVisible();
  await page.goto("/oauth/callback/google?code=x&state=y");
  await expect(page.getByText("That sign-in provider isn't enabled.")).toBeVisible();

  expect(callbacks()).toBe(before);
});
