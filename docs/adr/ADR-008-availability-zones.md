# ADR-008 — Region and availability zones: ap-south-1, multi-AZ-ready from day one, single-AZ data tier until prod

- **Status:** Accepted (2026-11-27)
- **Decider:** Shobhit

## Decision
- **Region:** single region **ap-south-1 (Mumbai)** for v1 (decided). Per-tenant data residency (EU etc.) is out of scope for v1; the cell model in docs/10 §13 is the future path.
- **AZs:** build network and compute **multi-AZ from the first Terraform apply**; run the **database single-AZ** until before production launch. Going fully multi-AZ is then a reviewed variable flip, not a re-architecture.

## Why not literally "single AZ for everything"
- An **ALB requires subnets in at least two AZs**, so the VPC needs 2 AZs regardless.
- Spreading ECS tasks across two private subnets costs nothing extra.
- **SQS is regional and multi-AZ inherently** (ADR-004).
- What actually costs money is **RDS Multi-AZ (~2× instance cost)** and **per-AZ NAT**; only those are deferred.

## Shape per stage
| Component | Alpha / pre-prod | Production (before launch) |
|---|---|---|
| VPC | 2 AZs (3rd reserved in CIDR plan) | 2–3 AZs |
| ALB | 2 AZs | 2–3 AZs |
| ECS (api, dispatcher, web, mcp, scheduler) | spread across 2 AZs (1 task each is fine) | ≥ 2 tasks per service, AZ-spread (scheduler: leader-elected) |
| RDS | `multi_az = false` | `multi_az = true` |
| NAT | single fck-nat | NAT Gateway per AZ (or regional NAT; evaluate) |
| SQS | regional (multi-AZ) | same |
| PgBouncer | 1 task | 2 tasks, AZ-spread |

Terraform: `var.stage` drives `rds.multi_az`, `nat.mode`, `ecs.min_tasks`.

## Is the flip quick? Yes, with caveats
- `multi_az = true` on an existing RDS instance is an **in-place modification** (AWS snapshots it and builds the standby). No data migration, but expect elevated I/O latency during conversion; apply it in a maintenance window.
- The **application must already handle failover**, and this is built from day one:
  - DB failover takes roughly 1–2 minutes (DNS flip); the pool and PgBouncer must reconnect; no pinned IPs.
  - Accept path during failover returns `503` + `Retry-After`; SDKs retry with the same idempotency key.
  - Dispatcher: claims fail, SQS messages become visible again after the timeout, and work resumes.
  - Outbox relay resumes from unpublished rows.
- **Pre-launch gate:** forced failover (`reboot --force-failover`) under k6 load in staging, verifying zero lost notifications, no duplicate billing, and accept-path recovery under 2 minutes.

## Consequences / follow-ups
- docs/10 §1, §4, §5, §13 updated; add the failover drill to docs/07 and the GA gates in ENGINEERING_CHARTER.

## Amendment (2026-12-16, ADR-019 slice 6): CloudFront's us-east-1 resources
The edge is CloudFront with WAF in front of an internal ALB. CloudFront accepts certificates and WAF web ACLs only from us-east-1, so a narrow exception applies:
- **In us-east-1:** the CloudFront certificate (ACM), the WAF web ACL (CLOUDFRONT scope), its log group and the CMK that encrypts it. Configuration only, plus the WAF logs below.
- **WAF logs** keep only blocked and counted requests; `Authorization`, cookies and query strings are redacted; sampled requests are off; 30-day retention. They still hold client IP, host, path and the matching rule, so **client IPs of blocked requests are stored outside India** (note for the DPDP record of processing).
- **Not in us-east-1:** tenant data, payloads, recipients, credentials, application logs and ALB access logs. CloudFront access logs are off.
- CloudFront processes requests at its edge locations (as any CDN does); nothing else is stored there.
- The provider for us-east-1 is an alias in each env root; every other resource stays on the ap-south-1 provider.

