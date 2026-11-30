import { NextResponse, type NextRequest } from "next/server";
import { CSRF_COOKIE, CSRF_HEADER, SESSION_COOKIE, csrfCookie, newToken } from "@/server/cookies";

// Runs before every page (ADR-017 §2, §3, §7):
//  - a fresh CSP nonce per request (so every page renders dynamically);
//  - Cache-Control: no-store on every console response;
//  - the CSRF double-submit cookie, issued here because render can't set cookies;
//  - a convenience redirect to /login without a session (the API still
//    decides every authorization).

// PUBLIC are reachable without a session.
const PUBLIC = ["/login", "/signup", "/verify-email", "/forgot-password", "/reset-password", "/oauth", "/invitations", "/healthz"];

export function isPublic(pathname: string): boolean {
  return PUBLIC.some((p) => pathname === p || pathname.startsWith(p + "/"));
}

export function contentSecurityPolicy(nonce: string, dev: boolean): string {
  return [
    "default-src 'self'",
    `script-src 'self' 'nonce-${nonce}' 'strict-dynamic'${dev ? " 'unsafe-eval'" : ""}`,
    // Dev injects style tags for fast refresh; production styles are the
    // bundled stylesheet plus nonced tags.
    `style-src 'self' ${dev ? "'unsafe-inline'" : `'nonce-${nonce}'`}`,
    "img-src 'self' data: blob:",
    "font-src 'self'",
    "connect-src 'self'",
    "frame-src 'self'",
    "object-src 'none'",
    "base-uri 'none'",
    // OAuth sign-in posts, then redirects to the provider; browsers apply
    // form-action to that redirect when JavaScript is off.
    "form-action 'self' https://accounts.google.com https://login.microsoftonline.com https://github.com",
    "frame-ancestors 'none'",
    ...(dev ? [] : ["upgrade-insecure-requests"]),
  ].join("; ");
}

export function proxy(request: NextRequest) {
  const { pathname, search } = request.nextUrl;
  if (!isPublic(pathname) && !request.cookies.get(SESSION_COOKIE)?.value) {
    const login = new URL("/login", request.url);
    if (pathname !== "/") login.searchParams.set("next", pathname + search);
    return NextResponse.redirect(login);
  }

  // The email preview frame sets its own (script-free) policy.
  if (pathname === "/preview/email") {
    const res = NextResponse.next();
    res.headers.set("Cache-Control", "no-store");
    return res;
  }

  const nonce = Buffer.from(crypto.getRandomValues(new Uint8Array(16))).toString("base64");
  const csp = contentSecurityPolicy(nonce, process.env.NODE_ENV === "development");
  const existing = request.cookies.get(CSRF_COOKIE)?.value;
  const csrf = existing ?? newToken();

  const reqHeaders = new Headers(request.headers);
  reqHeaders.set("x-nonce", nonce);
  reqHeaders.set("content-security-policy", csp);
  reqHeaders.set(CSRF_HEADER, csrf);
  const res = NextResponse.next({ request: { headers: reqHeaders } });
  res.headers.set("Content-Security-Policy", csp);
  res.headers.set("Cache-Control", "no-store");
  if (!existing) res.cookies.set(CSRF_COOKIE, csrf, csrfCookie);
  return res;
}

export const config = {
  matcher: [
    {
      source: "/((?!_next/static|_next/image|favicon.ico).*)",
      missing: [
        { type: "header", key: "next-router-prefetch" },
        { type: "header", key: "purpose", value: "prefetch" },
      ],
    },
  ],
};
