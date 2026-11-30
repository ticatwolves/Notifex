import "server-only";
import { timingSafeEqual } from "node:crypto";
import { cookies, headers } from "next/headers";
import { CSRF_COOKIE, CSRF_FIELD, CSRF_HEADER } from "./cookies";
import { consoleOrigins } from "./config";

export class CSRFError extends Error {
  constructor(reason: string) {
    super(`csrf: ${reason}`);
    this.name = "CSRFError";
  }
}

// checkOrigin: the request's Origin must be one of the console's origins.
// (Next already rejects server actions whose Origin doesn't match Host; this
// is the explicit allowlist on top, ADR-017 §2.)
export function checkOrigin(origin: string | null, allowed: string[]): void {
  if (!origin) throw new CSRFError("missing Origin");
  if (!allowed.includes(origin.replace(/\/+$/, ""))) throw new CSRFError("Origin not allowed");
}

// checkToken: the form's token must equal the cookie's (double submit),
// compared in constant time.
export function checkToken(cookieToken: string | undefined, formToken: string | null): void {
  if (!cookieToken || !formToken) throw new CSRFError("missing token");
  const a = Buffer.from(cookieToken);
  const b = Buffer.from(formToken);
  if (a.length !== b.length || !timingSafeEqual(a, b)) throw new CSRFError("token mismatch");
}

// verifyMutation runs both checks for a server action. Call it first in
// every action (the action() wrapper does).
export async function verifyMutation(form: FormData): Promise<void> {
  const h = await headers();
  checkOrigin(h.get("origin"), consoleOrigins());
  const c = await cookies();
  const field = form.get(CSRF_FIELD);
  checkToken(c.get(CSRF_COOKIE)?.value, typeof field === "string" ? field : null);
}

// csrfToken is the current request's token, for a hidden form field. The
// proxy issues the cookie and forwards the value in a request header.
export async function csrfToken(): Promise<string> {
  const h = await headers();
  const fromProxy = h.get(CSRF_HEADER);
  if (fromProxy) return fromProxy;
  return (await cookies()).get(CSRF_COOKIE)?.value ?? "";
}
