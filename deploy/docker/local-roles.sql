-- Local only: login roles for row-level security (ADR-019 §5). Runs after
-- migrations, which create the NOLOGIN groups notifex_app and
-- notifex_system. Deployed logins come from Terraform with generated
-- passwords; these fixed values are for the throwaway compose database.
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'notifex_app_local') THEN
    CREATE ROLE notifex_app_local LOGIN PASSWORD 'notifex' IN ROLE notifex_app;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'notifex_system_local') THEN
    CREATE ROLE notifex_system_local LOGIN PASSWORD 'notifex' IN ROLE notifex_system;
  END IF;
END
$$;
