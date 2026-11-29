import { execFileSync } from "node:child_process";
import { expect, type APIRequestContext, type BrowserContext, type Page } from "@playwright/test";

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
  await expect(page.getByRole("heading", { name: "Your tenants" })).toBeVisible();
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
  await page.getByRole("button", { name: "Create tenant" }).click();
  await expect(page.getByRole("heading", { name })).toBeVisible();
  return new URL(page.url()).pathname.split("/")[2]!;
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
