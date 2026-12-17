import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("next/headers", () => ({ cookies: async () => ({ get: () => undefined }), headers: async () => new Headers() }));
vi.mock("next/navigation", () => ({
  notFound: () => {
    throw new Error("NEXT_NOT_FOUND");
  },
  redirect: (to: string) => {
    throw Object.assign(new Error("NEXT_REDIRECT"), { to });
  },
}));

const { ApiError, clientFor, unwrap } = await import("./api");

describe("clientFor", () => {
  beforeEach(() => {
    process.env.NOTIFEX_API_URL = "http://api.internal:8080/";
  });

  it("sends the session as a bearer token to the internal API URL", async () => {
    let url = "", auth: string | null = null;
    const fake: typeof fetch = async (input, init) => {
      const r = input instanceof Request ? input : new Request(input, init);
      url = r.url;
      auth = r.headers.get("authorization");
      return Response.json({ user: { email: "a@b.test" }, memberships: [] });
    };
    await clientFor("nfs_secret", fake).GET("/v1/me");
    expect(url).toBe("http://api.internal:8080/v1/me");
    expect(auth).toBe("Bearer nfs_secret");
  });

  it("uses the no-store fetch by default", async () => {
    const orig = globalThis.fetch;
    let cache: RequestCache | undefined;
    globalThis.fetch = (async (_i: RequestInfo | URL, init?: RequestInit) => {
      cache = init?.cache;
      return Response.json({ user: { email: "a@b.test" }, memberships: [] });
    }) as typeof fetch;
    try {
      await clientFor("nfs_x").GET("/v1/me");
      expect(cache).toBe("no-store");
    } finally {
      globalThis.fetch = orig;
    }
  });

  it("forwards the browser's address chain and user agent", async () => {
    let xff: string | null = null, ua: string | null = null;
    const fake: typeof fetch = async (input, init) => {
      const r = input instanceof Request ? input : new Request(input, init);
      xff = r.headers.get("x-forwarded-for");
      ua = r.headers.get("user-agent");
      return Response.json({});
    };
    await clientFor(undefined, fake, { forwardedFor: "198.51.100.7, 10.0.0.1", userAgent: "UA/" + "x".repeat(400) }).GET("/v1/me");
    expect(xff).toBe("198.51.100.7, 10.0.0.1");
    expect(ua!.length).toBe(256); // bounded like the API's column
  });

  it("forwards the CloudFront client address when present, and only then", async () => {
    const seen: (string | null)[] = [];
    const fake: typeof fetch = async (input, init) => {
      seen.push((input instanceof Request ? input : new Request(input, init)).headers.get("x-notifex-client-ip"));
      return Response.json({});
    };
    await clientFor(undefined, fake, { clientIP: "203.0.113.5" }).GET("/v1/me");
    await clientFor(undefined, fake, {}).GET("/v1/me");
    await clientFor(undefined, fake, { clientIP: "x".repeat(200) }).GET("/v1/me");
    expect(seen[0]).toBe("203.0.113.5");
    expect(seen[1]).toBeNull();
    expect(seen[2]!.length).toBe(64); // bounded; the API drops anything not one IP
  });

  it("sends no Authorization header without a session", async () => {
    let auth: string | null = "unset";
    const fake: typeof fetch = async (input, init) => {
      auth = (input instanceof Request ? input : new Request(input, init)).headers.get("authorization");
      return Response.json({});
    };
    await clientFor(undefined, fake).GET("/healthz" as never);
    expect(auth).toBeNull();
  });

  it("noStore forces cache: no-store on every call", async () => {
    const orig = globalThis.fetch;
    const calls: (RequestInit | undefined)[] = [];
    globalThis.fetch = (async (_i: RequestInfo | URL, init?: RequestInit) => {
      calls.push(init);
      return new Response("{}");
    }) as typeof fetch;
    try {
      const { noStore } = await import("./api");
      await noStore("http://x.test", { cache: "force-cache" });
      expect(calls[0]!.cache).toBe("no-store");
    } finally {
      globalThis.fetch = orig;
    }
  });
});

describe("unwrap", () => {
  it("returns data on success", () => {
    expect(unwrap({ data: { a: 1 }, response: new Response("{}", { status: 200 }) })).toEqual({ a: 1 });
  });
  it("throws ApiError with the API's code and Retry-After", () => {
    const res = new Response("{}", { status: 429, headers: { "retry-after": "30" } });
    try {
      unwrap({ error: { error: { code: "rate_limited", message: "slow down" } }, response: res });
      expect.unreachable();
    } catch (e) {
      expect(e).toBeInstanceOf(ApiError);
      expect((e as InstanceType<typeof ApiError>).code).toBe("rate_limited");
      expect((e as InstanceType<typeof ApiError>).status).toBe(429);
      expect((e as InstanceType<typeof ApiError>).retryAfter).toBe("30");
    }
  });
  it("sends a 401 to login", () => {
    expect(() => unwrap({ error: {}, response: new Response("{}", { status: 401 }) })).toThrow(/NEXT_REDIRECT/);
  });
  it("returns a credential check's 401 as an error (wrong password)", () => {
    expect(() => unwrap({ error: { error: { code: "invalid_credentials", message: "email or password is incorrect" } }, response: new Response("{}", { status: 401 }) }, { credentials: true }))
      .toThrow(ApiError);
  });
});
