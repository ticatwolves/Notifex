package entstore

import (
	"context"
	"fmt"
	"time"

	"github.com/ticatwolves/notifex/internal/store/tenantscope"
)

// ---- retention (ADR-006, ADR-016 §6). Cross-tenant, raw SQL with explicit
// columns, like the other platform jobs.

type retention struct{ c client }

// purgeCandidates selects notifications past their tenant's payload
// retention, measured from terminal_at (the policy value is clamped to
// 1-7 days; no tenant policy row means the default of 7).
const purgeCandidates = `
	SELECT n.id, n.created_at FROM notifications n
	LEFT JOIN policies p ON p.tenant_id = n.tenant_id AND p.application_id IS NULL
	WHERE n.purged_at IS NULL AND n.terminal_at IS NOT NULL
	  AND n.terminal_at < $1::timestamptz - make_interval(days => LEAST(GREATEST(COALESCE(p.payload_retention_days, 7), 1), 7)::int)
	ORDER BY n.terminal_at
	LIMIT $2`

func (s retention) count(ctx context.Context, sub string, args ...any) (int, error) {
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	var n int
	if err := queryOne(ctx, s.c, &n, `SELECT count(*) FROM (`+sub+`) c`, args...); err != nil {
		return 0, err
	}
	return n, nil
}

func (s retention) exec(ctx context.Context, op, query string, args ...any) (int, error) {
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	res, err := s.c.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("retention.%s: %w", op, mapErr(err, opWrite))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("retention.%s: rows affected: %w", op, err)
	}
	return int(n), nil
}

func (s retention) PurgeNotifications(ctx context.Context, now time.Time, limit int, dryRun bool) (int, error) {
	if dryRun {
		n, err := s.count(ctx, purgeCandidates, now, limit)
		if err != nil {
			return 0, fmt.Errorf("retention.purge_notifications: %w", mapErr(err, opRead))
		}
		return n, nil
	}
	// The partition key is part of the match, so each row is found in one partition.
	return s.exec(ctx, "purge_notifications", `
		UPDATE notifications SET recipient = NULL, rendered_content = NULL, vendor_response = NULL, purged_at = $1, updated_at = $1
		WHERE purged_at IS NULL AND terminal_at IS NOT NULL AND (id, created_at) IN (`+purgeCandidates+`)`, now, limit)
}

// runPayloadCandidates: runs still holding a payload whose notifications
// are all purged. A run is at least a day old before its last notification
// can be purged (minimum retention), which bounds the scan; the run's
// notifications (replays included) live in its window (runWindow), which
// bounds the partitions the check probes.
var runPayloadCandidates = `
	SELECT r.id FROM runs r
	WHERE r.purged_at IS NULL AND r.payload IS NOT NULL AND r.created_at < $1::timestamptz - interval '1 day'
	  AND NOT EXISTS (SELECT 1 FROM notifications n WHERE n.tenant_id = r.tenant_id AND n.run_id = r.id AND n.purged_at IS NULL
	    AND n.created_at >= r.created_at AND n.created_at < r.created_at + interval '` + fmt.Sprintf("%d seconds", int(runWindow.Seconds())) + `')
	ORDER BY r.created_at
	LIMIT $2`

func (s retention) PurgeRunPayloads(ctx context.Context, now time.Time, limit int, dryRun bool) (int, error) {
	if dryRun {
		n, err := s.count(ctx, runPayloadCandidates, now, limit)
		if err != nil {
			return 0, fmt.Errorf("retention.purge_runs: %w", mapErr(err, opRead))
		}
		return n, nil
	}
	return s.exec(ctx, "purge_runs", `
		UPDATE runs SET payload = NULL, purged_at = $1, updated_at = $1
		WHERE purged_at IS NULL AND id IN (`+runPayloadCandidates+`)`, now, limit)
}

const oldRuns = `SELECT id FROM runs WHERE created_at < $1 ORDER BY created_at LIMIT $2`

func (s retention) DeleteRunsBefore(ctx context.Context, t time.Time, limit int, dryRun bool) (int, error) {
	if dryRun {
		n, err := s.count(ctx, oldRuns, t, limit)
		if err != nil {
			return 0, fmt.Errorf("retention.delete_runs: %w", mapErr(err, opRead))
		}
		return n, nil
	}
	return s.exec(ctx, "delete_runs", `DELETE FROM runs WHERE id IN (`+oldRuns+`)`, t, limit)
}

const unreferencedSnapshots = `
	SELECT s.id FROM config_snapshots s
	WHERE s.created_at < $1
	  AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.tenant_id = s.tenant_id AND r.snapshot_hash = s.hash)
	ORDER BY s.created_at
	LIMIT $2`

func (s retention) DeleteUnreferencedSnapshots(ctx context.Context, t time.Time, limit int, dryRun bool) (int, error) {
	if dryRun {
		n, err := s.count(ctx, unreferencedSnapshots, t, limit)
		if err != nil {
			return 0, fmt.Errorf("retention.delete_snapshots: %w", mapErr(err, opRead))
		}
		return n, nil
	}
	return s.exec(ctx, "delete_snapshots", `DELETE FROM config_snapshots WHERE id IN (`+unreferencedSnapshots+`)`, t, limit)
}
