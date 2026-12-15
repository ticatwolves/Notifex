package entstore

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/ent"
	"github.com/ticatwolves/notifex/ent/notification"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/tenantscope"
)

// ---- rollups (ADR-016 §1, §7). The jobs are cross-tenant raw SQL; every
// statement upserts absolute values, so re-running one is harmless.

type rollups struct{ c client }

var (
	histLen = len(store.LatencyBounds) + 1
	// boundsSQL is LatencyBounds as a float8[] literal (constants, not input).
	boundsSQL = func() string {
		parts := make([]string, len(store.LatencyBounds))
		for i, b := range store.LatencyBounds {
			parts[i] = strconv.FormatInt(b, 10)
		}
		return "ARRAY[" + strings.Join(parts, ",") + "]::float8[]"
	}()
)

// histCount builds jsonb_build_array(count(*) FILTER (WHERE col = 0), …).
func histCount(col string) string {
	parts := make([]string, histLen)
	for i := range parts {
		parts[i] = fmt.Sprintf("count(*) FILTER (WHERE %s = %d)", col, i)
	}
	return "jsonb_build_array(" + strings.Join(parts, ", ") + ")"
}

// histSum lists sum(col->>i) for each bucket (alias prefix_i), for reads.
func histSum(col, alias string) string {
	parts := make([]string, histLen)
	for i := range parts {
		parts[i] = fmt.Sprintf("COALESCE(sum((%s->>%d)::bigint), 0) AS %s_%d", col, i, alias, i)
	}
	return strings.Join(parts, ", ")
}

// histSumArray is jsonb_build_array(sum(col->>0), …) (daily from hourly).
func histSumArray(col string) string {
	parts := make([]string, histLen)
	for i := range parts {
		parts[i] = fmt.Sprintf("COALESCE(sum((%s->>%d)::bigint), 0)", col, i)
	}
	return "jsonb_build_array(" + strings.Join(parts, ", ") + ")"
}

const countCols = "accepted, sent, delivered, failed, sent_unconfirmed, expired, canceled, deferred, retrying"

func excluded(cols string) string {
	var out []string
	for _, c := range strings.Split(cols, ",") {
		c = strings.TrimSpace(c)
		out = append(out, c+" = EXCLUDED."+c)
	}
	return strings.Join(out, ", ")
}

// Hourly: one statement over the window's events. Measures (ADR-016 §1):
// every created notification counts as accepted (accept-time rejections
// too, which also count as failed); dispatch latency runs from the
// notification id's time to the dispatcher's sent/delivered event; delivery
// latency from the first sent event to a delivered receipt.
var hourlySQL = `
WITH ev AS (
	SELECT e.tenant_id, e.application_id, e.environment_id, e.workflow_key, e.channel,
		date_trunc('hour', e.created_at, 'UTC') AS bucket, e.type, e.notification_id, e.created_at,
		COALESCE(e.detail->>'source', '') = 'receipt' AS from_receipt
	FROM notification_events e
	WHERE e.created_at >= $1 AND e.created_at < $2 AND e.application_id IS NOT NULL
), lat AS (
	SELECT ev.*,
		CASE WHEN ev.type IN ('sent', 'delivered') AND NOT ev.from_receipt
			THEN width_bucket(extract(epoch FROM ev.created_at - uuid_extract_timestamp(ev.notification_id)) * 1000, ` + boundsSQL + `) END AS dispatch_b,
		CASE WHEN ev.type = 'delivered' AND ev.from_receipt
			THEN width_bucket(extract(epoch FROM ev.created_at - s.sent_at) * 1000, ` + boundsSQL + `) END AS delivery_b
	FROM ev LEFT JOIN LATERAL (
		SELECT min(s.created_at) AS sent_at FROM notification_events s
		WHERE ev.type = 'delivered' AND ev.from_receipt AND s.tenant_id = ev.tenant_id AND s.notification_id = ev.notification_id
		  AND s.type = 'sent' AND s.created_at >= uuid_extract_timestamp(ev.notification_id) AND s.created_at <= ev.created_at
	) s ON true
)
INSERT INTO notification_rollups_hourly (id, tenant_id, application_id, environment_id, workflow_key, channel, hour, ` + countCols + `,
	dispatch_latency, delivery_latency, computed_at)
SELECT uuidv7(), tenant_id, application_id, environment_id, COALESCE(workflow_key, ''), COALESCE(channel, ''), bucket,
	count(*) FILTER (WHERE type IN ('accepted', 'rejected')),
	count(*) FILTER (WHERE type = 'sent'),
	count(*) FILTER (WHERE type = 'delivered'),
	count(*) FILTER (WHERE type IN ('failed', 'rejected')),
	count(*) FILTER (WHERE type = 'sent_unconfirmed'),
	count(*) FILTER (WHERE type = 'expired'),
	count(*) FILTER (WHERE type = 'canceled'),
	count(*) FILTER (WHERE type = 'deferred'),
	count(*) FILTER (WHERE type = 'retrying'),
	` + histCount("dispatch_b") + `,
	` + histCount("delivery_b") + `,
	$3
FROM lat
GROUP BY tenant_id, application_id, environment_id, COALESCE(workflow_key, ''), COALESCE(channel, ''), bucket
ON CONFLICT (tenant_id, application_id, environment_id, workflow_key, channel, hour) DO UPDATE SET
	` + excluded(countCols+", dispatch_latency, delivery_latency, computed_at")

var dailySQL = `
INSERT INTO notification_rollups_daily (id, tenant_id, application_id, environment_id, workflow_key, channel, day, ` + countCols + `,
	dispatch_latency, delivery_latency, computed_at)
SELECT uuidv7(), tenant_id, application_id, environment_id, workflow_key, channel, date_trunc('day', hour, 'UTC'),
	sum(accepted), sum(sent), sum(delivered), sum(failed), sum(sent_unconfirmed), sum(expired), sum(canceled), sum(deferred), sum(retrying),
	` + histSumArray("dispatch_latency") + `, ` + histSumArray("delivery_latency") + `, $3
FROM notification_rollups_hourly
WHERE hour >= $1 AND hour < $2
GROUP BY tenant_id, application_id, environment_id, workflow_key, channel, date_trunc('day', hour, 'UTC')
ON CONFLICT (tenant_id, application_id, environment_id, workflow_key, channel, day) DO UPDATE SET
	` + excluded(countCols+", dispatch_latency, delivery_latency, computed_at")

// Errors: failed events (and accept-time rejections) by code; the partial
// index notification_events_failed keeps the scan to failures.
const errorsSQL = `
INSERT INTO error_rollups_daily (id, tenant_id, application_id, environment_id, workflow_key, channel, day, code, count, computed_at)
SELECT uuidv7(), tenant_id, application_id, environment_id, COALESCE(workflow_key, ''), COALESCE(channel, ''),
	date_trunc('day', created_at, 'UTC'), left(COALESCE(detail->>'code', ''), 64), count(*), $3
FROM notification_events
WHERE created_at >= $1 AND created_at < $2 AND type IN ('failed', 'rejected') AND application_id IS NOT NULL
GROUP BY 2, 3, 4, 5, 6, 7, 8
ON CONFLICT (tenant_id, application_id, environment_id, workflow_key, channel, day, code) DO UPDATE SET
	count = EXCLUDED.count, computed_at = EXCLUDED.computed_at`

const usageSQL = `
INSERT INTO usage_daily (id, tenant_id, day, channel, credential_mode, billing_basis, count, computed_at)
SELECT uuidv7(), tenant_id, date_trunc('day', billable_at, 'UTC'), channel, credential_mode, billing_basis, count(*), $3
FROM usage_records
WHERE billable_at >= $1 AND billable_at < $2
GROUP BY 2, 3, 4, 5, 6
ON CONFLICT (tenant_id, day, channel, credential_mode, billing_basis) DO UPDATE SET
	count = EXCLUDED.count, computed_at = EXCLUDED.computed_at`

func (s rollups) run(ctx context.Context, op, q string, args ...any) (int, error) {
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	res, err := s.c.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, fmt.Errorf("rollups.%s: %w", op, mapErr(err, opWrite))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("rollups.%s: %w", op, mapErr(err, opWrite))
	}
	return int(n), nil
}

func (s rollups) RollupHourly(ctx context.Context, from, to, now time.Time) (int, error) {
	return s.run(ctx, "hourly", hourlySQL, from, to, now)
}

func (s rollups) RollupDaily(ctx context.Context, from, to, now time.Time) (int, error) {
	return s.run(ctx, "daily", dailySQL, from, to, now)
}

func (s rollups) RollupErrors(ctx context.Context, from, to, now time.Time) (int, error) {
	return s.run(ctx, "errors", errorsSQL, from, to, now)
}

func (s rollups) RollupUsage(ctx context.Context, from, to, now time.Time) (int, error) {
	return s.run(ctx, "usage", usageSQL, from, to, now)
}

func (s rollups) Prune(ctx context.Context, hourlyBefore, dailyBefore time.Time) (int, error) {
	total := 0
	for _, q := range []struct {
		sql string
		t   time.Time
	}{
		{`DELETE FROM notification_rollups_hourly WHERE hour < $1`, hourlyBefore},
		{`DELETE FROM notification_rollups_daily WHERE day < $1`, dailyBefore},
		{`DELETE FROM error_rollups_daily WHERE day < $1`, dailyBefore},
	} {
		n, err := s.run(ctx, "prune", q.sql, q.t)
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// ---- tenant-scoped reads

// filters appends the shared optional filters as numbered parameters.
func filters(where []string, args []any, env *uuid.UUID, wf, ch string) ([]string, []any) {
	if env != nil {
		args = append(args, *env)
		where = append(where, fmt.Sprintf("environment_id = $%d", len(args)))
	}
	if wf != "" {
		args = append(args, wf)
		where = append(where, fmt.Sprintf("workflow_key = $%d", len(args)))
	}
	if ch != "" {
		args = append(args, ch)
		where = append(where, fmt.Sprintf("channel = $%d", len(args)))
	}
	return where, args
}

func (s rollups) Metrics(ctx context.Context, tid store.TenantID, q store.MetricsQuery) ([]store.MetricsRow, error) {
	ctx = scoped(ctx, tid)
	table, at := "notification_rollups_hourly", "hour"
	if q.Daily {
		table, at = "notification_rollups_daily", "day"
	}
	group := "''"
	switch q.GroupBy {
	case "workflow":
		group = "workflow_key"
	case "channel":
		group = "channel"
	case "environment":
		group = "environment_id::text"
	}
	where := []string{"tenant_id = $1", "application_id = $2", at + " >= $3", at + " < $4"}
	args := []any{tid.UUID(), q.ApplicationID, q.From, q.To}
	where, args = filters(where, args, q.EnvironmentID, q.WorkflowKey, q.Channel)
	query := `SELECT ` + group + `, ` + at + `, sum(accepted), sum(sent), sum(delivered), sum(failed), sum(sent_unconfirmed), sum(expired), sum(canceled), ` +
		histSum("dispatch_latency", "d") + `, ` + histSum("delivery_latency", "r") +
		` FROM ` + table + ` WHERE ` + strings.Join(where, " AND ") + ` GROUP BY 1, 2 ORDER BY 1, 2`
	rows, err := s.c.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("rollups.metrics: %w", mapErr(err, opRead))
	}
	defer func() { _ = rows.Close() }()
	var out []store.MetricsRow
	for rows.Next() {
		r := store.MetricsRow{Dispatch: make([]int64, histLen), Delivery: make([]int64, histLen)}
		dst := []any{&r.Group, &r.At, &r.Accepted, &r.Sent, &r.Delivered, &r.Failed, &r.SentUnconfirmed, &r.Expired, &r.Canceled}
		for i := range r.Dispatch {
			dst = append(dst, &r.Dispatch[i])
		}
		for i := range r.Delivery {
			dst = append(dst, &r.Delivery[i])
		}
		if err := rows.Scan(dst...); err != nil {
			return nil, fmt.Errorf("rollups.metrics: %w", mapErr(err, opRead))
		}
		r.At = r.At.UTC()
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rollups.metrics: %w", mapErr(err, opRead))
	}
	return out, nil
}

func (s rollups) ErrorCodes(ctx context.Context, tid store.TenantID, q store.FailureQuery) ([]store.CodeCount, error) {
	ctx = scoped(ctx, tid)
	where := []string{"tenant_id = $1", "application_id = $2", "day >= date_trunc('day', $3::timestamptz, 'UTC')", "day < $4"}
	args := []any{tid.UUID(), q.ApplicationID, q.From, q.To}
	where, args = filters(where, args, q.EnvironmentID, q.WorkflowKey, q.Channel)
	rows, err := s.c.QueryContext(ctx, `SELECT code, sum(count) FROM error_rollups_daily WHERE `+strings.Join(where, " AND ")+
		` GROUP BY code ORDER BY 2 DESC, 1 LIMIT 50`, args...)
	if err != nil {
		return nil, fmt.Errorf("rollups.error_codes: %w", mapErr(err, opRead))
	}
	defer func() { _ = rows.Close() }()
	out := []store.CodeCount{}
	for rows.Next() {
		var c store.CodeCount
		if err := rows.Scan(&c.Code, &c.Count); err != nil {
			return nil, fmt.Errorf("rollups.error_codes: %w", mapErr(err, opRead))
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rollups.error_codes: %w", mapErr(err, opRead))
	}
	return out, nil
}

func (s rollups) Failed(ctx context.Context, tid store.TenantID, q store.FailureQuery, code string, p store.Page) ([]store.Notification, error) {
	p = p.Normalize()
	qb := s.c.Notification.Query().Where(notification.TenantID(tid.UUID()), notification.ApplicationID(q.ApplicationID),
		notification.StatusEQ(notification.StatusFailed), notification.LastErrorCode(code),
		notification.CreatedAtGTE(q.From), notification.CreatedAtLT(q.To))
	if q.EnvironmentID != nil {
		qb = qb.Where(notification.EnvironmentID(*q.EnvironmentID))
	}
	if q.WorkflowKey != "" {
		qb = qb.Where(notification.WorkflowKey(q.WorkflowKey))
	}
	if q.Channel != "" {
		qb = qb.Where(notification.ChannelEQ(notification.Channel(q.Channel)))
	}
	if p.After != uuid.Nil {
		qb = qb.Where(notification.IDLT(p.After))
	}
	rows, err := qb.Order(ent.Desc(notification.FieldID)).Limit(p.Limit).All(scoped(ctx, tid))
	if err != nil {
		return nil, fmt.Errorf("rollups.failed: %w", mapErr(err, opRead))
	}
	return mapSlice(rows, toNotification), nil
}

func (s rollups) Usage(ctx context.Context, tid store.TenantID, from, to time.Time) ([]store.UsageDay, error) {
	ctx = scoped(ctx, tid)
	rows, err := s.c.QueryContext(ctx, `SELECT day, channel, credential_mode, billing_basis, count FROM usage_daily
		WHERE tenant_id = $1 AND day >= $2 AND day <= $3 ORDER BY day, channel, credential_mode, billing_basis`, tid.UUID(), from, to)
	if err != nil {
		return nil, fmt.Errorf("rollups.usage: %w", mapErr(err, opRead))
	}
	defer func() { _ = rows.Close() }()
	out := []store.UsageDay{}
	for rows.Next() {
		var u store.UsageDay
		if err := rows.Scan(&u.Day, &u.Channel, &u.CredentialMode, &u.BillingBasis, &u.Count); err != nil {
			return nil, fmt.Errorf("rollups.usage: %w", mapErr(err, opRead))
		}
		u.Day = u.Day.UTC()
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rollups.usage: %w", mapErr(err, opRead))
	}
	return out, nil
}
