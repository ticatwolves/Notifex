"use client";

import { useActionState, useEffect, useState } from "react";
import Link from "next/link";
import { Csrf, Field, Notice, Submit } from "@/components/form";
import { forgotPassword, login, resetPassword, signup, verifyEmail } from "./actions";
import { empty } from "@/lib/form-state";


export function LoginForm({ csrf, next }: { csrf: string; next: string }) {
  const [state, action] = useActionState(login, empty);
  return (
    <form action={action} className="space-y-4">
      <Csrf token={csrf} />
      <input type="hidden" name="next" value={next} />
      <Notice state={state} />
      <Field name="email" label="Email" type="email" autoComplete="email" required defaultValue={state.values?.email} />
      <Field name="password" label="Password" type="password" autoComplete="current-password" required maxLength={128} />
      <Submit>Sign in</Submit>
    </form>
  );
}

export function SignupForm({ csrf }: { csrf: string }) {
  const [state, action] = useActionState(signup, empty);
  if (state.ok) return <Notice state={state} />;
  return (
    <form action={action} className="space-y-4">
      <Csrf token={csrf} />
      <Notice state={state} />
      <Field name="name" label="Name" autoComplete="name" maxLength={200} defaultValue={state.values?.name} />
      <Field name="email" label="Email" type="email" autoComplete="email" required defaultValue={state.values?.email} />
      <Field name="password" label="Password" type="password" autoComplete="new-password" required minLength={12} maxLength={128}
        hint="At least 12 characters. Avoid common passwords." />
      <Submit>Create account</Submit>
    </form>
  );
}

export function ForgotForm({ csrf }: { csrf: string }) {
  const [state, action] = useActionState(forgotPassword, empty);
  if (state.ok) return <Notice state={state} />;
  return (
    <form action={action} className="space-y-4">
      <Csrf token={csrf} />
      <Notice state={state} />
      <Field name="email" label="Email" type="email" autoComplete="email" required defaultValue={state.values?.email} />
      <Submit>Send reset link</Submit>
    </form>
  );
}

// useFragmentToken reads #token=… once, then removes it from the address bar
// and history so it isn't left behind (emailed tokens never reach servers in
// URLs or logs: ADR-011, threat model B2).
function useFragmentToken(): string | null | undefined {
  const [token, setToken] = useState<string | null | undefined>(undefined);
  useEffect(() => {
    const t = new URLSearchParams(window.location.hash.slice(1)).get("token");
    if (t) window.history.replaceState(null, "", window.location.pathname);
    // Reading the fragment is only possible after mount (it never reaches the server).
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setToken(t);
  }, []);
  return token;
}

export function VerifyEmail({ csrf }: { csrf: string }) {
  const token = useFragmentToken();
  const [state, action] = useActionState(verifyEmail, empty);
  if (token === undefined) return <p className="text-sm text-muted">Checking the link…</p>;
  if (!token) return <Notice state={{ error: "This link is incomplete. Open the link from the email again." }} />;
  if (state.ok)
    return (
      <>
        <Notice state={state} />
        <Link href="/" className="text-sm text-accent underline underline-offset-2">Continue to Notifex</Link>
      </>
    );
  return (
    <form action={action} className="space-y-4">
      <Csrf token={csrf} />
      <input type="hidden" name="token" value={token} />
      <Notice state={state} />
      <Submit>Verify my email</Submit>
    </form>
  );
}

export function ResetPassword({ csrf }: { csrf: string }) {
  const token = useFragmentToken();
  const [state, action] = useActionState(resetPassword, empty);
  if (token === undefined) return <p className="text-sm text-muted">Checking the link…</p>;
  if (!token) return <Notice state={{ error: "This link is incomplete. Request a new one." }} />;
  if (state.ok)
    return (
      <>
        <Notice state={state} />
        <Link href="/login" className="text-sm text-accent underline underline-offset-2">Sign in</Link>
      </>
    );
  return (
    <form action={action} className="space-y-4">
      <Csrf token={csrf} />
      <input type="hidden" name="token" value={token} />
      <Notice state={state} />
      <Field name="password" label="New password" type="password" autoComplete="new-password" required minLength={12} maxLength={128}
        hint="At least 12 characters. Every other session is signed out." />
      <Submit>Change password</Submit>
    </form>
  );
}
