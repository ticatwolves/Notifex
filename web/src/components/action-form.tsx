"use client";

import { useActionState, useEffect, useRef, useState, useTransition } from "react";
import { reauth } from "@/app/(auth)/actions";
import { empty, type FormState } from "@/lib/form-state";
import { Csrf, Field, Notice, Submit } from "./form";

type Action = (prev: FormState, form: FormData) => Promise<FormState>;

// ActionForm is the console's form for one server action (ADR-017 §2, §7):
// errors and success notices, the shown-once secret panel, an optional typed
// confirmation for destructive actions, and the re-auth step: when the API
// answers reauth_required it asks for the password, then re-submits.
export function ActionForm(props: {
  action: Action;
  csrf: string;
  children?: React.ReactNode;
  submit: string;
  tone?: "primary" | "danger" | "plain";
  confirm?: { label: string; expect: string };
  inline?: boolean;
  className?: string;
  // resultOnly keeps the component (and its last result, e.g. a shown-once
  // key) mounted after the object it acts on changed, without its controls.
  resultOnly?: boolean;
}) {
  const [state, run] = useActionState(props.action, empty);
  const [re, runReauth] = useActionState(reauth, empty);
  const [pending, startTransition] = useTransition();
  const form = useRef<HTMLFormElement>(null);
  const last = useRef<FormData | null>(null);
  const [typed, setTyped] = useState("");

  // Submitted in a transition rather than as a form action, so React doesn't
  // reset the fields: after a re-auth the same FormData runs again unchanged.
  function submit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const fd = new FormData(e.currentTarget);
    last.current = fd;
    startTransition(() => run(fd));
  }

  useEffect(() => {
    if (re.ok && last.current) {
      const fd = last.current;
      startTransition(() => run(fd));
    }
  }, [re, run]);

  // Clear the form after a success (a new app, an invitation sent, …).
  useEffect(() => {
    if (state.ok) {
      form.current?.reset();
      // Clearing the typed confirmation is part of the reset.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setTyped("");
    }
  }, [state]);

  const blocked = props.confirm ? typed !== props.confirm.expect : false;
  return (
    <div className={props.className}>
      <form ref={form} onSubmit={submit} hidden={props.resultOnly} className={props.inline ? "flex flex-wrap items-end gap-3" : "space-y-4"}>
        <Csrf token={props.csrf} />
        {props.children}
        {props.confirm ? (
          <div className="space-y-1">
            <label htmlFor="f-confirm" className="block text-sm font-medium">{props.confirm.label}</label>
            <input id="f-confirm" name="confirm" autoComplete="off" value={typed} onChange={(e) => setTyped(e.target.value)}
              className="block w-full rounded-xl border-2 border-border bg-panel-2 px-3.5 py-2.5 font-mono text-sm" />
          </div>
        ) : null}
        <Submit tone={props.tone} pending={pending} disabled={blocked}>{props.submit}</Submit>
      </form>
      {state.reauth && !re.ok ? (
        <form action={runReauth} className="mt-3 space-y-3 rounded-2xl border-2 border-warn/60 bg-panel-2 p-4">
          <Csrf token={props.csrf} />
          <p className="text-sm">Confirm your password to continue.</p>
          <Notice state={re} />
          <Field name="password" label="Password" type="password" autoComplete="current-password" required maxLength={128} />
          <Submit>Confirm</Submit>
        </form>
      ) : (
        <div className="mt-3"><Notice state={state} /></div>
      )}
      {state.oneTime ? <OneTime secret={state.oneTime} /> : null}
    </div>
  );
}

function OneTime({ secret }: { secret: { label: string; value: string } }) {
  const [copied, setCopied] = useState(false);
  return (
    <div role="status" className="mt-3 space-y-2 rounded-2xl border-2 border-ok/60 bg-panel-2 p-4">
      <p className="text-sm font-medium">{secret.label}</p>
      <p className="text-xs text-muted">Copy it now. Notifex stores only a hash and can&apos;t show it again.</p>
      <div className="flex items-center gap-2">
        <code className="block flex-1 overflow-x-auto rounded-xl border border-border bg-panel px-3 py-2 font-mono text-sm" aria-label="Secret value">{secret.value}</code>
        <button type="button" className="rounded-full bg-accent px-4 py-2 text-sm font-bold text-on-accent hover:brightness-110"
          onClick={async () => { await navigator.clipboard.writeText(secret.value); setCopied(true); }}>
          {copied ? "Copied" : "Copy"}
        </button>
      </div>
    </div>
  );
}
