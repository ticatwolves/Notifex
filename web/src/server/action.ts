import "server-only";
import { verifyMutation } from "./csrf";

// guarded runs a server action body after the CSRF checks (ADR-017 §2).
// Every action that changes state goes through it.
export async function guarded<T>(form: FormData, body: () => Promise<T>): Promise<T> {
  await verifyMutation(form);
  return body();
}
