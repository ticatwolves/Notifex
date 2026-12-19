import { expect, test, type Page } from "@playwright/test";
import { API_URL, asClient, openAdvanced, shopApp, uniq } from "./helpers";

// ADR-018 in the console: a Terraform key reaches only notifications exposed to
// Terraform; exposing one is a toggle on the workflow page.

test.skip(!process.env.WEB_URL, "Terraform journeys need the full stack: set WEB_URL (make web-e2e-stack)");
test.beforeEach(async ({ context }) => asClient(context));

const section = (page: Page, name: string) => page.locator("section").filter({ has: page.getByRole("heading", { name, exact: true }) });

test("a Terraform key reaches only notifications exposed to Terraform", async ({ page, baseURL }) => {
  const { base } = await shopApp(page, baseURL!, "Terraform Co");

  // Create a Terraform key in the console (shown once).
  await page.goto(base);
  const keys = section(page, "API keys");
  await keys.getByLabel("Name").fill("infra");
  await keys.getByText("More key options").click();
  await keys.getByRole("radio", { name: /Terraform: only notifications exposed/ }).check();
  await keys.getByRole("button", { name: "Create key" }).click();
  const tfKey = (await keys.getByLabel("Secret value", { exact: true }).textContent())!;
  await expect(keys.getByRole("listitem").filter({ hasText: "infra" }).getByText(/Terraform ·/)).toBeVisible();

  const trigger = () => page.request.post(`${API_URL}/v1/trigger`, {
    headers: { Authorization: `Bearer ${tfKey}`, "Notifex-Client": "terraform/0.1.0" },
    data: { workflow: "order_shipped", payload: { id: "TF-1" }, recipients: [{ id: "ops", email: `${uniq("ops")}@example.test` }] },
  });
  const refused = await trigger();
  expect(refused.status()).toBe(403);
  expect((await refused.json()).error.code).toBe("workflow_not_exposed");

  // Expose the workflow; the page says what that means.
  await page.goto(`${base}/workflows`);
  await page.getByRole("link", { name: "Order shipped" }).first().click();
  await openAdvanced(page);
  const tf = section(page, "Terraform access");
  await expect(tf.getByText(/Not exposed: Terraform keys are refused/)).toBeVisible();
  const wfURL = new URL(page.url()).pathname;
  await tf.getByRole("button", { name: "Expose to Terraform" }).click();
  await expect(tf.getByText(/Exposed: Terraform keys of this app can read and trigger it/)).toBeVisible();

  const accepted = await trigger();
  expect(accepted.status(), await accepted.text()).toBe(202);
  const { run_id: runID } = await accepted.json();

  // The run is labelled with its source.
  await page.goto(`${base}/runs`);
  await expect(page.getByRole("row").filter({ has: page.getByRole("link", { name: runID }) }).getByText("terraform", { exact: true })).toBeVisible();

  // Taking exposure back refuses the key again.
  await page.goto(wfURL);
  await openAdvanced(page);
  await section(page, "Terraform access").getByRole("button", { name: "Stop exposing to Terraform" }).click();
  await expect(section(page, "Terraform access").getByText(/Not exposed/)).toBeVisible();
  expect((await trigger()).status()).toBe(403);
});
