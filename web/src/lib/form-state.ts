// FormState is what every server action returns to its form (useActionState).
// Shared by server actions and client forms; holds no secrets.
export type FormState = {
  ok?: boolean;
  message?: string; // success text
  error?: string; // failure text, shown in an alert
  reauth?: boolean; // the API wants a fresh password (ADR-011 §2)
  // values echoes non-secret fields after a failure: React resets a form
  // after its action runs, and these become the fields' defaults again.
  // Never passwords or tokens.
  values?: Record<string, string>;
  // oneTime is a secret shown once (a new API key). It travels only in this
  // action's response: never stored, cached or rendered after a reload.
  oneTime?: { label: string; value: string };
};

export const empty: FormState = {};
