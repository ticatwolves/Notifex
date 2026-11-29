import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { API_URL, asClient, createTenant, emailLink, sessionToken, signIn, signUp, toConsole, uniq, verifiedUser } from "./helpers";

test.skip(!process.env.WEB_URL, "run journeys need the full stack: set WEB_URL (make web-e2e-stack)");
test.beforeEach(async ({ context }) => asClient(context));

const section = (page: Page, name: string) => page.locator("section").filter({ has: page.getByRole("heading", { name, exact: true }) });

// setup builds tenant → app (prod) → active "order_shipped" workflow with an
// email template, through the API with the console session, and returns an
// API key for triggers.
async function setup(page: Page, baseURL: string) {
  await verifiedUser(page, baseURL);
  const tid = await createTenant(page, "Runs Co");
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

test("runs explorer, run detail, timeline and replay against real dispatch", async ({ page, baseURL }) => {
  test.setTimeout(150_000); // the run-status finalizer runs every minute
  const { base, trigger } = await setup(page, baseURL!);
  const email = uniq("rcpt");
  const run = await trigger({ payload: { id: "A-1" }, recipients: [{ id: "good", email }, { id: "noemail" }] });

  await page.goto(`${base}/runs`);
  await expect(page.getByRole("link", { name: run.run_id })).toBeVisible();
  await page.getByLabel("Workflow").selectOption("order_shipped");
  await page.getByRole("button", { name: "Filter" }).click();
  await expect(page.getByRole("link", { name: run.run_id })).toBeVisible();
  await page.getByLabel("Status").selectOption("canceled");
  await page.getByRole("button", { name: "Filter" }).click();
  await expect(page.getByText("No runs match.")).toBeVisible();

  await page.goto(`${base}/runs/${run.run_id}`);
  await expect(page.getByText("Updating every 5 seconds")).toBeVisible(); // unsettled: polling
  const failedRow = page.getByRole("listitem").filter({ hasText: "recipient noemail" });
  await expect(failedRow.getByText("recipient_missing")).toBeVisible();
  // The good one is dispatched (mock vendor) while the page refreshes itself.
  await expect(page.getByRole("listitem").filter({ hasText: "recipient good" }).getByText(/^(sent|delivered)$/i)).toBeVisible({ timeout: 20_000 });

  // The failed notification's timeline: masked recipient, the error, no payload.
  await failedRow.getByRole("link").click();
  await expect(page.getByText("recipient_missing").first()).toBeVisible();
  await expect(page.getByText(/rejected/).first()).toBeVisible();
  const goodID = run.notifications.find((n: { recipient_ref: string }) => n.recipient_ref === "good").id;
  await page.goto(`${base}/notifications/${goodID}`);
  await expect(page.getByText(/\*\*\*/).first()).toBeVisible();
  expect(await page.content()).not.toContain(email); // the raw address never appears
  expect(await page.content()).not.toContain("A-1"); // nor the payload
  await expect(page.getByRole("button", { name: "Replay" })).toHaveCount(0); // a sent notification isn't replayable

  // Replay the failed one from the console: a new notification linked to it.
  const failedID = run.notifications.find((n: { recipient_ref: string }) => n.recipient_ref === "noemail").id;
  await page.goto(`${base}/notifications/${failedID}`);
  await section(page, "Replay").getByRole("button", { name: "Replay" }).click();
  await expect(page.getByRole("link", { name: failedID })).toBeVisible(); // "Replay of"
  expect(new URL(page.url()).pathname).not.toContain(failedID);

  // The finalizer settles the run; the page stops polling.
  await page.goto(`${base}/runs/${run.run_id}`);
  await expect(page.getByText(/partially failed/i).first()).toBeVisible({ timeout: 100_000 });
  await expect(page.getByText("Updating every 5 seconds")).toHaveCount(0);
});

test("cancel a scheduled run from the console", async ({ page, baseURL }) => {
  const { base, trigger } = await setup(page, baseURL!);
  const at = new Date(Date.now() + 3600_000).toISOString();
  const run = await trigger({ payload: { id: "S-1" }, schedule_at: at, recipients: [{ email: uniq("sched") }, { email: uniq("sched") }] });
  await page.goto(`${base}/runs/${run.run_id}`);
  await expect(page.getByText(/Scheduled for/)).toBeVisible();
  await section(page, "Cancel").getByRole("button", { name: "Cancel run" }).click();
  // Canceling settles the run: the page re-renders with the outcome.
  await expect(page.getByRole("heading", { name: "Cancel" })).toHaveCount(0);
  await expect(page.getByText(/2: 0 delivered, 0 sent, 0 failed, 0 pending, 2 canceled/)).toBeVisible();
  await expect(page.getByText("canceled").first()).toBeVisible();
});

test("viewers see runs but can't cancel or replay", async ({ page, browser, baseURL }) => {
  const { tid, base, trigger } = await setup(page, baseURL!);
  const run = await trigger({ payload: { id: "V-1" }, schedule_at: new Date(Date.now() + 3600_000).toISOString(), recipients: [{ id: "x" }] });
  const viewer = uniq("viewer");
  const inv = await page.request.post(`${API_URL}/v1/admin/tenants/${tid}/invitations`, {
    headers: { Authorization: `Bearer ${await sessionToken(page.context())}` }, data: { email: viewer, role: "viewer" },
  });
  expect(inv.status()).toBe(201);
  const b = await browser.newContext({ baseURL });
  await asClient(b);
  const p = await b.newPage();
  const link = await emailLink(p.request, viewer, "/invitations/accept#token=");
  await signUp(p, viewer);
  await p.goto(toConsole(link, baseURL!));
  await signIn(p, viewer);
  await p.goto("/invitations/accept");
  await p.getByRole("button", { name: "Accept invitation" }).click();
  await expect(p.getByRole("link", { name: "Runs Co" })).toBeVisible(); // the accept has landed
  await p.goto(`${base}/runs/${run.run_id}`);
  await expect(p.getByRole("heading", { name: `Run ${run.run_id}` })).toBeVisible();
  await expect(p.getByRole("button", { name: "Cancel run" })).toHaveCount(0);
  await p.goto(`${base}/notifications/${run.notifications[0].id}`);
  await expect(p.getByRole("button", { name: "Replay" })).toHaveCount(0);
  await b.close();
});

test("run pages have no accessibility violations", async ({ page, baseURL }) => {
  const { base, trigger } = await setup(page, baseURL!);
  const run = await trigger({ payload: { id: "X-1" }, recipients: [{ id: "r", email: uniq("axe") }, { id: "none" }] });
  for (const path of [`${base}/runs`, `${base}/runs/${run.run_id}`, `${base}/notifications/${run.notifications[1].id}`]) {
    await page.goto(path);
    const r = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
    expect(r.violations.map((v) => `${path} ${v.id}: ${v.help}`)).toEqual([]);
  }
});
