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

// oauthProviders are the sign-in providers to offer (CONSOLE_OAUTH_PROVIDERS,
// e.g. "google,github"); they must also be enabled on the API.
export type Provider = "google" | "microsoft" | "github";
const ALL: Provider[] = ["google", "microsoft", "github"];
export function oauthProviders(): Provider[] {
  const want = (process.env.CONSOLE_OAUTH_PROVIDERS ?? "").split(",").map((s) => s.trim());
  return ALL.filter((p) => want.includes(p));
}

// consoleBaseURL is this console's public origin, for OAuth redirect URIs.
export function consoleBaseURL(): string {
  const first = consoleOrigins()[0];
  if (!first) throw new Error("CONSOLE_ORIGINS is not set");
  return first;
}
