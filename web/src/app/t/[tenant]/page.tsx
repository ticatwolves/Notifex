import { api, found } from "@/server/api";

export const metadata = { title: "Overview" };

export default async function TenantOverview({ params }: { params: Promise<{ tenant: string }> }) {
  const { tenant } = await params;
  const t = await (await api()).GET("/v1/admin/tenants/{tenant_id}", { params: { path: { tenant_id: tenant } } }).then(found);
  return (
    <main>
      <h1 className="text-xl font-semibold">{t.name}</h1>
      <dl className="mt-6 grid max-w-lg grid-cols-[10rem_1fr] gap-y-2 text-sm">
        <dt className="text-muted">Slug</dt><dd className="font-mono">{t.slug}</dd>
        <dt className="text-muted">Plan</dt><dd>{t.plan}</dd>
        <dt className="text-muted">Status</dt><dd>{t.status}</dd>
        <dt className="text-muted">Created</dt><dd><time dateTime={t.created_at} title={t.created_at}>{t.created_at.slice(0, 10)}</time></dd>
      </dl>
      {t.sandbox ? (
        <p role="status" className="mt-6 max-w-lg rounded border border-warn/40 bg-panel p-4 text-sm">
          This tenant is in sandbox mode until Notifex lifts it.
        </p>
      ) : null}
    </main>
  );
}
