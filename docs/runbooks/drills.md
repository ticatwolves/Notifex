# Drills: failover and restore

The two drills the stage gates need (charter §5; docs/07 "Failover";
ADR-008; ADR-019 slice 8). Both have a local version, run in 8a against
the compose stack, and an AWS version for staging in 8b. Record every run
in `docs/perf/YYYY-MM-DD-<drill>.md` with the commit, the timings and the
pass/fail of each criterion.

## Failover under load

**Pass criteria** (the pre-launch gate in ADR-008):
- accepts recover within 2 minutes of each event;
- every trigger is eventually accepted when retried with the same
  Idempotency-Key, as the SDKs do, and makes exactly one run;
- zero lost notifications: every one is sent once dispatch drains;
- zero duplicate billing: one usage record per billable notification.

### Local (`make drill-failover`)

`deploy/drills/failover-local.sh` runs `k6/failover.js` (20 triggers/s for
5 minutes, SDK-style retries for up to 3 minutes per trigger) and:

| at | event | stands in for |
|---|---|---|
| 60 s | `docker compose restart postgres` | an RDS Multi-AZ failover (connections drop, the server comes back) |
| 120 s | SIGKILL the dispatcher, start it 5 s later | a crashed or Spot-interrupted dispatcher task |
| 180 s | SIGKILL the api, start it again | an api task lost mid-request (crash after commit) |

It then waits for dispatch to drain and checks all four criteria
(`k6/verify.sql`, runs against accepted triggers). A local Postgres restart
takes seconds, against 1–2 minutes for RDS (a DNS change), so the local
drill proves the behaviour, not the AWS timings.

### Staging (8b)

Prerequisites: `stage = "prod"` or `"ga"` in staging's tfvars (Multi-AZ),
at least 2 tasks per service, the smoke tenant, and a k6 runner that can
reach `api.<staging domain>` (k6 from a workstation is enough at 20/s).

1. Read the smoke tenant's key into `SMOKE_KEY` (from
   `notifex-staging/deploy/smoke-api-key`), then start the retrying load
   against staging:
   ```bash
   k6 run -e BASE_URL=https://api.<staging-domain> -e API_KEYS="$SMOKE_KEY" -e EMAIL_TO=success@simulator.amazonses.com -e WORKFLOW=load_email -e RATE=20 -e DURATION=15m k6/failover.js
   ```
   Vendors are live in staging: the k6 scripts refuse a non-local
   `BASE_URL` without `EMAIL_TO` (an SES mailbox simulator address), and
   send no phone number unless `PHONE_TO` is set.
   `deploy/8b/drill-failover.sh staging` runs steps 1–3 and records the
   timings (docs/runbooks/phase-8b.md, step 10).
2. After 2 minutes, force a failover and time it:
   ```bash
   aws rds reboot-db-instance --db-instance-identifier notifex-staging --force-failover
   aws rds wait db-instance-available --db-instance-identifier notifex-staging
   ```
3. After it recovers, stop one dispatcher task and one api task:
   ```bash
   aws ecs list-tasks --cluster notifex-staging --service-name dispatcher
   aws ecs stop-task --cluster notifex-staging --task <task-arn> --reason "failover drill"
   ```
   Spot interruptions: the dispatcher runs mostly on Fargate Spot; a stop
   with `stopTimeout` 45 s is what a Spot interruption sends (SIGTERM,
   then SIGKILL).
4. When k6 finishes, wait for dispatch to drain (the `ApproximateAgeOfOldestMessage`
   alarm clears; no notification in `queued`/`sending`), then run
   `k6/verify.sql` and `k6/pipeline.sql` against staging's database through
   the tunnel, for the smoke tenant and the drill's start time:
   `deploy/8b/psql.sh staging system -v slug=smoke -v since='<start, UTC>' -f k6/verify.sql`
   (open `deploy/8b/db-tunnel.sh staging` first; see phase-8b.md step 6).
5. Record: failover duration, the k6 error window, accept recovery time,
   drain time, and the four criteria.

## Backup and restore

**Pass criteria:** the copy has the same rows per table, the same schema
version (not dirty) and row-level security on every tenant table; the
services' migrate accepts it as current. No RTO or RPO target is set yet
(an open item before Stage 3): record the measured restore time and the
restore point, and set the targets from them.

### Local (`make drill-restore`)

`deploy/drills/restore-local.sh` takes a manifest of the source
(`deploy/drills/restore-check.sql`), dumps it, restores it into a scratch
database on the same server, compares the manifests, runs `migrate version`
and `migrate up` against the copy, and drops the scratch database
(`KEEP_RESTORE=1` keeps it). Run it while the stack is idle: writes during
the dump make the manifests differ.

### Staging (8b): point-in-time restore

1. Note the time to restore to (a few minutes ago) and restore to a new
   instance in the same subnet group and security group:
   ```bash
   aws rds restore-db-instance-to-point-in-time \
     --source-db-instance-identifier notifex-staging \
     --target-db-instance-identifier notifex-staging-restore-drill \
     --restore-time <UTC time> \
     --db-subnet-group-name <from the instance> --vpc-security-group-ids <db security group> \
     --no-publicly-accessible --no-multi-az
   aws rds wait db-instance-available --db-instance-identifier notifex-staging-restore-drill
   ```
   The restored instance is encrypted with the same KMS key and keeps the
   roles and passwords of the source.
2. Run `deploy/drills/restore-check.sql` against the source and the copy
   through two tunnels (phase-8b.md step 6), and compare. Expect
   differences only in rows written after the restore time:
   ```bash
   deploy/8b/db-tunnel.sh staging                       # terminal 1: the source on 15432
   TUNNEL_PORT=15433 TUNNEL_DB_HOST=<copy endpoint> deploy/8b/db-tunnel.sh staging   # terminal 2
   deploy/8b/psql.sh staging system -f deploy/drills/restore-check.sql >deploy/8b/out/source.txt
   TUNNEL_PORT=15433 deploy/8b/psql.sh staging system -f deploy/drills/restore-check.sql >deploy/8b/out/copy.txt
   ```
   The copy keeps the source's logins and passwords, and its security
   group, so the tunnel can reach it.
3. Check the data is readable by the application, not only present: start
   one api task against the copy (a one-off task definition revision whose
   `DATABASE_URL` and `DATABASE_SYSTEM_URL` name the restored instance's
   host) and call `/v1/whoami` with the smoke
   key; tenant data keys decrypt through KMS, so this also proves the
   key grants.
4. Delete the drill instance (it is not covered by Terraform):
   ```bash
   aws rds delete-db-instance --db-instance-identifier notifex-staging-restore-drill --skip-final-snapshot
   ```
5. Record: restore duration (the RTO floor), the restore point (RPO), and
   the checks.
