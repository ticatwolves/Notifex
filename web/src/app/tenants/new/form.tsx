"use client";

import { useActionState } from "react";
import { Csrf, Field, Notice, Submit } from "@/components/form";
import { empty } from "@/lib/form-state";
import { createTenant } from "../actions";

export function NewTenantForm({ csrf }: { csrf: string }) {
  const [state, action] = useActionState(createTenant, empty);
  return (
    <form action={action} className="space-y-4">
      <Csrf token={csrf} />
      <Notice state={state} />
      <Field name="name" label="Name" required maxLength={200} defaultValue={state.values?.name} />
      <Field name="slug" label="Slug" required maxLength={63} defaultValue={state.values?.slug} pattern="[a-z0-9](?:[a-z0-9\-]{0,61}[a-z0-9])?"
        hint="Lowercase letters, digits and hyphens. Used in URLs; can't be changed later." />
      <Submit>Create tenant</Submit>
    </form>
  );
}
