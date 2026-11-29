import "server-only";
import createClient from "openapi-fetch";
import { cookies, headers } from "next/headers";
import { notFound, redirect } from "next/navigation";
import type { paths } from "@/api/schema";
import { apiURL } from "./config";
import { SESSION_COOKIE } from "./cookies";

// The one way server code reaches the Go API (ADR-017 §1, §3):
//  - the session cookie travels as a bearer token, server-side only;
//  - every call is no-store, so nothing tenant-specific enters Next's cache.

// noStore is the fetch every client uses.
export const noStore: typeof fetch = (input, init) => fetch(input, { ...init, cache: "no-store" });

// Forwarded identifies the browser to the API. The API trusts the web tier
// as a proxy (TRUSTED_PROXIES), so its per-IP limits and session records see
// the user, not this server (ADR-017 §2, slice 4 amendment).
export type Forwarded = { forwardedFor?: string; userAgent?: string };

export function clientFor(token: string | undefined, fetchImpl: typeof fetch = noStore, fwd: Forwarded = {}) {
  const headers: Record<string, string> = {};
  if (token) headers.Authorization = `Bearer ${token}`;
  if (fwd.forwardedFor) headers["X-Forwarded-For"] = fwd.forwardedFor;
  if (fwd.userAgent) headers["User-Agent"] = fwd.userAgent.slice(0, 256);
  return createClient<paths>({ baseUrl: apiURL(), fetch: fetchImpl, headers });
}

// forwarded reads the browser's address chain and user agent from this request.
export async function forwarded(): Promise<Forwarded> {
  const h = await headers();
  return { forwardedFor: h.get("x-forwarded-for") ?? undefined, userAgent: h.get("user-agent") ?? undefined };
}

// api returns a client for the current request's session (none on public pages).
export async function api() {
  const token = (await cookies()).get(SESSION_COOKIE)?.value;
  return clientFor(token, noStore, await forwarded());
}

// ApiError is a non-2xx response with the API's error envelope.
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly retryAfter?: string,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

type Envelope = { error?: { code?: string; message?: string } };

// unwrap returns data or throws ApiError. On an authenticated call a 401
// means the session ended, so it sends the user to login (the login action
// replaces the cookie; ADR-017 §2). Credential checks (login, re-auth) pass
// { credentials: true }: their 401 is a wrong password, returned as an error.
export function unwrap<T>(res: { data?: T; error?: unknown; response: Response }, opts: { credentials?: boolean } = {}): T {
  if (res.error === undefined && res.data !== undefined) return res.data;
  if (res.response.ok && res.error === undefined) return res.data as T;
  const env = (res.error ?? {}) as Envelope;
  const status = res.response.status;
  if (status === 401 && !opts.credentials) redirect("/login?expired=1");
  throw new ApiError(status, env.error?.code ?? "internal", env.error?.message ?? "request failed",
    res.response.headers.get("retry-after") ?? undefined);
}

// found is unwrap for pages: an API 404 (unknown id, another tenant's object,
// not a member) renders this console's not-found page, revealing nothing.
export function found<T>(res: { data?: T; error?: unknown; response: Response }): T {
  if (res.response.status === 404) notFound();
  return unwrap(res);
}
