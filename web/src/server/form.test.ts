import { describe, expect, it, vi } from "vitest";

vi.mock("next/navigation", () => ({
  unstable_rethrow: (e: unknown) => {
    if (e instanceof Error && e.message === "NEXT_REDIRECT") throw e;
  },
  redirect: () => {
    throw new Error("NEXT_REDIRECT");
  },
  notFound: () => {
    throw new Error("NEXT_NOT_FOUND");
  },
}));
vi.mock("next/headers", () => ({ cookies: async () => ({ get: () => undefined }), headers: async () => new Headers() }));

const { failure, keep } = await import("./form");
const { ApiError } = await import("./api");
const { CSRFError } = await import("./csrf");

describe("failure", () => {
  it("explains an expired form", () => {
    expect(failure(new CSRFError("token mismatch"))).toEqual({ error: "This form expired. Reload the page and try again." });
  });
  it("asks for the password on reauth_required", () => {
    expect(failure(new ApiError(403, "reauth_required", "confirm"))).toMatchObject({ reauth: true });
  });
  it("turns 429 into a wait message with Retry-After", () => {
    expect(failure(new ApiError(429, "rate_limited", "x", "30")).error).toBe("Too many requests. Try again in 30 seconds.");
    expect(failure(new ApiError(429, "account_locked", "x")).error).toBe("Too many attempts. Try again shortly.");
  });
  it("shows the API's own message for other API errors", () => {
    expect(failure(new ApiError(409, "conflict", "slug is taken")).error).toBe("slug is taken");
  });
  it("never leaks unknown errors", () => {
    expect(failure(new Error("db password is hunter2")).error).toBe("Something went wrong. Try again.");
  });
  it("lets redirects through", () => {
    expect(() => failure(new Error("NEXT_REDIRECT"))).toThrow("NEXT_REDIRECT");
  });
});

describe("keep", () => {
  it("echoes only the named fields, trimmed", () => {
    const f = new FormData();
    f.set("email", "  a@b.test ");
    f.set("password", "secret-secret");
    expect(keep({ error: "x" }, f, "email")).toEqual({ error: "x", values: { email: "a@b.test" } });
  });
});
