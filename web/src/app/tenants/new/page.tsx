import { AppHeader } from "@/components/app-header";
import { csrfToken } from "@/server/csrf";
import { NewTenantForm } from "./form";

export const metadata = { title: "New tenant" };

export default async function NewTenant() {
  const csrf = await csrfToken();
  return (
    <>
      <AppHeader csrf={csrf} />
      <main className="mx-auto max-w-md p-8">
        <h1 className="text-3xl font-extrabold">New tenant</h1>
        <p className="mt-1 text-sm text-muted">You&apos;ll be its owner.</p>
        <div className="mt-6"><NewTenantForm csrf={csrf} /></div>
      </main>
    </>
  );
}
