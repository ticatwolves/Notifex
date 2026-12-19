import { execFileSync } from "node:child_process";
import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { API_URL, asClient, createTenant, uniq, verifiedUser } from "./helpers";

// The golden path (ADR-017 slice 10), all in the console except the trigger,
// which is a backend's call by design: sign up, verify, create a
// workspace, follow the three-step guide to a first notification, run the
// example request it shows, then follow the request to delivery and see the
// trail in the audit log.

test.skip(!process.env.WEB_URL, "the golden path needs the full stack: set WEB_URL (make web-e2e-stack)");
test.beforeEach(async ({ context }) => asClient(context));

const section = (page: Page, name: string) => page.locator("section").filter({ has: page.getByRole("heading", { name, exact: true }) });

test("sign up to a delivered notification, in the console", async ({ page, baseURL }) => {
  test.setTimeout(120_000);
  await verifiedUser(page, baseURL!);
  const tid = await createTenant(page, "Golden Co");

  // Step 1: the app (with a dev environment), the notification, its channel.
  const guide = section(page, "Send your first notification");
  await expect(guide.getByText("0 of 3 done")).toBeVisible();
  await guide.getByLabel("Your app's name").fill("Storefront");
  await guide.getByLabel("What is this notification?").fill("Payment receipt");
  await guide.getByRole("button", { name: "Continue" }).click();
  await expect(guide.getByText("1 of 3 done")).toBeVisible();

  // Step 2: write the message, come back, turn it on.
  await guide.getByRole("link", { name: "Write the message" }).click();
  await page.getByLabel("Subject").fill("Your receipt for {{payload.order}}");
  await page.getByLabel("Plain-text body").fill("Thanks! Order {{payload.order}} is paid.");
  await page.getByRole("button", { name: "Save message" }).click();
  await expect(page.getByText("Message saved.")).toBeVisible();
  await page.getByRole("link", { name: "Continue setup" }).click();
  await guide.getByRole("button", { name: "Turn it on" }).click();
  await expect(guide.getByText("2 of 3 done")).toBeVisible();

  // Step 3: an API key (shown once), then the example itself, run as shown.
  await guide.getByRole("button", { name: "Create API key" }).click();
  const key = (await guide.getByLabel("Secret value", { exact: true }).textContent())!;
  expect(key).toMatch(/^nfx_/);
  await expect(guide.getByText("Waiting for your first request.")).toBeVisible();
  const axe = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
  expect(axe.violations.map((v) => `guide ${v.id}: ${v.help}`)).toEqual([]);
  const example = (await guide.getByLabel("curl example").textContent())!;
  expect(example).toContain(`${API_URL}/v1/trigger`);
  expect(example).toContain('"order": "example"'); // the value the message uses
  expect(example).not.toContain(key);
  const email = uniq("buyer");
  const out = execFileSync("sh", ["-c", example.replace("you@example.com", email).replace("user_42", "buyer-1").replace('"example"', '"G-42"')],
    { encoding: "utf8", env: { ...process.env, NOTIFEX_API_KEY: key } });
  const { run_id: runID } = JSON.parse(out);
  expect(runID, out).toBeTruthy();

  // The guide notices by itself, and finishes.
  await expect(page.getByRole("heading", { name: "Your first notification went out" })).toBeVisible({ timeout: 40_000 });
  await expect(page.getByText("3 of 3 done")).toBeVisible();
  await page.getByRole("link", { name: "See the details" }).click();
  await expect(page.getByRole("heading", { name: `Request ${runID}` })).toBeVisible();
  const appURL = new URL(page.url()).pathname.split("/runs")[0]!;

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
