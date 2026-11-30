import { cookies } from "next/headers";
import { NextResponse, type NextRequest } from "next/server";
import { api } from "@/server/api";
import { OAUTH_COOKIE, SESSION_COOKIE, sessionCookie } from "@/server/cookies";
import { consoleBaseURL, oauthProviders, type Provider } from "@/server/config";
import { sameState } from "@/lib/safe";

// The provider redirects the browser here with ?code&state. The state must
// match the cookie set when this browser started the flow (login CSRF), then
// the API verifies everything else (PKCE, nonce, single use; ADR-011 §3).
// With a session the API links the identity instead of logging in.

function go(path: string): NextResponse {
  const res = NextResponse.redirect(new URL(path, consoleBaseURL()));
  res.cookies.delete({ name: OAUTH_COOKIE, path: "/", secure: true });
  return res;
}

export async function GET(request: NextRequest, ctx: { params: Promise<{ provider: string }> }) {
  const { provider } = await ctx.params;
  const jar = await cookies();
  const linking = Boolean(jar.get(SESSION_COOKIE)?.value);
  const fail = (code: string) => go(linking ? `/account?link_error=${code}` : `/login?oauth_error=${code}`);

  if (!oauthProviders().includes(provider as Provider)) return fail("provider_not_enabled");
  const q = request.nextUrl.searchParams;
  if (q.get("error")) return fail("denied"); // the user declined at the provider
  const code = q.get("code");
  const state = q.get("state");
  if (!code || !sameState(jar.get(OAUTH_COOKIE)?.value, state)) return fail("state_mismatch");

  const res = await (await api()).POST("/v1/auth/oauth/{provider}/callback", {
    params: { path: { provider: provider as Provider } },
    body: { code, state: state! },
  });
  if (res.response.status === 204) return go(`/account?linked=${provider}`);
  if (!res.data) {
    const errCode = (res.error as { error?: { code?: string } } | undefined)?.error?.code ?? "failed";
    return fail(encodeURIComponent(errCode));
  }
  const out = go("/");
  out.cookies.set(SESSION_COOKIE, res.data.token, { ...sessionCookie, expires: new Date(res.data.expires_at) });
  return out;
}
