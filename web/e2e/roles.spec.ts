import { expect, test, type Page } from "@playwright/test";
import { asClient, joinAs, shopApp } from "./helpers";

// Role journeys (ADR-017 slice 10): what each tenant role sees across the
// console. Hiding controls is cosmetic (the API authorizes every call and is
// tested per capability); this checks the console tells each role the truth
// and never offers a control the API would refuse.

test.skip(!process.env.WEB_URL, "role journeys need the full stack: set WEB_URL (make web-e2e-stack)");
test.beforeEach(async ({ context }) => asClient(context));

const heading = (page: Page, name: string) => page.getByRole("heading", { name, exact: true });
const nav = (page: Page) => page.getByRole("navigation", { name: "Tenant" });

test("viewer, developer and admin each see what their role allows", async ({ page, browser, baseURL }) => {
  test.setTimeout(120_000);
  const { tid, base } = await shopApp(page, baseURL!, "Roles Co");

  // Viewer: reads applications, runs and dashboards; changes nothing.
  const viewer = await joinAs(page, browser, baseURL!, tid, "Roles Co", "viewer");
  const v = viewer.page;
  await v.goto(`/t/${tid}`);
  await expect(nav(v).getByRole("link", { name: "Usage" })).toHaveCount(0);
  await v.goto(`/t/${tid}/usage`);
  await expect(v.getByText("Only admins and owners can see usage.")).toBeVisible();
  await v.goto(`/t/${tid}/credentials`);
  await expect(v.getByText("Developers, admins and owners can see channel credentials.")).toBeVisible();
  await v.goto(`/t/${tid}/settings`);
  await expect(v.getByText("Only admins and owners can change these.")).toBeVisible();
  await v.goto(`/t/${tid}/apps`);
  await expect(heading(v, "New application")).toHaveCount(0);
  await v.goto(base);
  await expect(heading(v, "API keys")).toHaveCount(0);
  await v.goto(`${base}/workflows`);
  await expect(v.getByRole("button", { name: "Create workflow" })).toHaveCount(0);
  for (const tab of ["metrics", "failures"]) {
    const r = await v.goto(`${base}/${tab}`);
    expect(r?.status()).toBe(200);
  }
  await v.goto(`${base}/alerts`);
  await expect(v.getByText(/Only admins and owners can change them\./)).toBeVisible();
  await expect(heading(v, "New alert rule")).toHaveCount(0);
  await viewer.context.close();

  // Developer: builds workflows and manages non-prod keys; no usage, alerts
  // or credential changes.
  const dev = await joinAs(page, browser, baseURL!, tid, "Roles Co", "developer");
  const d = dev.page;
  await d.goto(`/t/${tid}`);
  await expect(nav(d).getByRole("link", { name: "Usage" })).toHaveCount(0);
  await d.goto(`/t/${tid}/credentials`);
  await expect(heading(d, "Channel credentials")).toBeVisible();
  await expect(d.getByRole("link", { name: "Add credential" })).toHaveCount(0);
  await d.goto(`/t/${tid}/credentials/new`);
  await expect(d.getByText("Only admins and owners can add credentials.")).toBeVisible();
  await d.goto(base);
  await expect(d.getByText("Developers manage keys for dev and staging; prod keys need an admin.")).toBeVisible();
  await d.goto(`${base}/workflows`);
  await expect(d.getByRole("button", { name: "Create workflow" })).toBeVisible();
  await d.goto(`${base}/alerts`);
  await expect(heading(d, "New alert rule")).toHaveCount(0);
  await dev.context.close();

  // Admin: usage, alert rules, credentials and invitations.
  const admin = await joinAs(page, browser, baseURL!, tid, "Roles Co", "admin");
  const a = admin.page;
  await a.goto(`/t/${tid}`);
  await nav(a).getByRole("link", { name: "Usage" }).click();
  await expect(a.getByText("Platform SMS left today")).toBeVisible();
  await a.goto(`${base}/alerts`);
  await expect(heading(a, "New alert rule")).toBeVisible();
  await a.goto(`/t/${tid}/credentials`);
  await expect(a.getByRole("link", { name: "Add credential" })).toBeVisible();
  await a.goto(`/t/${tid}/members`);
  await expect(heading(a, "Invitations")).toBeVisible();
  await admin.context.close();
});
