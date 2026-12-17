-- Checks a restored database (deploy/drills/restore-local.sh locally; the
-- same file against an RDS point-in-time restore in 8b,
-- docs/runbooks/drills.md). Prints a manifest to compare with the source's
-- and fails if the schema is dirty or row-level security is incomplete.
\set ON_ERROR_STOP on
\pset footer off
\pset tuples_only on
\pset format unaligned

\echo '== schema version'
SELECT 'schema_migrations ' || version || ' dirty=' || dirty FROM schema_migrations;

\echo '== rows per table (exact)'
SELECT format('rows %s %s', c.relname,
              (xpath('/row/n/text()', query_to_xml(format('SELECT count(*) AS n FROM %I.%I', n.nspname, c.relname), false, true, '')))[1]::text)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND NOT c.relispartition
ORDER BY c.relname;

\echo '== row-level security'
SELECT 'rls_tables ' || count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relrowsecurity;
SELECT 'policies ' || count(*) FROM pg_policies WHERE schemaname = 'public';

DO $$
DECLARE
  dirty_count int;
  unprotected text;
BEGIN
  SELECT count(*) INTO dirty_count FROM schema_migrations WHERE dirty;
  IF dirty_count > 0 THEN
    RAISE EXCEPTION 'restored schema is dirty';
  END IF;
  SELECT string_agg(c.relname, ', ') INTO unprotected
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped
  WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND NOT c.relispartition AND NOT c.relrowsecurity;
  IF unprotected IS NOT NULL THEN
    RAISE EXCEPTION 'tables with tenant_id but no row-level security after restore: %', unprotected;
  END IF;
END $$;
