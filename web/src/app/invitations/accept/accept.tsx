"use client";

import { useActionState, useEffect, useState } from "react";
import Link from "next/link";
import { Csrf, Notice, Submit } from "@/components/form";
import { empty } from "@/lib/form-state";
import { acceptInvitation } from "@/app/tenants/actions";

const KEY = "nfx_invitation";

// The token arrives in #token=…; it's kept in this tab's sessionStorage while
// the user signs in or signs up, and removed when the form is submitted.
export function Accept({ csrf, signedIn }: { csrf: string; signedIn: boolean }) {
  const [token, setToken] = useState<string | null | undefined>(undefined);
  const [state, action] = useActionState(acceptInvitation, empty);
  useEffect(() => {
    const fromHash = new URLSearchParams(window.location.hash.slice(1)).get("token");
    if (fromHash) {
      sessionStorage.setItem(KEY, fromHash);
      window.history.replaceState(null, "", window.location.pathname);
    }
    // The fragment and sessionStorage exist only in the browser, after mount.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setToken(sessionStorage.getItem(KEY));
  }, []);
  if (token === undefined) return <p className="text-sm text-muted">Checking the link…</p>;
  if (!token) return <Notice state={{ error: "This link is incomplete. Open the link from the email again." }} />;
  if (!signedIn)
    return (
      <div className="space-y-3 text-sm">
        <p>Sign in with the invited email address to accept. New to Notifex? Create an account with that address first.</p>
        <p className="flex gap-4">
          <Link href="/login?next=/invitations/accept" className="text-accent underline underline-offset-2">Sign in</Link>
          <Link href="/signup" className="text-accent underline underline-offset-2">Create an account</Link>
        </p>
      </div>
    );
  return (
    // The token is single use: forget it once submitted (a failed attempt can
    // be retried from the email link).
    <form action={action} onSubmit={() => sessionStorage.removeItem(KEY)} className="space-y-4">
      <Csrf token={csrf} />
      <input type="hidden" name="token" value={token} />
      <Notice state={state} />
      <Submit>Accept invitation</Submit>
    </form>
  );
}
