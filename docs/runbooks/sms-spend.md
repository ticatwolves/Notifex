# Platform SMS spend

**Alarms:** `notifex-<env>-sms-spend-70pct` (ticket) and
`notifex-<env>-sms-spend-90pct` (page). SNS's month-to-date SMS spend has
reached 70% or 90% of the account's monthly limit
(`sms_monthly_spend_limit_usd`, set on SNS by Terraform). At 100%, **SNS
stops sending every platform SMS** for the rest of the month (BYO SMS is
unaffected).

Platform SMS is bounded three ways (ADR-005): a per-tenant daily limit,
checked atomically at accept; a platform-wide daily cap
(`PLATFORM_SMS_DAILY_CAP`, 10,000 a day unless set in the services'
environment); and this monthly SNS limit, set above the cap's monthly total
as the last line.

## Diagnose

1. Is it organic growth or one tenant? Platform SMS usage per tenant per day
   is in `platform_sms_usage`, the platform's daily total in
   `platform_sms_totals` (and `usage_daily` for billable sends).
2. A sudden jump from one tenant: abuse, a loop in their integration, or a
   compromised API key. Check their trigger rate and source in the logs.

## Mitigate

- **One tenant:** lower its daily limit through the operator API, with a
  reason (audited):
  `PATCH /v1/operator/tenants/<id>` with `{"platform_sms_daily_limit": <n>, "reason": "…"}`.
  Suspend the tenant if it's abuse (`status`).
- **Growth:** raise the monthly limit. SNS caps it at the account's quota;
  above that, raise a support case with AWS first (it takes days, so do it
  at the 70% ticket, not the 90% page). Then set
  `sms_monthly_spend_limit_usd` and apply.
- Raising `PLATFORM_SMS_DAILY_CAP` without raising the monthly limit just
  moves the cliff earlier in the month.
