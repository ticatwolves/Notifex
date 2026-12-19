import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { API_URL, asClient, createTenant, openAdvanced, sessionToken, verifiedUser } from "./helpers";

test.skip(!process.env.WEB_URL, "workflow journeys need the full stack: set WEB_URL (make web-e2e-stack)");
test.beforeEach(async ({ context }) => asClient(context));

const section = (page: Page, name: string) => page.locator("section").filter({ has: page.getByRole("heading", { name, exact: true }) });

// appWithWorkflow: tenant → app (dev environment) → workflow; returns ids and the workflow page URL.
async function appWithWorkflow(page: Page, baseURL: string) {
  await verifiedUser(page, baseURL);
  const tid = await createTenant(page, "Flow Co");
  await page.goto(`/t/${tid}/apps`);
  await page.getByLabel("Name").fill("Shop");
  await page.getByLabel("Key", { exact: true }).fill("shop");
  await page.getByRole("button", { name: "Create app" }).click();
  await expect(section(page, "Environments").getByText("dev", { exact: true })).toBeVisible();
  const appID = new URL(page.url()).pathname.split("/")[4]!;
  await page.getByRole("link", { name: "Notifications" }).click();
  await page.getByLabel("Key", { exact: true }).fill("order_shipped");
  await page.getByLabel("Name").fill("Order shipped");
  await page.getByRole("button", { name: "Create notification" }).click();
  await expect(page.getByRole("heading", { name: "Order shipped", level: 1 })).toBeVisible();
  return { tid, appID, wfURL: new URL(page.url()).pathname };
}

async function addChannel(page: Page, channel: string) {
  const ch = section(page, "Channels");
  await ch.getByLabel("Channel").selectOption(channel);
  await ch.getByRole("button", { name: "Add channel" }).click();
  await expect(ch.getByRole("listitem").filter({ hasText: channel })).toBeVisible();
}

async function openTemplate(page: Page, channel: string, locale = "en") {
  const row = section(page, "Channels").getByRole("listitem").filter({ hasText: channel });
  await row.getByText("Another language").click();
  await row.getByLabel(`New language for ${channel}`).fill(locale);
  await row.getByRole("button", { name: "Write message" }).click();
  await expect(page.getByRole("heading", { name: new RegExp(`· ${channel} · ${locale}`) })).toBeVisible();
}

test("build a workflow in the console and trigger it with an API key", async ({ page, context, baseURL }) => {
  const { tid, appID, wfURL } = await appWithWorkflow(page, baseURL!);

  // A payload schema; invalid JSON is refused, a valid schema is saved.
  await openAdvanced(page);
  const schema = section(page, "Payload schema");
  await schema.getByLabel(/Schema/).fill("{ not json");
  await schema.getByRole("button", { name: "Save schema" }).click();
  await expect(schema.getByRole("alert").filter({ hasText: "valid JSON" })).toBeVisible();
  await schema.getByLabel(/Schema/).fill(JSON.stringify({ type: "object", properties: { order_id: { type: "string" } }, required: ["order_id"] }));
  await schema.getByRole("button", { name: "Save schema" }).click();
  await expect(schema.getByText("Schema saved.")).toBeVisible();

  // SMS: live counter as typed, rendered preview from the sample payload.
  await addChannel(page, "sms");
  await openTemplate(page, "sms");
  await page.getByLabel("Sample payload for the preview (JSON)").fill('{"order_id":"A-1001"}');
  await page.getByLabel("Message").fill("Order {{payload.order_id}} has shipped ₹");
  await expect(page.getByText(/As typed: UCS-2, \d+ units, 1 segment \(UCS-2 because of ₹\)/)).toBeVisible();
  await expect(page.locator("section pre").filter({ hasText: "Order A-1001 has shipped ₹" })).toBeVisible();
  await expect(page.getByText(/Rendered: UCS-2/)).toBeVisible();
  // A path the schema doesn't define is a preview warning.
  await page.getByLabel("Message").fill("Order {{payload.order_id}} via {{payload.carrier}}");
  await expect(page.getByText(/carrier/).last()).toBeVisible();
  await page.getByLabel("Message").fill("Order {{payload.order_id}} has shipped");
  await page.getByRole("button", { name: "Save message" }).click();
  await expect(page.getByText("Message saved.")).toBeVisible();
  await page.getByRole("link", { name: "Back to notification" }).click();
  await expect(page.getByRole("link", { name: "en", exact: true })).toBeVisible();

  // Draft workflows refuse triggers; active ones accept them.
  const token = await sessionToken(context);
  const env = (await (await page.request.get(`${API_URL}/v1/admin/tenants/${tid}/applications/${appID}/environments`, { headers: { Authorization: `Bearer ${token}` } })).json()).data[0];
  const key = (await (await page.request.post(`${API_URL}/v1/admin/tenants/${tid}/applications/${appID}/api-keys`, {
    headers: { Authorization: `Bearer ${token}` }, data: { environment_id: env.id, name: "e2e" },
  })).json()).key as string;
  const trigger = () => page.request.post(`${API_URL}/v1/trigger`, {
    headers: { Authorization: `Bearer ${key}` }, data: { workflow: "order_shipped", payload: { order_id: "A-1" }, recipients: [{ phone: "+919876543210" }] },
  });
  const draft = await trigger();
  expect(draft.status()).toBe(409);
  expect((await draft.json()).error.code).toBe("workflow_not_active");
  await page.goto(wfURL);
  await section(page, "Status").getByRole("button", { name: "Turn on" }).click();
  await expect(page.getByRole("heading", { name: "Order shipped" }).locator("..").getByText(/^On ·/)).toBeVisible();
  const active = await trigger();
  expect(active.status()).toBe(202);
  expect((await active.json()).notifications[0].channel).toBe("sms");
});

test("email preview renders in a script-free sandbox with its own policy", async ({ page, baseURL }) => {
  await appWithWorkflow(page, baseURL!);
  await addChannel(page, "email");
  let dialogs = 0;
  page.on("dialog", async (d) => { dialogs++; await d.dismiss(); });
  await openTemplate(page, "email");
  // Wait for the frame's render of the final template (posted into the sandbox).
  const rendered = page.waitForResponse(async (r) =>
    r.url().endsWith("/preview/email") && r.request().method() === "POST" && r.status() === 200 && (await r.text()).includes("B-2002"));
  await page.getByLabel("Subject").fill("Your order {{payload.order_id}}");
  await page.getByLabel("HTML body").fill('<p style="color:#123456">Shipped <b>{{payload.order_id}}</b></p><script>alert(1)</script><img src="x" onerror="alert(2)">');
  await page.getByLabel("Sample payload for the preview (JSON)").fill('{"order_id":"B-2002"}');
  const res = await rendered;
  const csp = res.headers()["content-security-policy"]!;
  expect(csp).toContain("default-src 'none'");
  expect(csp).toContain("sandbox");
  expect(csp).not.toContain("script-src");
  expect(res.headers()["x-frame-options"]).toBe("SAMEORIGIN");
  const html = await res.text();
  expect(html).toContain("Shipped <b>B-2002</b>");
  expect(html).not.toMatch(/<script/i);
  expect(html).not.toMatch(/onerror/i);
  // The frame has no script permission: even Playwright can't run code in it.
  await expect(page.locator('iframe[title="Email preview"]')).toHaveAttribute("sandbox", "");
  await expect(page.getByText("Subject: Your order B-2002")).toBeVisible();
  // The frame route enforces CSRF like every mutation: a forged POST is refused.
  const forged = await page.request.post("/preview/email", {
    headers: { Origin: "https://evil.test" },
    form: { channel: "email", subject: "x", html: "<p>x</p>", tenant: "t", app: "a", csrf_token: "forged" },
  });
  expect(forged.status()).toBe(400);
  expect(await forged.text()).toContain("This form expired");
  expect(dialogs).toBe(0);
  // The preview HTML never enters the console's own document.
  expect(await page.locator("main").innerHTML()).not.toContain("Shipped <b>B-2002</b>");
});

test("application brand and policy overrides", async ({ page, baseURL }) => {
  const { tid, appID } = await appWithWorkflow(page, baseURL!);
  await page.goto(`/t/${tid}/apps/${appID}/settings`);
  const brand = section(page, "Brand override");
  await expect(brand.getByText("No override: the workspace brand applies.")).toBeVisible();
  await brand.getByLabel("Display name").fill("Shop Notifications");
  await brand.getByRole("button", { name: "Save brand override" }).click();
  await expect(brand.getByText("Brand override saved.")).toBeVisible();
  const policy = section(page, "Policy override");
  await policy.getByLabel("Delivery attempts per notification").fill("3");
  await policy.getByRole("button", { name: "Save policy override" }).click();
  await expect(policy.getByText("Policy override saved.")).toBeVisible();
  await page.reload();
  await expect(section(page, "Policy override").getByText(/Effective now: 3 attempts/)).toBeVisible();
  await section(page, "Brand override").getByRole("button", { name: "Remove brand override" }).click();
  await expect(section(page, "Brand override").getByText("No override: the workspace brand applies.")).toBeVisible();
});

test("workflow pages have no accessibility violations", async ({ page, baseURL }) => {
  const { tid, appID, wfURL } = await appWithWorkflow(page, baseURL!);
  await addChannel(page, "email");
  const pages = [`/t/${tid}/apps/${appID}/workflows`, wfURL, `/t/${tid}/apps/${appID}/settings`];
  for (const path of pages) {
    await page.goto(path);
    const r = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
    expect(r.violations.map((v) => `${path} ${v.id}: ${v.help}`)).toEqual([]);
  }
  await page.goto(wfURL);
  await openTemplate(page, "email");
  const r = await new AxeBuilder({ page }).exclude('iframe[title="Email preview"]').withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
  expect(r.violations.map((v) => `template editor ${v.id}: ${v.help}`)).toEqual([]);
});
