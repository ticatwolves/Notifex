import { describe, expect, it } from "vitest";
import { NextRequest } from "next/server";
import { contentSecurityPolicy, isPublic, proxy } from "./proxy";
import { CSRF_COOKIE, SESSION_COOKIE } from "./server/cookies";

function req(path: string, cookies: Record<string, string> = {}, extra: Record<string, string> = {}) {
  const h = new Headers(extra);
  const c = Object.entries(cookies).map(([k, v]) => `${k}=${v}`).join("; ");
  if (c) h.set("cookie", c);
  return new NextRequest(new URL(path, "http://localhost:3000"), { headers: h });
}

describe("route guard", () => {
  it("sends a signed-out user to login, keeping where they were going", () => {
    const res = proxy(req("/t/ten_1/runs?status=failed"));
    expect(res.status).toBe(307);
    const loc = new URL(res.headers.get("location")!);
    expect(loc.pathname).toBe("/login");
    expect(loc.searchParams.get("next")).toBe("/t/ten_1/runs?status=failed");
  });
  it("lets public pages through without a session", () => {
    for (const p of ["/login", "/signup", "/reset-password", "/oauth/callback/google", "/healthz"]) {
      expect(proxy(req(p)).headers.get("location")).toBeNull();
    }
  });
  it("doesn't treat lookalike paths as public", () => {
    expect(isPublic("/loginx")).toBe(false);
    expect(isPublic("/login/x")).toBe(true);
    expect(proxy(req("/loginx")).status).toBe(307);
  });
  it("lets a request with a session cookie through", () => {
    expect(proxy(req("/", { [SESSION_COOKIE]: "nfs_x" })).headers.get("location")).toBeNull();
  });
});

describe("headers", () => {
  it("sets a per-request nonce CSP and no-store", () => {
    const a = proxy(req("/login"));
    const b = proxy(req("/login"));
    const csp = a.headers.get("content-security-policy")!;
    expect(csp).toMatch(/script-src 'self' 'nonce-[A-Za-z0-9+/=]+' 'strict-dynamic'/);
    expect(csp).toContain("frame-ancestors 'none'");
    expect(csp).toContain("object-src 'none'");
    expect(csp).not.toContain("unsafe-inline'; img"); // production policy has no unsafe-inline styles
    expect(csp).not.toBe(b.headers.get("content-security-policy"));
    expect(a.headers.get("cache-control")).toBe("no-store");
  });
  it("never allows inline scripts or eval in production", () => {
    const csp = contentSecurityPolicy("n0nce", false);
    expect(csp).not.toContain("unsafe-eval");
    expect(csp).not.toContain("unsafe-inline");
  });
  it("forwards the nonce and CSRF token to rendering, overriding anything the client sent", () => {
    const res = proxy(req("/login", {}, { "x-nonce": "attacker", "x-csrf-token": "attacker" }));
    const fwd = res.headers.get("x-middleware-override-headers") ?? "";
    expect(fwd).toContain("x-nonce");
    expect(res.headers.get("x-middleware-request-x-nonce")).not.toBe("attacker");
    expect(res.headers.get("x-middleware-request-x-csrf-token")).not.toBe("attacker");
  });
});

describe("CSRF cookie", () => {
  it("issues a __Host- token cookie once and forwards it", () => {
    const res = proxy(req("/login"));
    const set = res.headers.get("set-cookie") ?? "";
    expect(set).toContain(`${CSRF_COOKIE}=`);
    expect(set).toMatch(/Secure/i);
    expect(set).toMatch(/HttpOnly/i);
    expect(set).toMatch(/Path=\//i);
    expect(set).not.toMatch(/Domain=/i);
    const token = set.split(";")[0]!.split("=")[1];
    expect(res.headers.get("x-middleware-request-x-csrf-token")).toBe(token);
    expect(token!.length).toBeGreaterThanOrEqual(43);
  });
  it("keeps an existing token", () => {
    const res = proxy(req("/login", { [CSRF_COOKIE]: "existing-token" }));
    expect(res.headers.get("set-cookie")).toBeNull();
    expect(res.headers.get("x-middleware-request-x-csrf-token")).toBe("existing-token");
  });
});
