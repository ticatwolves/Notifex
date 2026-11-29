"use server";

import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { OAUTH_COOKIE, oauthCookie } from "@/server/cookies";
import { api, unwrap } from "@/server/api";
import { verifyMutation } from "@/server/csrf";
import { failure, keep, raw, str, type FormState } from "@/server/form";
import { clearSession, setSession } from "@/server/session";
import { consoleBaseURL, oauthProviders, type Provider } from "@/server/config";
import { safeNext } from "@/lib/safe";

export async function login(_prev: FormState, form: FormData): Promise<FormState> {
  let next = "/";
  try {
    await verifyMutation(form);
    const s = unwrap(await (await api()).POST("/v1/auth/login", { body: { email: str(form, "email"), password: raw(form, "password") } }), { credentials: true });
    await setSession(s.token, s.expires_at);
    next = safeNext(str(form, "next"));
  } catch (e) {
    return keep(failure(e), form, "email");
  }
  redirect(next);
}

export async function logout(form: FormData): Promise<void> {
  await verifyMutation(form);
  try {
    await (await api()).POST("/v1/auth/logout");
  } finally {
    // Clear the cookie even if the API is unreachable: this browser is signed out.
    await clearSession();
  }
  redirect("/login");
}

export async function signup(_prev: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    unwrap(await (await api()).POST("/v1/auth/signup", {
      body: { email: str(form, "email"), password: raw(form, "password"), name: str(form, "name") || undefined },
    }));
    // The same answer whether or not the email exists (no enumeration).
    return { ok: true, message: "Check your email for a link to verify your address." };
  } catch (e) {
    return keep(failure(e), form, "email", "name");
  }
}

export async function verifyEmail(_prev: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    unwrap(await (await api()).POST("/v1/auth/verify-email", { body: { token: str(form, "token") } }));
    return { ok: true, message: "Your email is verified." };
  } catch (e) {
    return failure(e);
  }
}

export async function forgotPassword(_prev: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    unwrap(await (await api()).POST("/v1/auth/password/forgot", { body: { email: str(form, "email") } }));
    return { ok: true, message: "If an account uses that address, we've sent a link to reset its password." };
  } catch (e) {
    return keep(failure(e), form, "email");
  }
}

export async function resetPassword(_prev: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    unwrap(await (await api()).POST("/v1/auth/password/reset", { body: { token: str(form, "token"), password: raw(form, "password") } }));
    // A reset revokes every session; this browser's cookie is stale too.
    await clearSession();
    return { ok: true, message: "Your password is changed. Sign in with the new one." };
  } catch (e) {
    return failure(e);
  }
}

// startOAuth begins sign-in (or, with a session, linking) with a provider:
// the API returns the provider's URL bound to a single-use state.
export async function startOAuth(form: FormData): Promise<void> {
  await verifyMutation(form);
  const provider = str(form, "provider") as Provider;
  if (!oauthProviders().includes(provider)) redirect("/login?oauth_error=provider_not_enabled");
  const res = await (await api()).POST("/v1/auth/oauth/{provider}/authorize", {
    params: { path: { provider } },
    body: { redirect_uri: `${consoleBaseURL()}/oauth/callback/${provider}` },
  });
  if (!res.data) redirect(`/login?oauth_error=${encodeURIComponent((res.error as { error?: { code?: string } })?.error?.code ?? "failed")}`);
  (await cookies()).set(OAUTH_COOKIE, res.data.state, oauthCookie);
  redirect(res.data.authorization_url);
}

// reauth confirms the password for sensitive actions (ADR-011 §2); the
// form then re-submits the action that asked for it.
export async function reauth(_prev: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    unwrap(await (await api()).POST("/v1/auth/reauth", { body: { password: raw(form, "password") } }), { credentials: true });
    return { ok: true };
  } catch (e) {
    return failure(e);
  }
}
