import Link from "next/link";
import { notFound } from "next/navigation";
import { Empty, PageHeader, When } from "@/components/page";
import { ApiError, api, unwrap } from "@/server/api";
import { tenantView } from "@/server/tenant";

export const metadata = { title: "Audit log" };

// The tenant's audit trail, newest first (admin, owner). Ids are public ids;
// Notifex staff appear as "notifex" (ADR-011 slice 7).
export default async function Audit({ params, searchParams }: { params: Promise<{ tenant: string }>; searchParams: Promise<{ after?: string }> }) {
  const { tenant: tid } = await params;
  const { after } = await searchParams;
  const { tenant } = await tenantView(tid);
  let page;
  try {
    page = unwrap(await (await api()).GET("/v1/admin/tenants/{tenant_id}/audit-events", {
      params: { path: { tenant_id: tenant.id }, query: { limit: 50, after } },
    }));
  } catch (e) {
    if (e instanceof ApiError && e.status === 403) {
      return (
        <main>
          <PageHeader title="Audit log" />
          <Empty>Only admins and owners can read the audit log.</Empty>
        </main>
      );
    }
    if (e instanceof ApiError && e.status === 400) notFound(); // a bad cursor
    throw e;
  }
  return (
    <main>
      <PageHeader title="Audit log" description="Every change to this tenant's configuration, newest first." />
      {page.data.length === 0 ? <Empty>No events.</Empty> : (
        <div className="max-w-5xl overflow-x-auto rounded border border-border">
          <table className="w-full text-left text-sm">
            <caption className="sr-only">Audit events</caption>
            <thead className="bg-panel-2 text-xs uppercase tracking-wide text-muted">
              <tr><th scope="col" className="p-3">When</th><th scope="col" className="p-3">Who</th><th scope="col" className="p-3">Action</th><th scope="col" className="p-3">Object</th><th scope="col" className="p-3">Change</th></tr>
            </thead>
            <tbody className="divide-y divide-border bg-panel">
              {page.data.map((e) => (
                <tr key={e.id} className="align-top">
                  <td className="whitespace-nowrap p-3"><When at={e.created_at} /></td>
                  <td className="p-3"><span className="text-muted">{e.actor_type}</span> <span className="font-mono text-xs">{e.actor_id}</span></td>
                  <td className="p-3 font-mono text-xs">{e.action}</td>
                  <td className="p-3 font-mono text-xs">{e.entity_id}</td>
                  <td className="p-3">
                    {e.before || e.after ? (
                      <details>
                        <summary className="cursor-pointer text-accent">Show</summary>
                        <pre className="mt-2 max-w-md overflow-x-auto whitespace-pre-wrap text-xs">{JSON.stringify({ before: e.before ?? undefined, after: e.after ?? undefined }, null, 2)}</pre>
                      </details>
                    ) : <span className="text-muted">—</span>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <div className="mt-4 flex gap-4 text-sm">
        {after ? <Link href={`/t/${tenant.id}/audit`} className="text-accent underline underline-offset-2">Newest</Link> : null}
        {page.next_cursor ? <Link href={`/t/${tenant.id}/audit?after=${encodeURIComponent(page.next_cursor)}`} className="text-accent underline underline-offset-2">Older</Link> : null}
      </div>
    </main>
  );
}
