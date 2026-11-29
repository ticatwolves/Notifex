import "server-only";

// Server-side configuration. Nothing here is NEXT_PUBLIC_: the browser never
// learns the API's address (ADR-017 §1).
export function apiURL(): string {
  const v = process.env.NOTIFEX_API_URL;
  if (!v) throw new Error("NOTIFEX_API_URL is not set");
  return v.replace(/\/+$/, "");
}

// consoleOrigins is the CSRF Origin allowlist (ADR-017 §2): exact origins,
// comma-separated, e.g. "https://console.notifex.example".
export function consoleOrigins(): string[] {
  return (process.env.CONSOLE_ORIGINS ?? "")
    .split(",")
    .map((s) => s.trim().replace(/\/+$/, ""))
    .filter(Boolean);
}
