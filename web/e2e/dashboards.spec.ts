import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { asClient, shopApp, uniq } from "./helpers";

test.skip(!process.env.WEB_URL, "dashboard journeys need the full stack: set WEB_URL (make web-e2e-stack)");
test.beforeEach(async ({ context }) => asClient(context));

async function axe(page: Page) {
  const r = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
  expect(r.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(" ")).join(", ")}`)).toEqual([]);
}

const stat = (page: Page, label: string) => page.getByRole("region", { name: "Totals for the window" }).locator("div").filter({ has: page.getByText(label, { exact: true }) }).locator("p").nth(1);

test("empty dashboards, alert rule validation and CRUD", async ({ page, baseURL }) => {
  const { tid, base } = await shopApp(page, baseURL!, "Dash Co");

  await page.goto(`${base}/metrics`);
  await expect(page.getByText("No traffic in this window.")).toBeVisible();
  await expect(stat(page, "Accepted")).toHaveText("0");
  await axe(page);

  await page.goto(`${base}/failures`);
  await expect(page.getByText("No failures in this window.")).toBeVisible();
  await axe(page);

  // Owners see usage, with today's platform SMS against the limit.
  await page.getByRole("navigation", { name: "Tenant" }).getByRole("link", { name: "Usage" }).click();
  await expect(page).toHaveURL(`/t/${tid}/usage`);
  await expect(page.getByText("Platform SMS left today")).toBeVisible();
  await axe(page);

  await page.goto(`${base}/alerts`);
  await expect(page.getByText("No alert rules yet.")).toBeVisible();
  const create = page.locator("section").filter({ has: page.getByRole("heading", { name: "New alert rule" }) });
  await create.getByLabel("Name").fill("Too many failures");
  await create.getByLabel(/^Threshold/).fill("0");
  await create.getByLabel("Notify with workflow").selectOption("order_shipped");
  await create.getByRole("button", { name: "Create rule" }).click();
  await expect(create.getByRole("alert")).toContainText("percent above 0");
  // The unit follows the metric.
  await create.getByLabel("Metric").selectOption("latency_p95");
  await expect(create.getByLabel("Threshold (ms)")).toBeVisible();
  await create.getByLabel("Metric").selectOption("failure_rate");
  await create.getByLabel(/^Threshold/).fill("25");
  await create.getByRole("button", { name: "Create rule" }).click();
  const rule = page.getByRole("list", { name: "Alert rules" }).getByRole("listitem").filter({ hasText: "Too many failures" });
  await expect(rule.getByText("Failure rate at or above 25% over 60 min")).toBeVisible();
  await expect(rule.getByText("ok", { exact: true })).toBeVisible();
  await axe(page);

  await rule.getByText("Edit or delete").click();
  await rule.getByLabel(/^Threshold/).fill("30");
  await rule.getByLabel("Only channel").selectOption("email");
  await rule.getByRole("button", { name: "Save rule" }).click();
  await expect(rule.getByText("Failure rate at or above 30% over 60 min · email")).toBeVisible();

  const del = rule.getByRole("button", { name: "Delete rule" });
  if (!(await del.isVisible())) await rule.getByText("Edit or delete").click();
  await expect(del).toBeDisabled();
  await rule.getByLabel("Type Too many failures to delete this rule").fill("Too many failures");
  await del.click();
  await expect(page.getByText("No alert rules yet.")).toBeVisible();
});

test("metrics, failure drill-down and a firing alert from real traffic", async ({ page, baseURL }) => {
  test.setTimeout(480_000); // rollups and alert evaluation run every 5 minutes
  const { base, trigger } = await shopApp(page, baseURL!, "Traffic Co");

  // A rule that the traffic below breaches (half the notifications fail).
  await page.goto(`${base}/alerts`);
  const create = page.locator("section").filter({ has: page.getByRole("heading", { name: "New alert rule" }) });
  await create.getByLabel("Name").fill("Half failing");
  await create.getByLabel(/^Threshold/).fill("20");
  await create.getByLabel("Window (minutes)").fill("15");
  await create.getByLabel("Notify with workflow").selectOption("order_shipped");
  await create.getByRole("button", { name: "Create rule" }).click();
  await expect(page.getByText("Failure rate at or above 20% over 15 min")).toBeVisible();

  // Each run: one recipient with an address, one without (recipient_missing at accept).
  for (let i = 0; i < 3; i++) await trigger({ payload: { id: `M-${i}` }, recipients: [{ id: `ok${i}`, email: `${uniq("rcpt")}@example.test` }, { id: `none${i}` }] });

  await page.goto(`${base}/metrics`);
  await expect(async () => {
    await page.reload();
    expect(Number((await stat(page, "Accepted").textContent())?.replace(/,/g, ""))).toBeGreaterThanOrEqual(6);
  }).toPass({ timeout: 400_000, intervals: [10_000] });
  await expect(stat(page, "Failed")).toHaveText("3");
  await expect(stat(page, "Failure rate")).toHaveText("50%");
  const chart = page.getByRole("img", { name: /Accepted, per hour/ });
  await expect(chart).toBeVisible();
  // Keyboard reads the chart: the tooltip announces the focused bucket.
  await chart.focus();
  await page.keyboard.press("ArrowLeft");
  await expect(page.getByRole("status").filter({ hasText: "Accepted" })).toContainText("6");
  await page.getByText("Table view").click();
  await expect(page.getByRole("table", { name: "Accepted per hour" }).getByRole("cell", { name: "6", exact: true })).toBeVisible();
  await axe(page);

  // Split by channel and switch the measure: one axis, one series per group.
  await page.getByLabel("Measure").selectOption("failure_rate");
  await page.getByLabel("Split by").selectOption("channel");
  await page.getByRole("button", { name: "Apply" }).click();
  await expect(page.getByRole("img", { name: /Failure rate .* by channel, per hour/ })).toBeVisible();
  await expect(page).toHaveURL(/measure=failure_rate/);

  // Failures: the code, then the failing notifications, then one's detail.
  await page.getByRole("navigation", { name: "Application" }).getByRole("link", { name: "Failures" }).click();
  await page.getByRole("link", { name: /recipient_missing/ }).click();
  await expect(page.getByRole("heading", { name: "Failed with recipient_missing" })).toBeVisible();
  const rows = page.getByRole("table", { name: "Failed notifications, newest first" }).getByRole("row");
  // The three from the traffic; the alert's own run can add one more (its
  // address-less recipient fails the email action the same way).
  for (const ref of ["none0", "none1", "none2"]) await expect(rows.filter({ hasText: ref })).toHaveCount(1);
  await axe(page);
  await rows.nth(1).getByRole("link").click();
  await expect(page).toHaveURL(/\/notifications\/ntf_/);

  // The evaluator ran in the same tick as the rollup (or will within 5 min).
  await page.goto(`${base}/alerts`);
  const rule = page.getByRole("listitem").filter({ hasText: "Half failing" });
  await expect(async () => {
    await page.reload();
    await expect(rule.getByText("firing", { exact: true })).toBeVisible({ timeout: 1000 });
  }).toPass({ timeout: 330_000, intervals: [10_000] });
  await expect(rule.getByText(/last value 50%/)).toBeVisible();
  // Firing triggered the rule's workflow with source "alert".
  await page.goto(`${base}/runs`);
  await expect(page.getByRole("cell", { name: "alert", exact: true }).first()).toBeVisible();
});
