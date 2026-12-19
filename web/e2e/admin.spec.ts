import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { ageReauth, asClient, createTenant, emailLink, openAdvanced, sessionToken, signIn, signUp, toConsole, uniq, verifiedUser, whoami } from "./helpers";

test.skip(!process.env.WEB_URL, "admin journeys need the full stack: set WEB_URL (make web-e2e-stack)");
test.beforeEach(async ({ context }) => asClient(context));

const section = (page: Page, name: string) => page.locator("section").filter({ has: page.getByRole("heading", { name, exact: true }) });

test("applications, environments and API keys: shown once, rotate, revoke", async ({ page, baseURL }) => {
  await verifiedUser(page, baseURL!);
  const tid = await createTenant(page, "Keys Co");
  await page.getByRole("link", { name: "Apps" }).click();
  await expect(page.getByRole("heading", { name: "Apps", level: 1 })).toBeVisible(); // the home page has name fields too
  await page.getByLabel("Name").fill("Shop");
  await page.getByLabel("Key", { exact: true }).fill("shop");
  await page.getByRole("button", { name: "Create app" }).click();
  await expect(page.getByRole("heading", { name: "Shop", level: 1 })).toBeVisible();

  const envs = section(page, "Environments");
  await expect(envs.getByText("dev", { exact: true })).toBeVisible(); // a new app starts with dev
  await envs.getByLabel("Environment").selectOption("prod");
  await envs.getByRole("button", { name: "Add environment" }).click();
  await expect(envs.getByText("prod", { exact: true })).toBeVisible();

  const keys = section(page, "API keys");
  await keys.getByLabel("Name").fill("orders-service");
  await keys.getByLabel("Environment").selectOption({ label: "prod" });
  await keys.getByRole("button", { name: "Create key" }).click();
  const shown = keys.getByLabel("Secret value", { exact: true });
  await expect(shown).toBeVisible();
  const key1 = (await shown.textContent())!;
  expect(key1).toMatch(/^nfx_/);
  expect(await whoami(page.request, key1)).toBe(200);
  await page.reload();
  await expect(page.getByLabel("Secret value", { exact: true })).toHaveCount(0); // shown once, never again
  expect(await page.content()).not.toContain(key1);

  // Rotate with no grace: the old key stops at once, the new one works.
  const row = keys.getByRole("listitem").filter({ hasText: "orders-service" });
  await row.getByLabel("Old key keeps working for").selectOption("0");
  await row.getByRole("button", { name: "Rotate" }).click();
  const key2 = (await keys.getByLabel("Secret value", { exact: true }).textContent())!;
  expect(key2).not.toBe(key1);
  expect(await whoami(page.request, key1)).toBe(401);
  expect(await whoami(page.request, key2)).toBe(200);

  // The environment can't go while a key is active; revoke, then it can.
  await page.reload();
  await section(page, "Environments").getByRole("listitem").filter({ hasText: "prod" }).getByRole("button", { name: "Delete" }).click();
  await expect(section(page, "Environments").getByRole("alert")).toBeVisible();
  const active = section(page, "API keys").getByRole("listitem").filter({ hasNotText: "revoked" });
  await active.getByRole("button", { name: "Revoke" }).click();
  await expect(active).toHaveCount(0); // every key is now revoked
  expect(await whoami(page.request, key2)).toBe(401);
  await page.reload();
  await section(page, "Environments").getByRole("listitem").filter({ hasText: "prod" }).getByRole("button", { name: "Delete" }).click();
  await expect(section(page, "Environments").getByRole("listitem").filter({ hasText: "prod" })).toHaveCount(0);
  await section(page, "Environments").getByRole("listitem").filter({ hasText: "dev" }).getByRole("button", { name: "Delete" }).click();
  await expect(section(page, "Environments").getByText("No environments yet.")).toBeVisible();

  // Delete the application: the button waits for the typed key.
  await openAdvanced(page);
  const danger = section(page, "Delete app");
  await expect(danger.getByRole("button", { name: "Delete app" })).toBeDisabled();
  // The server checks the confirmation too: re-enable the button and send a wrong value.
  await danger.getByLabel("Type shop to confirm").fill("sho");
  await danger.getByRole("button", { name: "Delete app" }).evaluate((b) => b.removeAttribute("disabled"));
  await danger.getByRole("button", { name: "Delete app" }).click();
  await expect(danger.getByText("Type the confirmation exactly to continue.")).toBeVisible();
  await danger.getByLabel("Type shop to confirm").fill("shop");
  await danger.getByRole("button", { name: "Delete app" }).click();
  await expect(page).toHaveURL(new RegExp(`/t/${tid}/apps$`));
  await expect(page.getByText("No apps yet.")).toBeVisible();
});

test("members: invite from the console, change roles, promote to owner with re-auth", async ({ page, context, browser, baseURL }) => {
  await verifiedUser(page, baseURL!);
  await createTenant(page, "Team Co");
  await page.getByRole("link", { name: "Members" }).click();
  const invitee = uniq("member");
  const inv = section(page, "Invite someone");
  await inv.getByLabel("Email").fill(invitee);
  await inv.getByLabel("Role").selectOption("viewer");
  await inv.getByRole("button", { name: "Send invitation" }).click();
  await expect(section(page, "Invitations").getByText(invitee)).toBeVisible();

  const b = await browser.newContext({ baseURL });
  await asClient(b);
  const p = await b.newPage();
  const link = await emailLink(p.request, invitee, "/invitations/accept#token=");
  await signUp(p, invitee);
  await p.goto(toConsole(link, baseURL!)); // keep the token in this tab, then sign in
  await signIn(p, invitee);
  await p.goto("/invitations/accept");
  await p.getByRole("button", { name: "Accept invitation" }).click();
  await p.getByRole("link", { name: "Team Co" }).click();

  // A viewer sees no management controls and can't read the audit log.
  await p.getByRole("link", { name: "Members" }).click();
  await expect(p.getByRole("button", { name: "Change role" })).toHaveCount(0);
  await expect(p.getByRole("heading", { name: "Invite someone" })).toHaveCount(0);
  await p.getByRole("link", { name: "Audit log" }).click();
  await expect(p.getByText("Only admins and owners can read the audit log.")).toBeVisible();

  // The owner promotes the viewer to owner: the API wants a fresh password.
  ageReauth(await sessionToken(context));
  await page.reload();
  const member = page.getByRole("listitem").filter({ hasText: invitee });
  await member.getByLabel(`Role for ${invitee}`).selectOption("owner");
  await member.getByRole("button", { name: "Change role" }).click();
  await expect(member.getByText("Confirm your password to continue.")).toBeVisible();
  await member.getByLabel("Password").fill("correct-horse-battery-" + "staple");
  await member.getByRole("button", { name: "Confirm" }).click();
  await expect(member.getByText("Role changed.")).toBeVisible();
  await page.reload();
  await expect(page.getByRole("listitem").filter({ hasText: invitee }).getByLabel(`Role for ${invitee}`)).toHaveValue("owner");

  // The new owner leaves; the tenant is gone from their list.
  await p.goto(p.url().replace(/\/audit$/, "/members"));
  await p.getByRole("button", { name: "Leave workspace" }).click();
  await expect(p).toHaveURL(/\/$/);
  await expect(p.getByRole("link", { name: "Team Co" })).toHaveCount(0);
  await b.close();
});

test("settings: brand, policy with retention, validation errors, audit trail", async ({ page, baseURL }) => {
  await verifiedUser(page, baseURL!);
  const tid = await createTenant(page, "Brand Co");
  await page.getByRole("link", { name: "Settings" }).click();

  const brand = section(page, "Brand");
  await brand.getByLabel("Display name").fill("Brand Co Notifications");
  await brand.getByLabel("Primary color").fill("#1f6feb");
  await brand.getByRole("button", { name: "Save brand" }).click();
  await expect(brand.getByText("Brand saved.")).toBeVisible();

  const policy = section(page, "Policy");
  await policy.getByLabel("Payload retention").fill("3");
  await expect(policy.getByText("3 days")).toBeVisible();
  await policy.getByLabel("Defer sends in this window to its end").check();
  await policy.getByLabel("Time zone", { exact: true }).fill("Mars/Phobos");
  await policy.getByRole("button", { name: "Save policy" }).click();
  await expect(policy.getByRole("alert")).toBeVisible(); // the API rejects an unknown time zone
  await policy.getByLabel("Time zone", { exact: true }).fill("Asia/Kolkata");
  await policy.getByRole("button", { name: "Save policy" }).click();
  await expect(policy.getByText("Policy saved.")).toBeVisible();

  await page.reload();
  await expect(section(page, "Brand").getByLabel("Display name")).toHaveValue("Brand Co Notifications");
  await expect(section(page, "Policy").getByText("3 days")).toBeVisible();

  await page.getByRole("link", { name: "Audit log" }).click();
  await expect(page).toHaveURL(new RegExp(`/t/${tid}/audit$`));
  await expect(page.getByRole("cell", { name: "brand.update" }).or(page.getByRole("cell", { name: /brand/ })).first()).toBeVisible();
  await expect(page.getByRole("cell", { name: /policy/ }).first()).toBeVisible();
});

test("deleting a tenant needs the slug and a fresh password", async ({ page, context, baseURL }) => {
  await verifiedUser(page, baseURL!);
  const tid = await createTenant(page, "Doomed Co");
  const slug = (await page.locator("dd.font-mono").textContent())!;
  const key = await (async () => {
    // A key that must stop working when the tenant goes.
    await page.goto(`/t/${tid}/apps`);
    await page.getByLabel("Name").fill("App");
    await page.getByLabel("Key", { exact: true }).fill("app");
    await page.getByRole("button", { name: "Create app" }).click();
    const envs = section(page, "Environments");
    await expect(envs.getByText("dev", { exact: true })).toBeVisible();
    const keys = section(page, "API keys");
    await keys.getByLabel("Name").fill("k");
    await keys.getByRole("button", { name: "Create key" }).click();
    return (await keys.getByLabel("Secret value", { exact: true }).textContent())!;
  })();
  expect(await whoami(page.request, key)).toBe(200);

  ageReauth(await sessionToken(context));
  await page.goto(`/t/${tid}/settings`);
  const danger = section(page, "Delete workspace");
  await danger.getByLabel(`Type ${slug} to confirm`).fill(slug);
  await danger.getByRole("button", { name: "Delete workspace" }).click();
  await danger.getByLabel("Password").fill("correct-horse-battery-" + "staple");
  await danger.getByRole("button", { name: "Confirm" }).click();
  await expect(page).toHaveURL(/\/\?deleted=1$/);
  await expect(page.getByText("The workspace was deleted.")).toBeVisible();
  await expect(page.getByRole("link", { name: "Doomed Co" })).toHaveCount(0);
  expect(await whoami(page.request, key)).toBe(401);
  expect((await page.goto(`/t/${tid}`))?.status()).toBe(404);
});

test("tenant admin pages have no accessibility violations", async ({ page, baseURL }) => {
  await verifiedUser(page, baseURL!);
  const tid = await createTenant(page, "Axe Admin");
  await page.goto(`/t/${tid}/apps`);
  await page.getByLabel("Name").fill("Shop");
  await page.getByLabel("Key", { exact: true }).fill("shop");
  await page.getByRole("button", { name: "Create app" }).click();
  await expect(page.getByRole("heading", { name: "Shop", level: 1 })).toBeVisible();
  const appURL = new URL(page.url()).pathname;
  for (const path of [`/t/${tid}/apps`, appURL, `/t/${tid}/members`, `/t/${tid}/settings`, `/t/${tid}/audit`]) {
    await page.goto(path);
    const r = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"]).analyze();
    expect(r.violations.map((v) => `${path} ${v.id}: ${v.help}`)).toEqual([]);
  }
});
