// Cookie names and attributes (ADR-011 §1, ADR-017 §2). Shared by the proxy
// (Edge-free Node runtime) and server code; holds no secrets.
export const SESSION_COOKIE = "__Host-nfx_session";
export const CSRF_COOKIE = "__Host-nfx_csrf";
export const CSRF_FIELD = "csrf_token";
export const CSRF_HEADER = "x-csrf-token";
// OAUTH_COOKIE binds an OAuth state to the browser that started the flow
// (login CSRF; ADR-017 slice 4 amendment).
export const OAUTH_COOKIE = "__Host-nfx_oauth";
export const oauthCookie = { httpOnly: true, secure: true, sameSite: "lax" as const, path: "/", maxAge: 600 };

// __Host- cookies must be Secure, Path=/ and have no Domain. Browsers treat
// http://localhost as a secure context, so this works in local dev too.
export const sessionCookie = { httpOnly: true, secure: true, sameSite: "lax" as const, path: "/" };
// The CSRF cookie is read by nobody but the server; HttpOnly is harmless and
// keeps it out of scripts. The token reaches forms through server rendering.
export const csrfCookie = { httpOnly: true, secure: true, sameSite: "lax" as const, path: "/" };

export function newToken(): string {
  const b = new Uint8Array(32);
  crypto.getRandomValues(b);
  return Buffer.from(b).toString("base64url");
}
