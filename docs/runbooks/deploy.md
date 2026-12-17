# Deploying

How a deploy works, how to switch it on, and what to do when it fails
(ADR-019 slice 7). Workflows: `.github/workflows/deploy.yml` (build, then
staging, then prod) and `deploy-env.yml` (one environment);
`tf-plan.yml` plans Terraform changes on pull requests.

## What a deploy does

On a push to `main` (or a manual run):

1. **Build** the core and console images for linux/arm64 once, as OCI
   archives, and scan both with Trivy (CRITICAL/HIGH fail).
2. **Per environment** (staging, then prod), in the GitHub environment of
   the same name, with the apply role assumed through OIDC:
   1. push both images to that account's ECR with `skopeo`, keeping their
      digests; services are pinned to `repo@sha256:…`;
   2. `terraform apply` the migrate task definition **alone** (`-target`);
   3. run `migrate up` as a one-off ECS task (`deploy/ci/run-migrate.sh`);
      it must exit 0, and it refuses to run a task definition that doesn't
      carry the image being deployed;
   4. `terraform apply` everything with the new image digests; the plan is
      written to the job summary and applied as planned;
   5. wait until every service runs the new image
      (`deploy/ci/wait-services.sh`); a deployment the ECS circuit breaker
      fails is rolled back by ECS, and the job fails;
   6. smoke test through CloudFront (`deploy/ci/smoke.sh`): the api's
      `/readyz`, `/v1/whoami` with the smoke API key, the console's `/login`.
      Read-only: nothing is triggered.

Migrations are **forward-only**. A rollback reverts code, never the
schema, so every migration must be expand/contract (charter §4): the code
already running must work with the new schema.

## Switching it on (8b)

Once per account, an administrator applies `deploy/terraform/bootstrap`
with local state (see its README section in docs/10 §14). Then:

1. **GitHub environments** (repository settings → Environments). These are
   the guard on the admin apply role (threat model R19): the role trusts
   only `repo:<owner>/<repo>:environment:<env>`.
   - `staging`: deployment branches and tags → *Selected branches* → `main`.
   - `prod`: the same, plus **Required reviewers** (at least one person
     other than the author of most changes) and *Prevent self-review*.
   - Allow administrators to bypass: **off** for `prod`.
2. **Repository variables** (Settings → Secrets and variables → Actions →
   Variables). None of these are secret:
   - `DEPLOY_CONFIG`, JSON keyed by environment:
     ```json
     {
       "staging": {
         "apply_role_arn": "<bootstrap output apply_role_arn>",
         "plan_role_arn": "<bootstrap output plan_role_arn>",
         "state_bucket": "<bootstrap output state_bucket>",
         "tfvars": { "account_id": "…", "stage": "alpha", "domain": "…", "domain_zone_id": "…", "email_domain": "…", "route53_zone_id": "…" }
       },
       "prod": { "…": "…" }
     }
     ```
     `tfvars` holds every variable of `envs/<env>` except `core_image` and
     `web_image`, which the workflow passes.
   - `DEPLOY_ENABLED` = `true`, last.
3. **First apply by hand.** The workflow assumes the stack exists (it reads
   the cluster, subnets and security groups from the last apply).
   `deploy/8b/first-deploy.sh <env>` does it: it builds, scans and pushes
   a first pair of images, applies `envs/<env>` with their digests, runs
   the migrate task and waits for the services
   (docs/runbooks/phase-8b.md, step 5).
4. **Smoke tenant.** In the console, create a tenant `smoke` with one
   application and environment, issue an API key, and store it:
   `deploy/8b/smoke-key.sh <env>` reads it without echo, stores it in
   `notifex-<env>/deploy/smoke-api-key` and runs the smoke test. The key
   only authenticates; the smoke test triggers nothing.

## When a deploy fails

- **Image push or scan:** nothing changed in the account. Fix and re-run.
- **Migrate exits non-zero:** the services still run the previous images.
  The task's log is in CloudWatch, `/notifex/notifex-<env>/migrate`.
  - A transactional migration file rolled back as a whole; fix it (a new
    migration, never an edit to a shipped one) and deploy again.
  - A no-transaction file (`CREATE INDEX CONCURRENTLY`) that failed left
    the schema version where it was, not dirty. Rerunning drops the INVALID
    index it left and builds it again. If it failed on
    `lock_timeout` (15 minutes), a long-running transaction held it back:
    find it in `pg_stat_activity` and run again when it's gone.
  - `database is dirty at version N` should not happen (transactional
    files roll back as a whole). `cmd/migrate` deliberately has no
    `force`: inspect the schema, fix it, and set `schema_migrations` by
    hand with a second person reviewing.
- **Migrate still running at the job timeout (270 min):** the task keeps
  running in ECS. Let it finish (check `aws ecs describe-tasks`), then
  re-run the deploy; migrate is a no-op for what it already applied.
- **A service fails to stabilise:** ECS rolled it back to its previous
  revision; other services may already run the new image. That is safe
  only because the schema is expand/contract. Fix forward with a new
  commit; to roll everything back, revert the commit on `main` (the deploy
  then pins the previous images again).
- **Smoke test fails** after a successful rollout: the new images are live.
  Check the api's `/readyz` for which dependency is down, and CloudFront
  and WAF for blocks (WAF logs are in us-east-1). Revert on `main` if users
  are affected.

## Writing a migration that needs `CREATE INDEX CONCURRENTLY`

Indexes on large existing tables (R18). Put each index in its own file:

```sql
-- notifex:no-transaction
-- Why: speeds up …; the table is large, so the build is concurrent.
CREATE INDEX CONCURRENTLY IF NOT EXISTS notifications_foo_idx ON notifications (foo);
```

- The marker is the file's first line. The file holds exactly one
  statement: `CREATE [UNIQUE] INDEX CONCURRENTLY IF NOT EXISTS` or
  `DROP INDEX CONCURRENTLY IF EXISTS`, with an unquoted index name. The
  down file follows the same rules. `make test` refuses anything else
  (`TestShippedMigrationsAreWellFormed`).
- It runs outside a transaction with a 15-minute lock timeout and a 4-hour
  statement timeout; it blocks no writes while it builds.
- **Partitioned tables can't take it.** Build the index on each partition
  in its own no-transaction file, then, in a transactional file, create it
  `ON ONLY` the parent and `ALTER INDEX … ATTACH PARTITION` each one.
- A table created in the same release needs none of this: index it in the
  transactional file that creates it.
