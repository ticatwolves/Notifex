package entstore

import (
	"context"
	"fmt"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/ent/vendorevent"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/tenantscope"
)

// ---- vendor events (ADR-015 §1)

type vendorEvents struct{ c client }

const vendorEventCols = `id, tenant_id, provider, vendor_event_id, notification_id, type, code, occurred_at, state, attempts, received_at`

func scanVendorEvents(rows *entsql.Rows) ([]store.VendorEvent, error) {
	defer func() { _ = rows.Close() }()
	var out []store.VendorEvent
	for rows.Next() {
		var e store.VendorEvent
		var tid uuid.UUID
		if err := rows.Scan(&e.ID, &tid, &e.Provider, &e.VendorEventID, &e.NotificationID, &e.Type, &e.Code,
			&e.OccurredAt, &e.State, &e.Attempts, &e.ReceivedAt); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		e.TenantID = store.TenantID(tid)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows: %w", err)
	}
	return out, nil
}

func (s vendorEvents) Insert(ctx context.Context, tid store.TenantID, e store.VendorEvent) (bool, error) {
	ctx = scoped(ctx, tid)
	if e.ID == uuid.Nil {
		e.ID = uuid.Must(uuid.NewV7())
	}
	if e.State == "" {
		e.State = store.VendorEventParked
	}
	res, err := s.c.ExecContext(ctx,
		`INSERT INTO vendor_events (`+vendorEventCols+`, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 0, $10, $10)
		 ON CONFLICT (tenant_id, provider, vendor_event_id) DO NOTHING`,
		e.ID, tid.UUID(), e.Provider, e.VendorEventID, e.NotificationID, e.Type, e.Code, e.OccurredAt, e.State, e.ReceivedAt)
	if err != nil {
		return false, fmt.Errorf("vendor_events.insert: %w", mapErr(err, opCreate))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("rows affected: %w", err)
	}
	return n == 1, nil
}

func (s vendorEvents) LockParked(ctx context.Context, tid store.TenantID, id uuid.UUID) (bool, error) {
	ctx = scoped(ctx, tid)
	rows, err := s.c.QueryContext(ctx,
		`SELECT id FROM vendor_events WHERE tenant_id = $1 AND id = $2 AND state = 'parked' FOR UPDATE SKIP LOCKED`, tid.UUID(), id)
	if err != nil {
		return false, fmt.Errorf("vendor_events.lock_parked: %w", mapErr(err, opRead))
	}
	defer func() { _ = rows.Close() }()
	found := rows.Next()
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("vendor_events.lock_parked: %w", err)
	}
	return found, nil
}

func (s vendorEvents) SetState(ctx context.Context, tid store.TenantID, id uuid.UUID, state string, now time.Time) error {
	n, err := s.c.VendorEvent.Update().Where(vendorevent.ID(id)).
		SetState(vendorevent.State(state)).AddAttempts(1).SetUpdatedAt(now).Save(scoped(ctx, tid))
	if err != nil {
		return fmt.Errorf("vendor_events.set_state: %w", mapErr(err, opWrite))
	}
	if n == 0 {
		return fmt.Errorf("vendor_events.set_state: %w", store.ErrNotFound)
	}
	return nil
}

func (s vendorEvents) Parked(ctx context.Context, since time.Time, limit int) ([]store.VendorEvent, error) {
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	rows, err := s.c.QueryContext(ctx,
		`SELECT `+vendorEventCols+` FROM vendor_events WHERE state = 'parked' AND received_at >= $1 ORDER BY received_at LIMIT $2`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("vendor_events.parked: %w", mapErr(err, opRead))
	}
	out, err := scanVendorEvents(rows)
	if err != nil {
		return nil, fmt.Errorf("vendor_events.parked: %w", err)
	}
	return out, nil
}

func (s vendorEvents) DropParkedBefore(ctx context.Context, t, now time.Time, limit int) (int, error) {
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	res, err := s.c.ExecContext(ctx,
		`UPDATE vendor_events SET state = 'dropped', updated_at = $2
		 WHERE id IN (SELECT id FROM vendor_events WHERE state = 'parked' AND received_at < $1 ORDER BY received_at LIMIT $3)`, t, now, limit)
	if err != nil {
		return 0, fmt.Errorf("vendor_events.drop_parked: %w", mapErr(err, opWrite))
	}
	n, err := res.RowsAffected()
	return int(n), err
}

func (s vendorEvents) DeleteBefore(ctx context.Context, t time.Time, limit int) (int, error) {
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	res, err := s.c.ExecContext(ctx,
		`DELETE FROM vendor_events WHERE id IN (SELECT id FROM vendor_events WHERE received_at < $1 ORDER BY received_at LIMIT $2)`, t, limit)
	if err != nil {
		return 0, fmt.Errorf("vendor_events.delete_before: %w", mapErr(err, opDelete))
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// ---- sender reputation (ADR-015 §6)

type reputation struct{ c client }

func (s reputation) Add(ctx context.Context, tid store.TenantID, channel string, at time.Time, c store.ReputationCounts) error {
	ctx = scoped(ctx, tid)
	if c.Sends < 0 || c.Bounces < 0 || c.Complaints < 0 {
		return fmt.Errorf("reputation.add: negative count: %w", store.ErrInvalid)
	}
	_, err := s.c.ExecContext(ctx,
		`INSERT INTO sender_reputation (id, tenant_id, channel, hour, sends, bounces, complaints)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 ON CONFLICT (tenant_id, channel, hour) DO UPDATE SET
		   sends = sender_reputation.sends + EXCLUDED.sends,
		   bounces = sender_reputation.bounces + EXCLUDED.bounces,
		   complaints = sender_reputation.complaints + EXCLUDED.complaints`,
		uuid.Must(uuid.NewV7()), tid.UUID(), channel, at.UTC().Truncate(time.Hour), c.Sends, c.Bounces, c.Complaints)
	if err != nil {
		return fmt.Errorf("reputation.add: %w", mapErr(err, opWrite))
	}
	return nil
}

func (s reputation) Window(ctx context.Context, tid store.TenantID, channel string, from, to time.Time) (store.ReputationCounts, error) {
	ctx = scoped(ctx, tid)
	var c store.ReputationCounts
	rows, err := s.c.QueryContext(ctx,
		`SELECT COALESCE(sum(sends), 0), COALESCE(sum(bounces), 0), COALESCE(sum(complaints), 0)
		 FROM sender_reputation WHERE tenant_id = $1 AND channel = $2 AND hour >= $3 AND hour < $4`,
		tid.UUID(), channel, from, to)
	if err != nil {
		return c, fmt.Errorf("reputation.window: %w", mapErr(err, opRead))
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		if err := rows.Scan(&c.Sends, &c.Bounces, &c.Complaints); err != nil {
			return c, fmt.Errorf("reputation.window: scan: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return c, fmt.Errorf("reputation.window: %w", err)
	}
	return c, nil
}

func (s reputation) Over(ctx context.Context, channel string, from, to time.Time, minSends int) ([]store.TenantReputation, error) {
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	rows, err := s.c.QueryContext(ctx,
		`SELECT tenant_id, sum(sends), sum(bounces), sum(complaints)
		 FROM sender_reputation WHERE channel = $1 AND hour >= $2 AND hour < $3
		 GROUP BY tenant_id HAVING sum(sends) >= $4 ORDER BY tenant_id`, channel, from, to, minSends)
	if err != nil {
		return nil, fmt.Errorf("reputation.over: %w", mapErr(err, opRead))
	}
	defer func() { _ = rows.Close() }()
	var out []store.TenantReputation
	for rows.Next() {
		var r store.TenantReputation
		var tid uuid.UUID
		if err := rows.Scan(&tid, &r.Sends, &r.Bounces, &r.Complaints); err != nil {
			return nil, fmt.Errorf("reputation.over: scan: %w", err)
		}
		r.TenantID = store.TenantID(tid)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reputation.over: %w", err)
	}
	return out, nil
}

func (s reputation) DeleteBefore(ctx context.Context, t time.Time) (int, error) {
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	res, err := s.c.ExecContext(ctx, `DELETE FROM sender_reputation WHERE hour < $1`, t)
	if err != nil {
		return 0, fmt.Errorf("reputation.delete_before: %w", mapErr(err, opDelete))
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// ---- sweeper work list (ADR-015 §4)

func (s notifications) Unconfirmed(ctx context.Context, createdFrom, createdTo, sentBefore time.Time, limit int) ([]store.NotificationKey, error) {
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	// created_at bounds prune partitions; the partial index serves the rest.
	rows, err := s.c.QueryContext(ctx,
		`SELECT tenant_id, id, channel, application_id, environment_id, workflow_key FROM notifications
		 WHERE status = 'sent' AND billing_basis = 'delivered'
		   AND created_at >= $1 AND created_at < $2 AND updated_at < $3
		 ORDER BY updated_at LIMIT $4`, createdFrom, createdTo, sentBefore, limit)
	if err != nil {
		return nil, fmt.Errorf("notifications.unconfirmed: %w", mapErr(err, opRead))
	}
	defer func() { _ = rows.Close() }()
	var out []store.NotificationKey
	for rows.Next() {
		var k store.NotificationKey
		var tid uuid.UUID
		if err := rows.Scan(&tid, &k.ID, &k.Channel, &k.ApplicationID, &k.EnvironmentID, &k.WorkflowKey); err != nil {
			return nil, fmt.Errorf("notifications.unconfirmed: scan: %w", err)
		}
		k.TenantID = store.TenantID(tid)
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("notifications.unconfirmed: %w", err)
	}
	return out, nil
}
