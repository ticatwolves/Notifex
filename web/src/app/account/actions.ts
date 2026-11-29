"use server";

import { revalidatePath } from "next/cache";
import { api, unwrap } from "@/server/api";
import { verifyMutation } from "@/server/csrf";
import { failure, str, type FormState } from "@/server/form";

export async function revokeSession(_prev: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    unwrap(await (await api()).DELETE("/v1/me/sessions/{session_id}", { params: { path: { session_id: str(form, "session_id") } } }));
    revalidatePath("/account");
    return { ok: true, message: "Signed out that session." };
  } catch (e) {
    return failure(e);
  }
}

export async function unlinkIdentity(_prev: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    const provider = str(form, "provider") as "google" | "microsoft" | "github";
    unwrap(await (await api()).DELETE("/v1/me/identities/{provider}", { params: { path: { provider } } }));
    revalidatePath("/account");
    return { ok: true, message: "Unlinked." };
  } catch (e) {
    return failure(e);
  }
}
