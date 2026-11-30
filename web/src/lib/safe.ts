import { timingSafeEqual } from "node:crypto";

// safeNext keeps post-login redirects on this console: a relative path only,
// never "//host", "/\host" or a scheme (open redirect).
export function safeNext(v: string): string {
  return v.startsWith("/") && !v.startsWith("//") && !v.startsWith("/\\") ? v : "/";
}

// sameState compares the OAuth state from the query with the one this
// browser stored when it started the flow, in constant time (login CSRF).
export function sameState(cookie: string | undefined, query: string | null): boolean {
  if (!cookie || !query) return false;
  const a = Buffer.from(cookie);
  const b = Buffer.from(query);
  return a.length === b.length && timingSafeEqual(a, b);
}
