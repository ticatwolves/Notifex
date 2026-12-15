import { defineConfig } from "vitest/config";

export default defineConfig({
  test: { include: ["test/**/*.test.ts"], exclude: process.env.NOTIFEX_API_KEY ? [] : ["test/integration.test.ts"] },
});
