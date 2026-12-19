import { execFileSync } from "node:child_process";
import { expect, type APIRequestContext, type Browser, type BrowserContext, type Page } from "@playwright/test";

// Journeys run against the full local stack (make dev): the console on
// WEB_URL, the API on API_URL, and Mailpit catching every email.
export const API_URL = process.env.API_URL ?? "http://localhost:8080";
export const MAILPIT_URL = process.env.MAILPIT_URL ?? "http://localhost:8025";
export const PASSWORD = "correct-horse-battery-" + "staple";

let n = 0;
// uniq is a fresh email address per call.
export function uniq(prefix = "u"): string {
  return `${prefix}-${Date.now().toString(36)}-${(n++).toString(36)}-${Math.random().toString(36).slice(2, 8)}@e2e.notifex.test`;
}

// asClient gives a browser context its own forwarded address from a
// documentation range, so the API's per-IP limits treat each test as a
// different user (and the test proves forwarding reaches the API).
export async function asClient(context: BrowserContext): Promise<void> {
  const ip = `198.51.100.${1 + Math.floor(Math.random() * 250)}`;
  await context.setExtraHTTPHeaders({ "X-Forwarded-For": ip });
}

// emailLink waits for the newest email to `to` and returns the first console link in it.
export async function emailLink(request: APIRequestContext, to: string, path: string): Promise<string> {
  let link = "";
  await expect
    .poll(async () => {
      const res = await request.get(`${MAILPIT_URL}/api/v1/search?query=${encodeURIComponent(`to:"${to}"`)}`);
      const list = (await res.json()) as { messages?: { ID: string }[] };
      for (const m of list.messages ?? []) {
        const msg = (await (await request.get(`${MAILPIT_URL}/api/v1/message/${m.ID}`)).json()) as { Text: string };
        const found = msg.Text.match(new RegExp(`https?://[^\\s]+${path.replace(/[/]/g, "\\/")}[^\\s]*`));
        if (found) {
          link = found[0];
          return true;
        }
      }
      return false;
    }, { timeout: 15_000, message: `email to ${to} with ${path}` })
    .toBe(true);
  return link;
}

// toConsole rewrites an emailed link onto the console under test.
export function toConsole(link: string, baseURL: string): string {
  const u = new URL(link);
  return new URL(u.pathname + u.search + u.hash, baseURL).toString();
}

export async function signUp(page: Page, email: string, name = "E2E User"): Promise<void> {
  await page.goto("/signup");
  await page.getByLabel("Name").fill(name);
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill(PASSWORD);
  await page.getByRole("button", { name: "Create account" }).click();
  await expect(page.getByRole("status")).toContainText("Check your email");
}

export async function signIn(page: Page, email: string, password = PASSWORD): Promise<void> {
  await page.goto("/login");
  await page.getByLabel("Email").fill(email);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Your workspaces" })).toBeVisible();
}

// verified signs up, verifies the email and signs in.
export async function verifiedUser(page: Page, baseURL: string, email = uniq()): Promise<string> {
  await signUp(page, email);
  const link = await emailLink(page.request, email, "/verify-email#token=");
  await page.goto(toConsole(link, baseURL));
  await page.getByRole("button", { name: "Verify my email" }).click();
  await expect(page.getByRole("status")).toContainText("Your email is verified");
  await signIn(page, email);
  return email;
}

export async function createTenant(page: Page, name: string): Promise<string> {
  await page.goto("/tenants/new");
  await page.getByLabel("Name").fill(name);
  await page.getByLabel("Slug").fill(name.toLowerCase().replace(/[^a-z0-9]+/g, "-").slice(0, 40) + "-" + Math.random().toString(36).slice(2, 7));
  await page.getByRole("button", { name: "Create workspace" }).click();
  await expect(page.getByRole("heading", { name })).toBeVisible();
  return new URL(page.url()).pathname.split("/")[2]!;
}

// openAdvanced opens the page's Advanced options.
export async function openAdvanced(page: Page): Promise<void> {
  await page.locator("main details > summary").filter({ hasText: "Advanced" }).click();
}

// sessionToken reads the HttpOnly session cookie (tests only) to call the API directly.
export async function sessionToken(context: BrowserContext): Promise<string> {
  const c = (await context.cookies()).find((x) => x.name === "__Host-nfx_session");
  expect(c, "session cookie").toBeDefined();
  return c!.value;
}

// ageReauth makes this browser's session look authenticated an hour ago, so
// the API asks for the password again on sensitive actions (re-auth window
// is 10 minutes, ADR-011 §2). Test-only: runs SQL in the compose Postgres.
export function ageReauth(token: string): void {
  if (!/^nfs_[0-9A-Za-z]+$/.test(token)) throw new Error("unexpected token shape");
  const sql = `UPDATE sessions SET reauthenticated_at = now() - interval '1 hour' WHERE token_hash = sha256(convert_to('${token}', 'UTF8'))`;
  const out = execFileSync("docker", ["compose", "-f", "../docker-compose.yml", "exec", "-T", "postgres", "psql", "-U", "notifex", "-d", "notifex", "-tAc", sql], { encoding: "utf8" });
  if (!out.includes("UPDATE 1")) throw new Error(`session not aged: ${out}`);
}

// apiAs calls the API directly with an API key.
export async function whoami(request: APIRequestContext, key: string): Promise<number> {
  return (await request.get(`${API_URL}/v1/whoami`, { headers: { Authorization: `Bearer ${key}` } })).status();
}

// setup builds tenant → app (prod) → active "order_shipped" workflow with an
// email template, through the API with the console session, and returns an
// API key for triggers.
export async function shopApp(page: Page, baseURL: string, tenantName: string) {
  await verifiedUser(page, baseURL);
  const tid = await createTenant(page, tenantName);
  const auth = { Authorization: `Bearer ${await sessionToken(page.context())}` };
  const post = async (path: string, data: unknown) => {
    const r = await page.request.post(`${API_URL}${path}`, { headers: auth, data });
    expect(r.status(), `${path} ${await r.text()}`).toBeLessThan(300);
    return r.json();
  };
  const app = await post(`/v1/admin/tenants/${tid}/applications`, { name: "Shop", key: "shop" });
  const env = await post(`/v1/admin/tenants/${tid}/applications/${app.id}/environments`, { name: "prod" });
  const wf = await post(`/v1/admin/tenants/${tid}/applications/${app.id}/workflows`, { key: "order_shipped", name: "Order shipped" });
  const act = await post(`/v1/admin/tenants/${tid}/applications/${app.id}/workflows/${wf.id}/actions`, { channel: "email", enabled: true });
  const put = await page.request.put(`${API_URL}/v1/admin/tenants/${tid}/applications/${app.id}/workflows/${wf.id}/actions/${act.id}/templates/en`,
    { headers: auth, data: { subject: "Order {{payload.id}}", text: "Shipped {{payload.id}}" } });
  expect(put.status()).toBe(200);
  const patch = await page.request.patch(`${API_URL}/v1/admin/tenants/${tid}/applications/${app.id}/workflows/${wf.id}`, { headers: auth, data: { status: "active" } });
  expect(patch.status()).toBe(200);
  const key = (await post(`/v1/admin/tenants/${tid}/applications/${app.id}/api-keys`, { environment_id: env.id, name: "e2e" })).key as string;
  const trigger = async (body: Record<string, unknown>) => {
    const r = await page.request.post(`${API_URL}/v1/trigger`, { headers: { Authorization: `Bearer ${key}` }, data: { workflow: "order_shipped", ...body } });
    expect(r.status(), await r.text()).toBe(202);
    return r.json();
  };
  return { tid, appID: app.id as string, trigger, base: `/t/${tid}/apps/${app.id}` };
}

// joinAs invites a new user with role into the owner's tenant and returns a
// signed-in page for them in its own browser context (close it when done).
export async function joinAs(owner: Page, browser: Browser, baseURL: string, tid: string, tenantName: string, role: "viewer" | "developer" | "admin") {
  const email = uniq(role);
  const inv = await owner.request.post(`${API_URL}/v1/admin/tenants/${tid}/invitations`, {
    headers: { Authorization: `Bearer ${await sessionToken(owner.context())}` }, data: { email, role },
  });
  expect(inv.status()).toBe(201);
  const context = await browser.newContext({ baseURL });
  await asClient(context);
  const page = await context.newPage();
  const link = await emailLink(page.request, email, "/invitations/accept#token=");
  await signUp(page, email);
  await page.goto(toConsole(link, baseURL));
  await signIn(page, email);
  await page.goto("/invitations/accept");
  await page.getByRole("button", { name: "Accept invitation" }).click();
  await expect(page.getByRole("link", { name: tenantName })).toBeVisible(); // the accept has landed
  return { page, context };
}
