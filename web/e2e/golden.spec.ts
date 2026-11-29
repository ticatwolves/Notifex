import { expect, test, type Page } from "@playwright/test";
import { API_URL, asClient, createTenant, uniq, verifiedUser } from "./helpers";

// The golden path (ADR-017 slice 10), all in the console except the trigger,
// which is a backend's call by design: sign up, verify, create a tenant, an
// application, a prod environment and an API key, build and activate a
// workflow with an email template, trigger it, then follow the run to
// delivery and see the trail in the audit log.

test.skip(!process.env.WEB_URL, "the golden path needs the full stack: set WEB_URL (make web-e2e-stack)");
test.beforeEach(async ({ context }) => asClient(context));

const section = (page: Page, name: string) => page.locator("section").filter({ has: page.getByRole("heading", { name, exact: true }) });

test("sign up to a delivered notification, in the console", async ({ page, baseURL }) => {
  test.setTimeout(120_000);
  await verifiedUser(page, baseURL!);
  const tid = await createTenant(page, "Golden Co");

  // Application, prod environment, API key (shown once).
  await page.getByRole("navigation", { name: "Tenant" }).getByRole("link", { name: "Applications" }).click();
  await page.getByLabel("Name").fill("Storefront");
  await page.getByLabel("Key", { exact: true }).fill("storefront");
  await page.getByRole("button", { name: "Create application" }).click();
  await expect(page.getByRole("heading", { name: "Storefront", level: 1 })).toBeVisible();
  const appURL = new URL(page.url()).pathname;
  const envs = section(page, "Environments");
  await envs.getByLabel("Environment").selectOption("prod");
  await envs.getByRole("button", { name: "Add environment" }).click();
  await expect(envs.getByText("prod", { exact: true })).toBeVisible();
  const keys = section(page, "API keys");
  await keys.getByLabel("Name").fill("checkout");
  await keys.getByRole("button", { name: "Create key" }).click();
  const key = (await keys.getByLabel("Secret value", { exact: true }).textContent())!;
  expect(key).toMatch(/^nfx_/);

  // Workflow with an email action and template, activated.
  await page.getByRole("navigation", { name: "Application" }).getByRole("link", { name: "Workflows" }).click();
  await page.getByLabel("Key", { exact: true }).fill("receipt");
  await page.getByLabel("Name").fill("Receipt");
  await page.getByRole("button", { name: "Create workflow" }).click();
  await expect(page.getByRole("heading", { name: "Receipt", level: 1 })).toBeVisible();
  const wfURL = new URL(page.url()).pathname;
  const channels = section(page, "Channels");
  await channels.getByLabel("Channel").selectOption("email");
  await channels.getByRole("button", { name: "Add channel" }).click();
  const row = channels.getByRole("listitem").filter({ hasText: "email" });
  await row.getByLabel("New locale for email").fill("en");
  await row.getByRole("button", { name: "Edit template" }).click();
  await page.getByLabel("Subject").fill("Your receipt for {{payload.order}}");
  await page.getByLabel("Plain-text body").fill("Thanks! Order {{payload.order}} is paid.");
  await page.getByRole("button", { name: "Save template" }).click();
  await expect(page.getByText("Template saved.")).toBeVisible();
  await page.goto(wfURL);
  await section(page, "Status").getByRole("button", { name: "Activate" }).click();
  await expect(page.getByRole("heading", { name: "Receipt" }).locator("..").getByText(/active/)).toBeVisible();

  // The backend triggers it with the key from the console.
  const email = `${uniq("buyer")}@example.test`;
  const res = await page.request.post(`${API_URL}/v1/trigger`, {
    headers: { Authorization: `Bearer ${key}` }, data: { workflow: "receipt", payload: { order: "G-42" }, recipients: [{ id: "buyer-1", email }] },
  });
  expect(res.status(), await res.text()).toBe(202);
  const { run_id: runID } = await res.json();

  // Runs explorer → run → delivered notification and its timeline.
  await page.goto(`${appURL}/runs`);
  await page.getByRole("link", { name: runID }).click();
  const n = page.getByRole("listitem").filter({ hasText: "recipient buyer-1" });
  await expect(n.getByText(/^(sent|delivered)$/i)).toBeVisible({ timeout: 30_000 });
  await n.getByRole("link").click();
  await expect(page.getByText(/\*\*\*/).first()).toBeVisible(); // masked recipient
  expect(await page.content()).not.toContain(email);
  expect(await page.content()).not.toContain("G-42");

  // The trail: every setup step was audited, attributed to this user.
  await page.goto(`/t/${tid}/audit`);
  for (const action of ["application.create", "environment.create", "api_key.create", "workflow.create", "action.create", "template.put", "workflow.update"]) {
    await expect(page.getByText(action, { exact: true }).first()).toBeVisible();
  }
});
