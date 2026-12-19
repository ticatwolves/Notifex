"use server";

import { redirect } from "next/navigation";
import { api, unwrap } from "@/server/api";
import { verifyMutation } from "@/server/csrf";
import { slug } from "@/lib/slug";
import { failure, keep, str, type FormState } from "@/server/form";

export async function createTenant(_prev: FormState, form: FormData): Promise<FormState> {
  let id = "";
  try {
    await verifyMutation(form);
    const t = unwrap(await (await api()).POST("/v1/admin/tenants", { body: { name: str(form, "name"), slug: str(form, "slug") || slug(str(form, "name"), "-", "workspace") } }));
    id = t.id;
  } catch (e) {
    return keep(failure(e), form, "name", "slug");
  }
  redirect(`/t/${id}`);
}

export async function acceptInvitation(_prev: FormState, form: FormData): Promise<FormState> {
  try {
    await verifyMutation(form);
    unwrap(await (await api()).POST("/v1/invitations/accept", { body: { token: str(form, "token") } }));
  } catch (e) {
    return failure(e);
  }
  redirect("/");
}
