import "server-only";
import { unstable_rethrow } from "next/navigation";
import { ApiError } from "./api";
import { CSRFError } from "./csrf";

import type { FormState } from "@/lib/form-state";

export type { FormState };

// failure turns an exception into form state. Redirects (and other Next
// control flow) pass through; unknown errors never leak details.
export function failure(e: unknown): FormState {
  unstable_rethrow(e);
  if (e instanceof CSRFError) return { error: "This form expired. Reload the page and try again." };
  if (e instanceof ApiError) {
    if (e.code === "reauth_required") return { reauth: true, error: "Confirm your password to continue." };
    if (e.status === 429) {
      const wait = e.retryAfter ? ` Try again in ${e.retryAfter} seconds.` : " Try again shortly.";
      return { error: (e.code === "account_locked" ? "Too many attempts." : "Too many requests.") + wait };
    }
    // API messages are written for end users and never echo input values.
    return { error: e.message };
  }
  console.error("form action failed", e instanceof Error ? e.name : typeof e);
  return { error: "Something went wrong. Try again." };
}

// str reads a form field as a trimmed string ("" when absent).
export function str(form: FormData, name: string): string {
  const v = form.get(name);
  return typeof v === "string" ? v.trim() : "";
}

// raw reads a field without trimming (passwords).
export function raw(form: FormData, name: string): string {
  const v = form.get(name);
  return typeof v === "string" ? v : "";
}

// keep returns state with the named non-secret fields echoed back.
export function keep(state: FormState, form: FormData, ...names: string[]): FormState {
  const values: Record<string, string> = {};
  for (const n of names) values[n] = str(form, n);
  return { ...state, values };
}
