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

// publicAPIURL is the address customers' backends call, shown in the code
// examples (CONSOLE_PUBLIC_API_URL). Unlike apiURL it is public by design.
// Unset or not a plain http(s) origin: null, and the examples say so.
export function publicAPIURL(): string | null {
  try {
    const u = new URL(process.env.CONSOLE_PUBLIC_API_URL ?? "");
    return u.protocol === "https:" || u.protocol === "http:" ? u.origin : null;
  } catch {
    return null;
  }
}
