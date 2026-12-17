# Phase 8b: first deploy, real vendors, load and drills

The ordered steps that take Notifex from "built and tested offline" (8a,
ADR-019) to running in AWS and meeting the Stage 2 exit criteria
(engineering charter §5). Everything here needs a real account, real spend
or a decision only the owner can make, so it's run by hand.

The scripts are in `deploy/8b/`. They:
- refuse to run against an account other than the one in the env's tfvars;
- show every Terraform plan and ask before applying it;
- ask before anything that costs money or disrupts the environment;
- never put a secret on a command line;
- write their output (plans, `deploy.json`, timings, k6 summaries) to
  `deploy/8b/out/`, which is gitignored.

`preflight.sh` and `verify.sh` only read.

Order: steps 1–9 on **staging**, then 10–11 there, then 12 for **prod**.
Lead times: SES production access and leaving the SNS SMS sandbox take
AWS a day or more, so file them (step 4) as soon as an account exists.

## 0. Before you start

You need:
- **Two AWS accounts**, staging and prod. Ideally in an AWS Organization,
  with nothing else in them.
- **In each account:**
  - a Route 53 hosted zone for the app domain (`app.`, `api.` and `grpc.`
    are created under it);
  - the email sending domain, either in that zone or published by hand.
- **An AWS CLI profile per account** with administrator rights, used for
  bootstrap and the first deploy only.
- **On your machine:**
  - bash 4 or newer (`brew install bash`; macOS ships 3.2);
  - `aws` CLI v2, `jq`, `docker` with buildx, `python3`, `git`;
  - Terraform 1.17.2: `make bin/terraform-1.17.2/terraform` builds the
    pinned, signature-checked binary;
  - an ARM Mac builds the linux/arm64 images natively; an x86 machine
    needs QEMU;
  - for the database tunnel (step 6): the AWS Session Manager plugin
    (`session-manager-plugin`), Go (to build `cmd/operator`) and `psql`.
- **Admin access to the GitHub repository**, for environments and
  variables.
- **People and inputs:**
  - an on-call email address (and phone, optionally) for the alert topics;
  - a budget figure for each account;
  - an **expected beta peak** in triggers per second, from the design
    partners. docs/07 has no number yet; the load tests are sized from it.

## 1. Preflight (read-only)

```bash
cp deploy/terraform/envs/staging/terraform.tfvars.example deploy/terraform/envs/staging/terraform.tfvars
```

Fill in the values. Leave out `core_image` and `web_image`: the scripts
set them. For maps such as `slo` or `secret_versions`, write
`terraform.tfvars.json` instead. Then:

```bash
AWS_PROFILE=notifex-staging-admin deploy/8b/preflight.sh staging
```

It checks the tools, the tfvars (no `<placeholders>` left), that the
profile is the right account, the hosted zones, SES and SNS status and
Fargate quotas. Warnings about the SES and SMS sandboxes are expected
until step 4.

## 2. Bootstrap the account

```bash
cp deploy/terraform/bootstrap/terraform.tfvars.example deploy/terraform/bootstrap/staging.tfvars
```

Set `env = "staging"` and fill in the rest. Then:

```bash
AWS_PROFILE=notifex-staging-admin deploy/8b/bootstrap.sh staging
```

It creates the state bucket, the GitHub OIDC plan and apply roles,
budgets and anomaly alerts. Then it:
- writes `envs/staging/backend.hcl`;
- copies its own local state to `s3://<bucket>/bootstrap/staging/`;
- prints the role ARNs for step 7.

Keep the local state (`bootstrap/terraform.tfstate.d/`). If it's lost,
restore it from that S3 copy before changing bootstrap again.

## 3. Check the configuration

Rerun `preflight.sh staging`. It should report no failures, and
`backend.hcl` should now be present.

## 4. Requests to AWS (start early)

In the staging account first, then prod. These are console or support
requests, not Terraform:

- [ ] **SES production access** (SES console → Account dashboard →
      Request production access).
  - Describe it as transactional mail with bounce and complaint
    handling: the event destinations and the receipt pipeline are
    ADR-015.
  - Until it's granted, mail reaches only verified addresses.
- [ ] **SNS SMS out of the sandbox** (SNS console → Text messaging →
      Exit SMS sandbox).
  - **Spend quota:** raise the account's SMS spend quota above
    `sms_monthly_spend_limit_usd`. The platform-wide cap must stay below
    the AWS quota (ADR-005).
  - **Known risk (ADR-005):** no DLT registration in v1, so SMS to Indian
    numbers travel international routes. Expect a numeric sender, a
    higher price and more carrier filtering. Measure delivery in step 8.
- [ ] **Fargate vCPU quota**, if preflight showed fewer vCPUs than the
      load tests need. The dispatcher scales on queue age.

## 5. First deploy

The deploy workflow assumes the stack exists, so the first deploy is by
hand:

```bash
AWS_PROFILE=notifex-staging-admin deploy/8b/first-deploy.sh staging
```

1. Creates the image repositories (a targeted apply).
2. Builds both images for linux/arm64 from this checkout, scans them with
   Trivy (CRITICAL or HIGH fails) and pushes them.
3. Applies everything with those digests. **Services start and fail
   their health checks until step 4**, because the database logins don't
   exist yet. That's expected.
4. Runs `migrate up` as a one-off task. This also creates the three
   database logins with the passwords Terraform stored.
5. Restarts the services and waits until they all run the new images.

If it stops partway, rerun it. Repositories and applied resources are
reused, and the images get a new tag.

## 6. After the first deploy

- [ ] **Subscribe on-call to the alert topics.** `first-deploy.sh` prints
      their ARNs. Confirm each subscription from the email.
  ```bash
  aws sns subscribe --topic-arn <page topic> --protocol email --notification-endpoint <on-call address>
  aws sns subscribe --topic-arn <ticket topic> --protocol email --notification-endpoint <team address>
  ```
- [ ] **OAuth client secrets**, if console OAuth is wanted in staging.
  1. Register the Google, GitHub and Microsoft apps by hand, with
     redirect URLs on `https://app.<domain>`.
  2. Store each secret in `notifex-staging/oauth/<provider>-client-secret`.
     Read it without echoing it:
     ```bash
     read -rs s
     ```
     ```bash
     printf '%s' "$s" | aws secretsmanager put-secret-value --secret-id notifex-staging/oauth/google-client-secret --secret-string file:///dev/stdin
     ```
  3. Restart the api and web services, which read secrets at start:
     ```bash
     aws ecs update-service --cluster notifex-staging --service api --force-new-deployment
     ```
     Then the same for `web`.
- [ ] **Operator access (the database tunnel, ADR-011 amendment
      2026-12-17).** RDS is private; people reach it through a short-lived
      tunnel task, with an MFA-only role. Set it up once per person:
  1. Add a profile that assumes the role with MFA, in `~/.aws/config`.
     The role ARN is `role_arn` in `deploy/8b/out/staging-operator-access.json`
     (written by `first-deploy.sh` and `verify.sh`; it holds no secrets):
     ```ini
     [profile notifex-staging-operator]
     source_profile = <your own profile in the staging account>
     role_arn       = arn:aws:iam::<account>:role/notifex-staging-operator-access
     mfa_serial     = arn:aws:iam::<account>:mfa/<your MFA device>
     duration_seconds = 3600
     ```
  2. Download the RDS CA bundle yourself (the scripts never download it)
     from https://truststore.pki.rds.amazonaws.com/global/global-bundle.pem
     to `deploy/8b/out/rds-global-bundle.pem`, or set `RDS_CA_BUNDLE`.
     Connections through the tunnel use `sslmode=verify-ca`: the hostname
     is `localhost`, so the chain is checked but not the name.
  3. Open the tunnel and leave it running; Ctrl-C stops the task, and it
     stops itself after an hour anyway:
     ```bash
     AWS_PROFILE=notifex-staging-operator deploy/8b/db-tunnel.sh staging
     ```
- [ ] **First platform operator.** With the tunnel open, in another
      terminal (you're asked for the new operator's password twice, without
      echo):
  ```bash
  AWS_PROFILE=notifex-staging-operator deploy/8b/operator.sh staging create -email <email> -name "<name>"
  ```
  The TOTP enrollment URI is shown once, in this terminal only. Add it to
  an authenticator app, then clear the scrollback. Sign in to the operator
  console to check. Never run `cmd/operator` as an ECS task: its stdout
  would go to CloudWatch, and the Terraform tests refuse an operator task.
- [ ] **Smoke tenant.**
  1. In the console, sign up a tenant `smoke` with one application and one
     environment.
  2. Add a workflow `load_email` with **one email action only**. Its
     template may use `{{order_id}}` and `{{tracking_url}}`, which the
     load scripts send.
  3. Create an API key, then store it (read without echo) and run the
     smoke test:
     ```bash
     AWS_PROFILE=notifex-staging-admin deploy/8b/smoke-key.sh staging
     ```
- [ ] **Check the environment:**
  ```bash
  AWS_PROFILE=notifex-staging-admin deploy/8b/verify.sh staging
  ```
  It checks:
  - every service running;
  - no alarm firing;
  - someone subscribed to the page topic;
  - SES DKIM verified, and SES and SMS out of the sandbox;
  - the three hostnames answering;
  - the smoke test.

## 7. Switch on the deploy pipeline

docs/runbooks/deploy.md, "Switching it on", has the details.

- [ ] **GitHub environments:**
  - `staging`: deployment branches → selected branches → `main`.
  - `prod`: the same, plus required reviewers and prevent self-review,
    with "allow administrators to bypass" **off**. This is the guard on
    the admin apply role (R19).
- [ ] **`DEPLOY_CONFIG`:** generate it, read it, then paste it as a
      repository variable (not a secret; nothing in it is secret):
  ```bash
  deploy/8b/deploy-config.sh > deploy/8b/out/deploy-config.json
  ```
- [ ] **`DEPLOY_ENABLED` = `true`**, last.
- [ ] **Run the Deploy workflow** by hand on `main`. Staging should go
      green end to end: build, push, migrate, apply, wait, smoke. Then
      check that `tf-plan` comments a plan on a PR that touches
      `deploy/terraform`.

## 8. Real sends

Do these with your own address and a phone you've verified in SNS, by
`POST /v1/trigger` with the smoke key (or the SDK or CLI):

- [ ] **Email:**
  - one email to your address, which should reach `delivered` and arrive
    with the tenant brand;
  - one to `bounce@simulator.amazonses.com`, which should reach `failed`
    with the bounce recorded;
  - one to `complaint@simulator.amazonses.com`, which should be
    `delivered` with the complaint on its timeline.
- [ ] **One SMS** to your phone (ILDO route, ADR-005): note the sender,
      the delay and the price.
- [ ] **One webhook** to an endpoint you control: it must leave through
      the egress proxy, and nothing should reach private addresses
      (R3).
- [ ] **Billing:** a usage record exists for each billable status and
      none for the bounce (ADR-007).

## 9. Load tests (staging only)

Vendors are live in staging, so every trigger sends real email.
`deploy/8b/load.sh`:
- only runs with an SES mailbox simulator address, which doesn't affect
  the account's bounce or complaint rates;
- refuses `PHONE_TO`;
- prints the trigger count and the SES cost before asking.

The k6 scripts themselves also refuse a non-local `BASE_URL` without
`EMAIL_TO`. SES must be out of the sandbox (step 4), and its sending
rate must cover the test's peak.

```bash
export AWS_PROFILE=notifex-staging-admin
```

```bash
export EMAIL_TO=success@simulator.amazonses.com
```

```bash
deploy/8b/load.sh smoke
```

```bash
PEAK_RPS=<2x expected beta peak> deploy/8b/load.sh load
```

- [ ] **Stage 2:** load at **2× the expected beta peak** passes the
      SLOs in docs/07.
- [ ] **Stage 3:** later, `stress`, `spike` and `soak` (4 h) at **5–10×
      the launch peak**.
- [ ] Record each run in `docs/perf/` (as in
      `2026-12-16-pipeline-baseline.md`):
  - accept p99;
  - dispatch lag;
  - the queue-age high point;
  - task counts;
  - cost.

## 10. Drills

```bash
EMAIL_TO=success@simulator.amazonses.com deploy/8b/drill-failover.sh staging
```

This runs triggers with retries, reboots the database (a forced failover
once it's Multi-AZ; a plain reboot while staging is single-AZ), then stops
one dispatcher task and one api task. It records the timings.

```bash
deploy/8b/drill-restore.sh staging
```

This restores the database to a point in time on a new instance and
records how long that took. Run the checks in `docs/runbooks/drills.md`,
then:

```bash
deploy/8b/drill-restore.sh staging --cleanup
```

- [ ] The failover drill meets the criteria in `drills.md`: every trigger
      eventually accepted, none lost, none sent or billed twice.
- [ ] Restore measured. **Set the RTO and RPO targets** from the numbers
      and write them into docs/07 and `drills.md`.
- [ ] The row-count checks run through the tunnel with
      `deploy/8b/psql.sh` (`drills.md` has the commands).

## 11. Tune and gate

- [ ] Tune alarm thresholds from the step 9 runs: they're docs/07's
      starting points (`slo` variable). Rerun `verify.sh`.
- [ ] Stage 2 exit (charter §5): E2E in CI (done); security assessment
      with criticals and highs fixed; load at 2×; alerts and runbooks (done
      in 8a); a backup restored once (step 10); **status page live**
      (gap 3).

## 12. Production

- [ ] Steps 1–7 for `prod`, with its own profile, budget and domain.
- [ ] Before launch traffic, set `stage = "beta"`: Multi-AZ RDS, NAT per
      AZ and higher minimum task counts. Rerun the failover drill as a
      real Multi-AZ failover.
- [ ] Prod deploys go through the workflow only, after staging, with a
      reviewer.

## Known gaps (need a decision or work before Stage 2 exit)

1. ~~Creating the first platform operator in AWS.~~ **Closed
   (2026-12-17):** the database tunnel and `deploy/8b/operator.sh`
   (step 6). Unverified until this step runs: ECS Exec port forwarding on
   Fargate with the tunnel image.
2. ~~SQL against RDS for drill checks.~~ **Closed (2026-12-17):**
   `deploy/8b/psql.sh` through the same tunnel (step 10, `drills.md`).
3. **Status page:** not built or chosen (docs/08).
4. **Still deferred from 8a:** SNS delivery-log ingestion (needs the real
   log format from step 8), the billing export (Stripe or Razorpay), and
   AWS Marketplace.
