"use client";

import { useActionState } from "react";
import { Csrf, Notice, Submit } from "@/components/form";
import { empty } from "@/lib/form-state";
import { revokeSession, unlinkIdentity } from "./actions";

export function RevokeSession({ csrf, id }: { csrf: string; id: string }) {
  const [state, action] = useActionState(revokeSession, empty);
  return (
    <form action={action} className="flex items-center gap-3">
      <Csrf token={csrf} />
      <input type="hidden" name="session_id" value={id} />
      <Submit tone="plain">Sign out</Submit>
      {state.error ? <Notice state={state} /> : null}
    </form>
  );
}

export function Unlink({ csrf, provider }: { csrf: string; provider: string }) {
  const [state, action] = useActionState(unlinkIdentity, empty);
  return (
    <form action={action} className="flex items-center gap-3">
      <Csrf token={csrf} />
      <input type="hidden" name="provider" value={provider} />
      <Submit tone="plain">Unlink</Submit>
      {state.error ? <Notice state={state} /> : null}
    </form>
  );
}
