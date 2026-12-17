import Link from "next/link";
import { AuthCard } from "@/components/auth-card";
import { Csrf, Notice } from "@/components/form";
import { csrfToken } from "@/server/csrf";
import { oauthProviders } from "@/server/config";
import { LoginForm } from "../forms";
import { startOAuth } from "../actions";

export const metadata = { title: "Sign in" };

const names = { google: "Google", microsoft: "Microsoft", github: "GitHub" } as const;

const oauthErrors: Record<string, string> = {
  email_not_verified: "That provider hasn't verified your email. Sign in another way, then link it from your account.",
  link_required: "An account with that email exists. Sign in to it, then link the provider from your account.",
  provider_not_enabled: "That sign-in provider isn't enabled.",
  state_mismatch: "That sign-in didn't start in this browser, or it expired. Start again from here.",
  denied: "Sign-in was cancelled at the provider.",
};

export default async function Login({ searchParams }: { searchParams: Promise<{ next?: string; expired?: string; oauth_error?: string }> }) {
  const sp = await searchParams;
  const csrf = await csrfToken();
  const providers = oauthProviders();
  return (
    <AuthCard
      title="Sign in to Notifex"
      footer={
        <>
          <p><Link href="/forgot-password" className="text-accent underline underline-offset-2">Forgot your password?</Link></p>
          <p>New here? <Link href="/signup" className="text-accent underline underline-offset-2">Create an account</Link></p>
        </>
      }
    >
      {sp.expired ? <p role="status" className="rounded-2xl border border-warn/40 bg-panel p-3 text-sm">Your session ended. Sign in again.</p> : null}
      {sp.oauth_error ? <Notice state={{ error: oauthErrors[sp.oauth_error] ?? "Sign-in with that provider failed. Try again." }} /> : null}
      <LoginForm csrf={csrf} next={sp.next ?? "/"} />
      {providers.length > 0 ? (
        <div className="space-y-2 border-t border-border pt-4">
          {providers.map((p) => (
            <form key={p} action={startOAuth}>
              <Csrf token={csrf} />
              <input type="hidden" name="provider" value={p} />
              <button type="submit" className="w-full rounded-2xl border border-border bg-panel-2 px-4 py-2 text-sm hover:bg-panel">
                Continue with {names[p]}
              </button>
            </form>
          ))}
        </div>
      ) : null}
    </AuthCard>
  );
}
