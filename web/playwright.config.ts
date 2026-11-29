import { defineConfig, devices } from "@playwright/test";

const baseURL = process.env.WEB_URL ?? "http://localhost:3000";

export default defineConfig({
  testDir: "e2e",
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? [["list"], ["html", { open: "never" }]] : "list",
  use: { baseURL, trace: "retain-on-failure" },
  projects: [
    { name: "chromium", use: { ...devices["Desktop Chrome"] }, testIgnore: /lighthouse\.spec\.ts/ },
    // Lighthouse runs alone, after everything else: its own Chrome and CPU-heavy
    // audits would slow the journeys and skew its own performance scores.
    { name: "lighthouse", testMatch: /lighthouse\.spec\.ts/, dependencies: ["chromium"], use: { ...devices["Desktop Chrome"] } },
  ],
  // Locally (no WEB_URL) build and serve the app; CI points WEB_URL at the stack.
  webServer: process.env.WEB_URL
    ? undefined
    : {
        command: "npm run build && npm run start",
        url: `${baseURL}/healthz`,
        timeout: 240_000,
        reuseExistingServer: true,
        env: { NOTIFEX_API_URL: process.env.NOTIFEX_API_URL ?? "http://localhost:8080", CONSOLE_ORIGINS: baseURL },
      },
});
