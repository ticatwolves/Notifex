package entstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/ent"
	"github.com/ticatwolves/notifex/ent/notification"
	"github.com/ticatwolves/notifex/ent/run"
	"github.com/ticatwolves/notifex/ent/scheduleddispatch"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/tenantscope"
)

// runWindow bounds where a run's notifications live: their UUIDv7 ids are
// generated at accept, right after the run's, or by a replay within
// store.ReplayHorizon, so they sit in [run created_at, + runWindow). Every
// per-run notification query uses it for partition pruning.
const runWindow = store.ReplayHorizon + time.Hour

func (s runs) Lock(ctx context.Context, tid store.TenantID, id uuid.UUID) (store.Run, error) {
	ctx = scoped(ctx, tid)
	var locked uuid.UUID
	if err := queryOne(ctx, s.c, &locked, `SELECT id FROM runs WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, tid.UUID(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.Run{}, fmt.Errorf("runs.lock: %w", store.ErrNotFound)
		}
		return store.Run{}, fmt.Errorf("runs.lock: %w", mapErr(err, opRead))
	}
	return s.Get(ctx, tid, id)
}

func (s notifications) OpenReplay(ctx context.Context, tid store.TenantID, r store.Run, orig uuid.UUID) (bool, error) {
	n, err := s.c.Notification.Query().
		Where(notification.TenantID(tid.UUID()), notification.RunID(r.ID), notification.ReplayOf(orig),
			notification.CreatedAtGTE(r.CreatedAt), notification.CreatedAtLT(r.CreatedAt.Add(runWindow)),
			notification.StatusIn(notification.StatusQueued, notification.StatusDeferred, notification.StatusSending, notification.StatusRetrying)).
		Exist(scoped(ctx, tid))
	if err != nil {
		return false, fmt.Errorf("notifications.open_replay: %w", mapErr(err, opRead))
	}
	return n, nil
}

func (s scheduled) Delete(ctx context.Context, tid store.TenantID, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := s.c.ScheduledDispatch.Delete().
		Where(scheduleddispatch.TenantID(tid.UUID()), scheduleddispatch.NotificationIDIn(ids...)).Exec(scoped(ctx, tid)); err != nil {
		return fmt.Errorf("scheduled.delete: %w", mapErr(err, opWrite))
	}
	return nil
}

func (s runs) List(ctx context.Context, tid store.TenantID, f store.RunFilter) ([]store.Run, error) {
	p := f.Page.Normalize()
	q := s.c.Run.Query().Where(run.TenantID(tid.UUID()), run.ApplicationID(f.ApplicationID))
	if f.EnvironmentID != nil {
		q = q.Where(run.EnvironmentID(*f.EnvironmentID))
	}
	if f.WorkflowKey != "" {
		q = q.Where(run.WorkflowKey(f.WorkflowKey))
	}
	if f.Status != nil {
		q = q.Where(run.StatusEQ(run.Status(*f.Status)))
	}
	if f.From != nil {
		q = q.Where(run.CreatedAtGTE(*f.From))
	}
	if f.To != nil {
		q = q.Where(run.CreatedAtLT(*f.To))
	}
	if p.After != uuid.Nil {
		q = q.Where(run.IDLT(p.After))
	}
	rows, err := q.Order(ent.Desc(run.FieldID)).Limit(p.Limit).All(scoped(ctx, tid))
	if err != nil {
		return nil, fmt.Errorf("runs.list: %w", mapErr(err, opRead))
	}
	return mapSlice(rows, toRun), nil
}

func (s runs) Counts(ctx context.Context, tid store.TenantID, rs []store.Run) (map[uuid.UUID]store.RunCounts, error) {
	ctx = scoped(ctx, tid)
	out := map[uuid.UUID]store.RunCounts{}
	if len(rs) == 0 {
		return out, nil
	}
	idList := make([]string, len(rs))
	lo, hi := rs[0].CreatedAt, rs[0].CreatedAt
	for i, r := range rs {
		idList[i] = r.ID.String()
		lo, hi = minTime(lo, r.CreatedAt), maxTime(hi, r.CreatedAt)
	}
	rows, err := s.c.QueryContext(ctx, `
		SELECT run_id, status, count(*) FROM notifications
		WHERE tenant_id = $1 AND run_id = ANY($2::uuid[]) AND created_at >= $3 AND created_at < $4
		GROUP BY run_id, status`, tid.UUID(), idList, lo, hi.Add(runWindow))
	if err != nil {
		return nil, fmt.Errorf("runs.counts: %w", mapErr(err, opRead))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id uuid.UUID
		var st string
		var n int
		if err := rows.Scan(&id, &st, &n); err != nil {
			return nil, fmt.Errorf("runs.counts: %w", mapErr(err, opRead))
		}
		c := out[id]
		c.Add(st, n)
		out[id] = c
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("runs.counts: %w", mapErr(err, opRead))
	}
	return out, nil
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// ---- run-status finalizer (ADR-016 §3). Cross-tenant raw SQL.

type runJobs struct{ c client }

// settleSQL derives each batch run's status from its notifications in one
// statement and writes the ones that changed:
//   - pending (queued, deferred, sending, retrying) left: processing if any
//     notification got past queued/deferred, else accepted; no terminal_at;
//   - nothing pending: completed if all are sent/delivered, failed if none
//     is, partially_failed otherwise; terminal_at = the last notification's.
//
// The UPDATE matches the status it read, so a concurrent change (cancel)
// wins. Runs without notifications are left alone.
const settleSQL = `
WITH batch AS (
	SELECT r.tenant_id, r.id, r.status, r.created_at FROM runs r
	WHERE %s AND r.id >= $1 AND r.id > $2
	ORDER BY r.id LIMIT $4
), agg AS (
	SELECT b.tenant_id, b.id, b.status AS old, c.total, c.pending, c.ok, c.started, c.last_terminal
	FROM batch b CROSS JOIN LATERAL (
		SELECT count(*) AS total,
			count(*) FILTER (WHERE n.status IN ('queued', 'deferred', 'sending', 'retrying')) AS pending,
			count(*) FILTER (WHERE n.status IN ('sent', 'delivered')) AS ok,
			count(*) FILTER (WHERE n.status NOT IN ('queued', 'deferred')) AS started,
			max(n.terminal_at) AS last_terminal
		FROM notifications n
		WHERE n.tenant_id = b.tenant_id AND n.run_id = b.id
		  AND n.created_at >= b.created_at AND n.created_at < b.created_at + $5::interval
	) c
), derived AS (
	SELECT tenant_id, id, old, last_terminal,
		CASE WHEN pending > 0 THEN CASE WHEN started > 0 THEN 'processing' ELSE 'accepted' END
		     WHEN ok = total THEN 'completed'
		     WHEN ok = 0 THEN 'failed'
		     ELSE 'partially_failed' END AS new
	FROM agg WHERE total > 0
), upd AS (
	UPDATE runs r SET status = d.new,
		terminal_at = CASE WHEN d.new IN ('accepted', 'processing') THEN NULL ELSE COALESCE(d.last_terminal, $6) END,
		updated_at = $6
	FROM derived d
	WHERE r.tenant_id = d.tenant_id AND r.id = d.id AND r.status = d.old AND d.new <> d.old
	RETURNING r.id, d.old, d.new
)
SELECT b.tenant_id, b.id, COALESCE(u.old, ''), COALESCE(u.new, '')
FROM batch b LEFT JOIN upd u ON u.id = b.id
ORDER BY b.id`

// The status lists are literals (not parameters) so the planner can use the
// runs_unsettled partial index with any plan.
var (
	settleUnsettled = fmt.Sprintf(settleSQL, "r.status IN ('accepted', 'processing') AND $3::timestamptz IS NOT NULL")
	settleSettled   = fmt.Sprintf(settleSQL, "r.status IN ('completed', 'partially_failed', 'failed') AND r.terminal_at >= $3")
)

func (s runJobs) Settle(ctx context.Context, unsettled bool, minID, after uuid.UUID, settledSince time.Time, limit int, now time.Time) (store.SettleBatch, error) {
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	q := settleSettled
	if unsettled {
		q = settleUnsettled
	}
	rows, err := s.c.QueryContext(ctx, q, minID, after, settledSince, limit, fmt.Sprintf("%d seconds", int(runWindow.Seconds())), now)
	if err != nil {
		return store.SettleBatch{}, fmt.Errorf("run_jobs.settle: %w", mapErr(err, opWrite))
	}
	defer func() { _ = rows.Close() }()
	var b store.SettleBatch
	for rows.Next() {
		var tid, id uuid.UUID
		var from, to string
		if err := rows.Scan(&tid, &id, &from, &to); err != nil {
			return store.SettleBatch{}, fmt.Errorf("run_jobs.settle: %w", mapErr(err, opRead))
		}
		b.Evaluated++
		b.Last = id
		if to != "" {
			b.Changes = append(b.Changes, store.RunChange{TenantID: store.TenantID(tid), RunID: id, From: store.RunStatus(from), To: store.RunStatus(to)})
		}
	}
	if err := rows.Err(); err != nil {
		return store.SettleBatch{}, fmt.Errorf("run_jobs.settle: %w", mapErr(err, opRead))
	}
	return b, nil
}
