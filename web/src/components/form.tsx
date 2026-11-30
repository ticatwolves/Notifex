"use client";

import { useId } from "react";
import { useFormStatus } from "react-dom";
import { CSRF_FIELD } from "@/server/cookies";

// Small accessible form primitives (ADR-017 §6): labels tied to inputs,
// errors announced, pending state on submit.

export function Csrf({ token }: { token: string }) {
  return <input type="hidden" name={CSRF_FIELD} value={token} />;
}

export function Field(props: {
  name: string;
  label: string;
  type?: string;
  autoComplete?: string;
  required?: boolean;
  defaultValue?: string;
  hint?: string;
  minLength?: number;
  maxLength?: number;
  pattern?: string;
}) {
  // Unique per instance: a page can hold several forms with the same field names.
  const id = `f-${props.name}-${useId().replace(/[^a-zA-Z0-9_-]/g, "")}`;
  return (
    <div className="space-y-1">
      <label htmlFor={id} className="block text-sm font-medium">
        {props.label}
      </label>
      <input
        id={id}
        name={props.name}
        type={props.type ?? "text"}
        autoComplete={props.autoComplete}
        required={props.required}
        defaultValue={props.defaultValue}
        minLength={props.minLength}
        maxLength={props.maxLength}
        pattern={props.pattern}
        aria-describedby={props.hint ? `${id}-hint` : undefined}
        className="block w-full rounded border border-border bg-panel-2 px-3 py-2 text-sm text-fg placeholder:text-muted focus:border-accent"
      />
      {props.hint ? (
        <p id={`${id}-hint`} className="text-xs text-muted">
          {props.hint}
        </p>
      ) : null}
    </div>
  );
}

export function Submit({ children, tone = "primary", pending: forced, disabled }: {
  children: React.ReactNode;
  tone?: "primary" | "danger" | "plain";
  pending?: boolean; // for forms submitted in a transition (useFormStatus can't see them)
  disabled?: boolean;
}) {
  const status = useFormStatus();
  const pending = forced ?? status.pending;
  const tones = {
    primary: "bg-accent text-bg hover:bg-accent/90",
    danger: "bg-bad text-bg hover:bg-bad/90",
    plain: "border border-border bg-panel-2 text-fg hover:bg-panel",
  };
  return (
    <button
      type="submit"
      disabled={pending || disabled}
      className={`inline-flex items-center justify-center rounded px-4 py-2 text-sm font-medium disabled:opacity-60 ${tones[tone]}`}
    >
      {pending ? "Working…" : children}
    </button>
  );
}

export function Notice({ state }: { state: { error?: string; message?: string } }) {
  if (state.error)
    return (
      <p role="alert" className="rounded border border-bad/50 bg-panel p-3 text-sm">
        {state.error}
      </p>
    );
  if (state.message)
    return (
      <p role="status" className="rounded border border-ok/50 bg-panel p-3 text-sm">
        {state.message}
      </p>
    );
  return null;
}
