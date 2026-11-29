import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { API_URL, asClient, createTenant, sessionToken, verifiedUser } from "./helpers";

test.skip(!process.env.WEB_URL, "credential journeys need the full stack: set WEB_URL (make web-e2e-stack)");
test.beforeEach(async ({ context }) => asClient(context));

const section = (page: Page, name: string) => page.locator("section").filter({ has: page.getByRole("heading", { name, exact: true }) });
const rand = () => Math.random().toString(36).slice(2, 10);

async function tenantWithApp(page: Page, baseURL: string) {
  await verifiedUser(page, baseURL);
  const tid = await createTenant(page, "Creds Co");
  await page.goto(`/t/${tid}/apps`);
  await page.getByLabel("Name").fill("Shop");
  await page.getByLabel("Key", { exact: true }).fill("shop");
  await page.getByRole("button", { name: "Create application" }).click();
  await section(page, "Environments").getByRole("button", { name: "Add environment" }).click();
  await expect(section(page, "Environments").getByText("dev", { exact: true })).toBeVisible();
  return tid;
}

async function addSlack(page: Page, tid: string, name: string, url: string, scope: "tenant" | "environment" = "tenant") {
  await page.goto(`/t/${tid}/credentials/new`);
  await page.getByRole("link", { name: "Incoming webhook" }).click();
  await page.getByLabel("Name").fill(name);
  if (scope === "environment") await page.getByLabel("One environment").check();
  await page.getByLabel("Webhook URL").fill(url);
  await page.getByRole("button", { name: "Add credential" }).click();
  await expect(page.getByRole("heading", { name, level: 1 })).toBeVisible();
}

test("a BYO secret is write-only: shown nowhere but its hint", async ({ page, context, baseURL }) => {
  const tid = await tenantWithApp(page, baseURL!);
  const secret = `https://hooks.slack.com/services/T0${rand()}/B0${rand()}/${rand()}${rand()}`;
  await addSlack(page, tid, "Team Slack", secret);
  const hint = secret.slice(-4);
  await expect(page.getByText(`…${hint}`)).toBeVisible();
  const leak = async () => {
    expect(await page.content()).not.toContain(secret);
    expect(await page.content()).not.toContain(secret.slice(0, -4)); // no partial copy either
  };
  await leak();
  await page.reload();
  await leak();
  await page.goto(`/t/${tid}/credentials`);
  await expect(page.getByRole("cell", { name: `…${hint}` })).toBeVisible();
  await leak();
  await page.goto(`/t/${tid}/audit`);
  await leak();
  // The API agrees: metadata only.
  const res = await page.request.get(`${API_URL}/v1/admin/tenants/${tid}/channel-credentials`, { headers: { Authorization: `Bearer ${await sessionToken(context)}` } });
  expect(await res.text()).not.toContain(secret);

  // Rotate: the hint follows the new secret; the old one appears nowhere.
  await page.goto(`/t/${tid}/credentials`);
  await page.getByRole("link", { name: "Team Slack" }).click();
  const fresh = `https://hooks.slack.com/services/T1${rand()}/B1${rand()}/${rand()}${rand()}`;
  await section(page, "Rotate the secret").getByLabel("Webhook URL").fill(fresh);
  await section(page, "Rotate the secret").getByRole("button", { name: "Replace secret" }).click();
  await expect(page.getByText(`Secret replaced (now …${fresh.slice(-4)})`)).toBeVisible();
  await expect(section(page, "Rotate the secret").getByLabel("Webhook URL")).toHaveValue(""); // cleared after use
  expect(await page.content()).not.toContain(fresh);

  // Disable, enable, delete.
  await section(page, "Disable").getByRole("button", { name: "Disable" }).click();
  await expect(page.getByText(/^disabled/)).toBeVisible();
  await section(page, "Enable").getByRole("button", { name: "Enable" }).click();
  await expect(page.getByText(/^pending/)).toBeVisible();
  const danger = section(page, "Delete credential");
  await danger.getByLabel("Type Team Slack to confirm").fill("Team Slack");
  await danger.getByRole("button", { name: "Delete credential" }).click();
  await expect(page).toHaveURL(new RegExp(`/t/${tid}/credentials$`));
  await expect(page.getByText("No credentials yet.")).toBeVisible();
});

test("a generated webhook signing secret is shown once", async ({ page, baseURL }) => {
  const tid = await tenantWithApp(page, baseURL!);
  await page.goto(`/t/${tid}/credentials/new`);
  await page.getByRole("link", { name: "Signing" }).click();
  await page.getByLabel("Name").fill("Orders webhook");
  await page.getByLabel("URL", { exact: true }).fill("https://example.com/notifex");
  await page.getByRole("button", { name: "Add credential" }).click();
  const shown = page.getByLabel("Secret value", { exact: true });
  await expect(shown).toBeVisible();
  const value = (await shown.textContent())!;
  expect(value.length).toBeGreaterThan(20);
  await expect(page.getByText(/webhook-signature header/)).toBeVisible();
  await page.goto(`/t/${tid}/credentials`);
  expect(await page.content()).not.toContain(value);
  await page.getByRole("link", { name: "Orders webhook" }).click();
  expect(await page.content()).not.toContain(value);
});

test("resolution shows the most specific credential", async ({ page, baseURL }) => {
  const tid = await tenantWithApp(page, baseURL!);
  await addSlack(page, tid, "Tenant Slack", `https://hooks.slack.com/services/T2${rand()}/B2${rand()}/${rand()}`);
  await page.goto(`/t/${tid}/credentials`);
  const resolve = section(page, "Which credential is used?");
  await resolve.getByLabel("Channel").selectOption("slack");
  await resolve.getByRole("button", { name: "Check" }).click();
  await expect(resolve.getByRole("status")).toContainText("Tenant Slack");
  await expect(resolve.getByRole("status")).toContainText("matched at tenant level");

  await addSlack(page, tid, "Dev Slack", `https://hooks.slack.com/services/T3${rand()}/B3${rand()}/${rand()}`, "environment");
  await page.goto(`/t/${tid}/credentials`);
  await section(page, "Which credential is used?").getByLabel("Channel").selectOption("slack");
  await section(page, "Which credential is used?").getByRole("button", { name: "Check" }).click();
  await expect(section(page, "Which credential is used?").getByRole("status")).toContainText("Dev Slack");
  await expect(section(page, "Which credential is used?").getByRole("status")).toContainText("matched at environment level");

  await section(page, "Which credential is used?").getByLabel("Channel").selectOption("push");
  await section(page, "Which credential is used?").getByRole("button", { name: "Check" }).click();
  await expect(section(page, "Which credential is used?").getByRole("status")).toContainText("No usable credential");
});

test("a failed submit keeps the name but never echoes the secret", async ({ page, baseURL }) => {
  const tid = await tenantWithApp(page, baseURL!);
  await page.goto(`/t/${tid}/credentials/new?channel=slack&provider=incoming_webhook`);
  await page.getByLabel("Name").fill("Bad Slack");
  const bad = `https://evil.example/${rand()}${rand()}`; // not a Slack host: the API refuses it
  await page.getByLabel("Webhook URL").fill(bad);
  // The server action's own response must not carry the secret back either.
  const actionResponse = page.waitForResponse((r) => r.request().method() === "POST" && Boolean(r.request().headers()["next-action"]));
  await page.getByRole("button", { name: "Add credential" }).click();
  const body = await (await actionResponse).text();
  await expect(page.getByRole("alert").filter({ hasText: /./ }).last()).toBeVisible();
  expect(body).not.toContain(bad);
  expect(body).toContain("Bad Slack"); // the name is kept
  expect(await page.content()).not.toContain(bad);
});

test("credential pages have no accessibility violations", async ({ page, baseURL }) => {
  const tid = await tenantWithApp(page, baseURL!);
  await addSlack(page, tid, "Axe Slack", `https://hooks.slack.com/services/T4${rand()}/B4${rand()}/${rand()}`);
  const detail = new URL(page.url()).pathname;
  for (const path of [`/t/${tid}/credentials`, `/t/${tid}/credentials/new`, `/t/${tid}/credentials/new?channel=email&provider=smtp`, `/t/${tid}/credentials/new?channel=push&provider=fcm`, detail]) {
    await page.goto(path);
    const r = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
    expect(r.violations.map((v) => `${path} ${v.id}: ${v.help}`)).toEqual([]);
  }
});
