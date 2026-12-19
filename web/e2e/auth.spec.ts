import AxeBuilder from "@axe-core/playwright";
import { expect, test } from "@playwright/test";
import { API_URL, PASSWORD, asClient, createTenant, emailLink, sessionToken, signIn, signUp, toConsole, uniq, verifiedUser } from "./helpers";

// Journeys need the full stack (API, Mailpit): `make dev`, then `make web-e2e-stack`.
test.skip(!process.env.WEB_URL, "auth journeys need the full stack: set WEB_URL (make web-e2e-stack)");

test.beforeEach(async ({ context }) => asClient(context));

test("sign up, verify, create a tenant, sign out", async ({ page, context, baseURL }) => {
  const email = await verifiedUser(page, baseURL!);
  const session = (await context.cookies()).find((c) => c.name === "__Host-nfx_session")!;
  expect(session.httpOnly).toBe(true);
  expect(session.secure).toBe(true);
  expect(session.sameSite).toBe("Lax");
  expect(session.value).toMatch(/^nfs_/);
  expect(await page.content()).not.toContain(session.value); // never in the page or its RSC payload

  await expect(page.getByText(`Signed in as ${email}`)).toBeVisible();
  const tid = await createTenant(page, "Acme E2E");
  await expect(page.getByRole("navigation", { name: "Workspace" })).toBeVisible();
  await page.getByRole("link", { name: "Home" }).click();
  await expect(page).toHaveURL(new RegExp(`/t/${tid}$`));

  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page).toHaveURL(/\/login$/);
  expect((await context.cookies()).some((c) => c.name === "__Host-nfx_session")).toBe(false);
  await page.goto(`/t/${tid}`);
  await expect(page).toHaveURL(/\/login\?next=/);
  // The old token no longer works at the API: logout revoked it.
  const res = await page.request.get(`${API_URL}/v1/me`, { headers: { Authorization: `Bearer ${session.value}` } });
  expect(res.status()).toBe(401);
});

test("wrong password is an error, not a redirect; next= stays on this site", async ({ page }) => {
  const email = uniq();
  await signUp(page, email);
  await page.goto("/login?next=//evil.test/x");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill("not-the-password-123");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("alert").filter({ hasText: "incorrect" })).toBeVisible();
  await page.getByLabel("Password").fill(PASSWORD);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Your workspaces" })).toBeVisible();
  await expect(page).toHaveURL(/^http:\/\/localhost:3000\/$/); // "//evil.test" was ignored
});

test("a tampered CSRF token is refused", async ({ page }) => {
  await page.goto("/login");
  // The sign-in form's token (OAuth buttons are forms with their own).
  await page.locator("form").filter({ has: page.getByRole("button", { name: "Sign in" }) }).locator('input[name="csrf_token"]').evaluate((el) => ((el as HTMLInputElement).value = "tampered"));
  await page.getByLabel("Email").fill(uniq());
  await page.getByLabel("Password").fill(PASSWORD);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("alert").filter({ hasText: "This form expired" })).toBeVisible();
});

test("password reset signs out other sessions", async ({ page, browser, baseURL }) => {
  const email = await verifiedUser(page, baseURL!);
  const other = await browser.newContext({ baseURL });
  await asClient(other);
  const otherPage = await other.newPage();
  await signIn(otherPage, email);

  await page.goto("/forgot-password");
  await page.getByLabel("Email").fill(email);
  await page.getByRole("button", { name: "Send reset link" }).click();
  await expect(page.getByRole("status")).toContainText("If an account uses that address");
  const link = await emailLink(page.request, email, "/reset-password#token=");
  await page.goto(toConsole(link, baseURL!));
  await expect(page).toHaveURL(/\/reset-password$/); // the token left the address bar
  const newPassword = PASSWORD + "-2";
  await page.getByLabel("New password").fill(newPassword);
  await page.getByRole("button", { name: "Change password" }).click();
  await expect(page.getByRole("status")).toContainText("Your password is changed");

  await otherPage.goto("/");
  await expect(otherPage).toHaveURL(/\/login\?expired=1$/);
  await signIn(page, email, newPassword);
  await other.close();
});

test("sessions: see the browser, sign another one out", async ({ page, browser, baseURL }) => {
  const email = await verifiedUser(page, baseURL!);
  const other = await browser.newContext({ baseURL, userAgent: "E2E-Other-Browser/1.0" });
  await asClient(other);
  const otherPage = await other.newPage();
  await signIn(otherPage, email);

  await page.goto("/account");
  // The API recorded the browsers' own user agents (forwarded by the console).
  const row = page.getByRole("listitem").filter({ hasText: "E2E-Other-Browser/1.0" });
  await expect(row).toBeVisible();
  await expect(page.getByText("(this browser)")).toBeVisible();
  await row.getByRole("button", { name: "Sign out" }).click();
  await expect(row).toHaveCount(0); // the list re-renders without it
  await otherPage.goto("/");
  await expect(otherPage).toHaveURL(/\/login\?expired=1$/);
  await other.close();
});

test("invitation: the invitee signs up and joins", async ({ page, context, browser, baseURL }) => {
  await verifiedUser(page, baseURL!);
  const tid = await createTenant(page, "Invite Co");
  const invitee = uniq("inv");
  const res = await page.request.post(`${API_URL}/v1/admin/tenants/${tid}/invitations`, {
    headers: { Authorization: `Bearer ${await sessionToken(context)}` },
    data: { email: invitee, role: "developer" },
  });
  expect(res.status()).toBe(201);

  const b = await browser.newContext({ baseURL });
  await asClient(b);
  const p = await b.newPage();
  const link = await emailLink(p.request, invitee, "/invitations/accept#token=");
  await p.goto(toConsole(link, baseURL!));
  await expect(p.getByRole("link", { name: "Sign in" })).toBeVisible(); // signed out: sign in or sign up first
  await signUp(p, invitee);
  await signIn(p, invitee);
  await p.goto("/invitations/accept"); // the token waited in this tab
  await p.getByRole("button", { name: "Accept invitation" }).click();
  await expect(p.getByRole("link", { name: "Invite Co" })).toBeVisible();
  await expect(p.getByText("developer")).toBeVisible();
  await b.close();
});

test("another tenant's pages are not found, and never listed", async ({ page, browser, baseURL }) => {
  await verifiedUser(page, baseURL!);
  const tid = await createTenant(page, "Private Co");
  const b = await browser.newContext({ baseURL });
  await asClient(b);
  const p = await b.newPage();
  await verifiedUser(p, baseURL!);
  await expect(p.getByRole("link", { name: "Private Co" })).toHaveCount(0);
  const res = await p.goto(`/t/${tid}`);
  expect(res?.status()).toBe(404);
  await expect(p.getByRole("heading", { name: "Not found" })).toBeVisible();
  await expect(p.getByText("Private Co")).toHaveCount(0);
  // The owner just rendered that page; the other user's RSC request (what
  // client navigation fetches) must not be served from any cache either.
  await page.goto(`/t/${tid}`);
  const rsc = await p.request.get(`/t/${tid}`, { headers: { RSC: "1" } });
  // Next streams a not-found to client navigation as a 200 carrying the 404
  // fallback; what matters is that it holds nothing of the tenant.
  expect(rsc.headers()["cache-control"]).toContain("no-store");
  const body = await rsc.text();
  expect(body).toContain("NEXT_HTTP_ERROR_FALLBACK;404");
  expect(body).not.toContain("Private Co");
  await b.close();
});

test("signed-in and signed-out pages have no accessibility violations", async ({ page, baseURL }) => {
  const axe = async (path: string) => {
    await page.goto(path);
    const r = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
    expect(r.violations.map((v) => `${path} ${v.id}: ${v.help}`)).toEqual([]);
  };
  for (const p of ["/signup", "/forgot-password", "/reset-password", "/verify-email"]) await axe(p);
  await verifiedUser(page, baseURL!);
  await axe("/");
  await axe("/account");
  await axe("/tenants/new");
  const tid = await createTenant(page, "Axe Co");
  await axe(`/t/${tid}`);
});

test("per-IP limits see each browser, not the console", async ({ page, browser, baseURL }) => {
  // Credential endpoints allow 10 per minute per client IP. One browser
  // exhausts its bucket; another (a different forwarded address) is unaffected.
  await page.goto("/forgot-password");
  let limited = false;
  for (let i = 0; i < 12 && !limited; i++) {
    await page.goto("/forgot-password");
    await page.getByLabel("Email").fill(uniq("rl"));
    await page.getByRole("button", { name: "Send reset link" }).click();
    const alert = page.getByRole("alert").filter({ hasText: "Too many requests" });
    const ok = page.getByRole("status").filter({ hasText: "If an account uses that address" });
    await expect(alert.or(ok)).toBeVisible();
    limited = await alert.isVisible();
  }
  expect(limited, "the 11th request from one browser is limited").toBe(true);

  const other = await browser.newContext({ baseURL });
  await asClient(other);
  const p = await other.newPage();
  await p.goto("/forgot-password");
  await p.getByLabel("Email").fill(uniq("rl"));
  await p.getByRole("button", { name: "Send reset link" }).click();
  await expect(p.getByRole("status")).toContainText("If an account uses that address");
  await other.close();
});
