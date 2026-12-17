# Rotating generated secrets

Covers the secrets Terraform generates (ADR-019 slice 5): the three database
logins, the API-key pepper and the recipient hash key. Their values are
written to Secrets Manager write-only, so no plan, state file or log ever
holds them; a version number in `secret_versions` is all Terraform keeps.

OAuth client secrets are set by hand (Secrets Manager console or CLI) and
rotated with the provider's app settings. The RDS master password is managed
and rotated by RDS.

## Database logins (`db/app-login`, `db/system-login`, `db/scheduler-login`)

Existing connections keep working through a rotation; only new connections
use the new password. Between steps 1 and 2 a task that starts (a deploy,
autoscaling, a crash) fails to connect, so do the steps back to back and not
during a deploy.

1. In `envs/<env>/terraform.tfvars` (or the CI variable), bump the login's
   version, e.g. `secret_versions = { "db/app-login" = 2 }`, and apply. A new
   random password is written to the secret.
2. Run the migrate task (`migrate up`). With `MIGRATE_MANAGE_ROLES` it sets
   every login's password from its secret (as a SCRAM verifier) and is
   otherwise a no-op.
3. Force a new deployment of the services that use the login (app and
   system: api, dispatcher; scheduler login: scheduler), so every task picks
   up the new password.

Check: each service's `/readyz` reports `postgres` (and `postgres_system`)
healthy; the migrate log has `database login ensured` for each login.

If migrate reports that a login is "also a member of" another role granted by
another role, a human granted it: revoke it as that grantor, then rerun.

## API-key pepper (`app/api-key-pepper`)

Rotating it invalidates every API key (they are stored as HMACs under it).
Don't, unless it has leaked; then treat it as an incident: rotate, redeploy
the api, and tell every tenant to issue new keys.

## Recipient hash key (`app/recipient-hash-key`)

Used for daily SMS limits and recipient lookups by hash. Rotating it resets
those per-recipient counters for the day and breaks lookups of older hashes.
Rotate only if it has leaked: bump, apply, redeploy the api and scheduler.
