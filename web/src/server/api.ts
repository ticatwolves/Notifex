import "server-only";
import createClient from "openapi-fetch";
import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import type { paths } from "@/api/schema";
import { apiURL } from "./config";
import { SESSION_COOKIE } from "./cookies";

// The one way server code reaches the Go API (ADR-017 §1, §3):
//  - the session cookie travels as a bearer token, server-side only;
//  - every call is no-store, so nothing tenant-specific enters Next's cache.

// noStore is the fetch every client uses.
export const noStore: typeof fetch = (input, init) => fetch(input, { ...init, cache: "no-store" });

export function clientFor(token: string | undefined, fetchImpl: typeof fetch = noStore) {
  return createClient<paths>({
    baseUrl: apiURL(),
    fetch: fetchImpl,
    headers: token ? { Authorization: `Bearer ${token}` } : {},
  });
}

// api returns a client for the current request's session (none on public pages).
export async function api() {
  const token = (await cookies()).get(SESSION_COOKIE)?.value;
  return clientFor(token);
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

// unwrap returns data or throws ApiError. A 401 sends the user to login (the
// login action replaces the cookie; ADR-017 §2).
export function unwrap<T>(res: { data?: T; error?: unknown; response: Response }): T {
  if (res.error === undefined && res.data !== undefined) return res.data;
  if (res.response.ok && res.error === undefined) return res.data as T;
  const env = (res.error ?? {}) as Envelope;
  const status = res.response.status;
  if (status === 401) redirect("/login?expired=1");
  throw new ApiError(status, env.error?.code ?? "internal", env.error?.message ?? "request failed",
    res.response.headers.get("retry-after") ?? undefined);
}
