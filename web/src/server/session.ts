import "server-only";
import { cookies } from "next/headers";
import { SESSION_COOKIE, sessionCookie } from "./cookies";

// setSession stores a new session token (login, verify-less OAuth login).
// Always a fresh cookie, so a pre-existing value can't be fixed by an
// attacker (ADR-017 §2). Its lifetime is the session's absolute expiry; the
// API enforces idle expiry.
export async function setSession(token: string, expiresAt: string): Promise<void> {
  const expires = new Date(expiresAt);
  (await cookies()).set(SESSION_COOKIE, token, { ...sessionCookie, expires });
}

export async function clearSession(): Promise<void> {
  (await cookies()).delete({ name: SESSION_COOKIE, path: "/", secure: true });
}

export async function hasSession(): Promise<boolean> {
  return Boolean((await cookies()).get(SESSION_COOKIE)?.value);
}
