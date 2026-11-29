package trigger_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/storetest"
	"github.com/ticatwolves/notifex/internal/trigger"
)

func smsUsed(t *testing.T, tid store.TenantID) int {
	t.Helper()
	var n int
	require.NoError(t, storetest.DB(t).QueryRowContext(context.Background(),
		`SELECT COALESCE(sum(count), 0) FROM platform_sms_usage WHERE tenant_id = $1`, tid.UUID()).Scan(&n))
	return n
}

func countRows(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, storetest.DB(t).QueryRowContext(context.Background(), q, args...).Scan(&n))
	return n
}

func eventTypes(t *testing.T, e env, tid store.TenantID, id uuid.UUID) []string {
	t.Helper()
	evs, err := e.st.Events().List(context.Background(), tid, id)
	require.NoError(t, err)
	var out []string
	for _, ev := range evs {
		out = append(out, ev.Type)
	}
	return out
}

// finish moves a queued notification through a claim to status st.
func finish(t *testing.T, e env, tid store.TenantID, id uuid.UUID, st string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	_, ok, err := e.st.Notifications().Claim(ctx, tid, id, now, time.Minute)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = e.st.Notifications().Update(ctx, tid, id, []string{store.NotifSending},
		store.NotificationChange{Status: &st, TerminalAt: &now, ClearLease: true}, now)
	require.NoError(t, err)
	require.True(t, ok)
}

// TestCancelRun: pending notifications are canceled with their SMS
// reservations and scheduled rows; a claimed one finishes normally and
// keeps the run open; once nothing is pending the run is canceled;
// repeating it changes nothing.
func TestCancelRun(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	at := time.Now().Add(time.Hour).UTC()
	res, err := e.svc.Accept(ctx, w.prod, trigger.Request{Workflow: "order", Recipients: recipients(2), Payload: map[string]any{"id": "A1"},
		ScheduleAt: &at, Source: "rest"})
	require.NoError(t, err)
	require.Len(t, res.Notifications, 4)
	tid := w.prod.TenantID
	assert.Equal(t, 2, smsUsed(t, tid))
	assert.Equal(t, 4, countRows(t, `SELECT count(*) FROM scheduled_dispatch WHERE run_id = $1`, res.Run.ID))

	// A worker claims one notification (an SMS) before the cancel.
	var claimed uuid.UUID
	for _, o := range res.Notifications {
		if o.Channel == "sms" {
			claimed = o.ID
			break
		}
	}
	_, ok, err := e.st.Notifications().Claim(ctx, tid, claimed, time.Now().UTC(), time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	v, err := e.svc.CancelRun(ctx, w.prod, res.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, store.RunCounts{Total: 4, Pending: 1, Canceled: 3}, v.Counts)
	assert.Equal(t, store.RunAccepted, v.Run.Status, "a claimed notification keeps the run open")
	assert.Equal(t, 1, smsUsed(t, tid), "the canceled SMS's reservation is released")
	assert.Equal(t, 1, countRows(t, `SELECT count(*) FROM scheduled_dispatch WHERE run_id = $1`, res.Run.ID), "only the claimed one's row is left")
	for _, o := range res.Notifications {
		if o.ID != claimed {
			assert.Contains(t, eventTypes(t, e, tid, o.ID), "canceled")
			// A leftover queue message finds it canceled: no claim, so it's acked.
			_, ok, err := e.st.Notifications().Claim(ctx, tid, o.ID, time.Now().UTC(), time.Minute)
			require.NoError(t, err)
			assert.False(t, ok)
		}
	}

	// Idempotent while the claimed one is still sending.
	v, err = e.svc.CancelRun(ctx, w.prod, res.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, 3, v.Counts.Canceled)
	assert.Equal(t, 1, smsUsed(t, tid), "nothing released twice")

	// The claimed one finishes; the next cancel closes the run.
	st := store.NotifSent
	now := time.Now().UTC()
	ok, err = e.st.Notifications().Update(ctx, tid, claimed, []string{store.NotifSending}, store.NotificationChange{Status: &st, TerminalAt: &now}, now)
	require.NoError(t, err)
	require.True(t, ok)
	v, err = e.svc.CancelRun(ctx, w.prod, res.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, store.RunCanceled, v.Run.Status)
	assert.NotNil(t, v.Run.TerminalAt)
	again, err := e.svc.CancelRun(ctx, w.prod, res.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, v.Run.TerminalAt, again.Run.TerminalAt, "a canceled run is returned unchanged")

	// Scoped to the key's environment and tenant.
	_, err = e.svc.CancelRun(ctx, w.dev, res.Run.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
	other := e.world(t)
	_, err = e.svc.CancelRun(ctx, other.prod, res.Run.ID)
	require.ErrorIs(t, err, store.ErrNotFound)

	// A settled run is returned unchanged.
	done, err := e.svc.Accept(ctx, w.prod, trigger.Request{Workflow: "order", Recipients: recipients(1), Payload: map[string]any{"id": "A2"}, Source: "rest"})
	require.NoError(t, err)
	for _, o := range done.Notifications {
		finish(t, e, tid, o.ID, store.NotifDelivered)
	}
	require.NoError(t, e.st.Runs().SetStatus(ctx, tid, done.Run.ID, store.RunCompleted, &now))
	v, err = e.svc.CancelRun(ctx, w.prod, done.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, store.RunCompleted, v.Run.Status)
	assert.Equal(t, 0, v.Counts.Canceled)
}

// TestReplay: a failed notification is replayed as a new notification in
// the same run, re-encrypted under its own id and queued through the
// outbox; replays are refused while one is pending, from non-replayable
// statuses, in a canceled run and after purge; a settled run reopens.
func TestReplay(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	tid := w.prod.TenantID
	res, err := e.svc.Accept(ctx, w.prod, trigger.Request{Workflow: "order", Recipients: recipients(1), Payload: map[string]any{"id": "A1"}, Source: "rest"})
	require.NoError(t, err)
	var email, sms uuid.UUID
	for _, o := range res.Notifications {
		if o.Channel == "email" {
			email = o.ID
		} else {
			sms = o.ID
		}
	}
	_, err = e.svc.Replay(ctx, w.prod, email)
	require.ErrorIs(t, err, trigger.ErrReplayConflict, "queued is not replayable")

	finish(t, e, tid, email, store.NotifFailed)
	finish(t, e, tid, sms, store.NotifDelivered)
	now := time.Now().UTC()
	require.NoError(t, e.st.Runs().SetStatus(ctx, tid, res.Run.ID, store.RunPartiallyFailed, &now))
	_, err = e.svc.Replay(ctx, w.prod, sms)
	require.ErrorIs(t, err, trigger.ErrReplayConflict, "delivered is not replayable")

	v, err := e.svc.Replay(ctx, w.prod, email)
	require.NoError(t, err)
	n := v.Notification
	require.NotNil(t, n.ReplayOf)
	assert.Equal(t, email, *n.ReplayOf)
	assert.NotEqual(t, email, n.ID)
	assert.Equal(t, store.NotifQueued, n.Status)
	assert.Equal(t, res.Run.ID, n.RunID)
	assert.Nil(t, n.Recipient, "the view never carries ciphertext")
	assert.Equal(t, []string{"accepted"}, eventTypes(t, e, tid, n.ID))
	assert.Contains(t, eventTypes(t, e, tid, email), "replayed")
	assert.Equal(t, 1, countRows(t, `SELECT count(*) FROM dispatch_outbox WHERE notification_id = $1`, n.ID), "queued through the outbox")

	// Same routing, recipient re-encrypted under the new id.
	orig, err := e.st.Notifications().Get(ctx, tid, email)
	require.NoError(t, err)
	stored, err := e.st.Notifications().Get(ctx, tid, n.ID)
	require.NoError(t, err)
	assert.Equal(t, [5]any{orig.ActionID, orig.Channel, orig.Locale, orig.BillingBasis, orig.RecipientMasked},
		[5]any{stored.ActionID, stored.Channel, stored.Locale, stored.BillingBasis, stored.RecipientMasked})
	assert.Equal(t, orig.WorkflowKey, stored.WorkflowKey)
	pt, err := e.cipher.Decrypt(ctx, crypto.AAD{TenantID: tid.UUID(), RowID: n.ID, Column: "recipient"}, stored.Recipient)
	require.NoError(t, err)
	var rec map[string]any
	require.NoError(t, json.Unmarshal(pt, &rec))
	assert.Equal(t, "user0@example.com", rec["email"])
	_, err = e.cipher.Decrypt(ctx, crypto.AAD{TenantID: tid.UUID(), RowID: email, Column: "recipient"}, stored.Recipient)
	require.Error(t, err, "bound to the replay's own id")

	r, err := e.st.Runs().Get(ctx, tid, res.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, store.RunProcessing, r.Status, "the settled run reopens")
	assert.Nil(t, r.TerminalAt)
	// The run's notifications (and counts) include the replay.
	view, err := e.svc.GetRun(ctx, w.prod, res.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, 3, view.Counts.Total)

	_, err = e.svc.Replay(ctx, w.prod, email)
	require.ErrorIs(t, err, trigger.ErrReplayConflict, "a replay is pending")
	finish(t, e, tid, n.ID, store.NotifFailed)
	second, err := e.svc.Replay(ctx, w.prod, email)
	require.NoError(t, err, "allowed again once the replay finished")
	assert.NotEqual(t, n.ID, second.Notification.ID)

	// Scope.
	_, err = e.svc.Replay(ctx, w.dev, email)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = e.svc.Replay(ctx, e.world(t).prod, email)
	require.ErrorIs(t, err, store.ErrNotFound)

	// Purged payload or recipient: payload_expired.
	finish(t, e, tid, second.Notification.ID, store.NotifFailed)
	db := storetest.DB(t)
	_, err = db.ExecContext(ctx, `UPDATE notifications SET recipient = NULL, purged_at = now() WHERE id = $1`, second.Notification.ID)
	require.NoError(t, err)
	_, err = e.svc.Replay(ctx, w.prod, second.Notification.ID)
	require.ErrorIs(t, err, trigger.ErrPayloadExpired, "recipient purged")
	_, err = db.ExecContext(ctx, `UPDATE runs SET payload = NULL, purged_at = now() WHERE id = $1`, res.Run.ID)
	require.NoError(t, err)
	_, err = e.svc.Replay(ctx, w.prod, email)
	require.ErrorIs(t, err, trigger.ErrPayloadExpired, "payload purged")
}

// TestReplayRules: platform SMS reserves the daily limit again (a replay
// past it is created failed); a canceled run can't be replayed into;
// concurrent replays of one notification create exactly one.
func TestReplayRules(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	tid := w.prod.TenantID
	accept := func() (uuid.UUID, uuid.UUID) {
		res, err := e.svc.Accept(ctx, w.prod, trigger.Request{Workflow: "order", Recipients: recipients(1), Payload: map[string]any{"id": "A1"},
			Channels: []string{"sms"}, Source: "rest"})
		require.NoError(t, err)
		finish(t, e, tid, res.Notifications[0].ID, store.NotifFailed)
		return res.Run.ID, res.Notifications[0].ID
	}
	_, failed := accept()
	before := smsUsed(t, tid)
	v, err := e.svc.Replay(ctx, w.prod, failed)
	require.NoError(t, err)
	assert.Equal(t, store.NotifQueued, v.Notification.Status)
	assert.Equal(t, before+1, smsUsed(t, tid), "the replay reserves again")

	// Past the tenant's limit the replay is created failed, with no outbox row.
	_, failed2 := accept()
	used := smsUsed(t, tid)
	_, err = e.st.Tenants().Update(ctx, tid, store.TenantPatch{PlatformSMSDailyLimit: &used})
	require.NoError(t, err)
	v, err = e.svc.Replay(ctx, w.prod, failed2)
	require.NoError(t, err)
	assert.Equal(t, store.NotifFailed, v.Notification.Status)
	assert.Equal(t, trigger.CodePlatformSMSLimit, v.Notification.LastErrorCode)
	assert.Equal(t, 0, countRows(t, `SELECT count(*) FROM dispatch_outbox WHERE notification_id = $1`, v.Notification.ID))
	limit := 1000
	_, err = e.st.Tenants().Update(ctx, tid, store.TenantPatch{PlatformSMSDailyLimit: &limit})
	require.NoError(t, err)

	// Canceled run.
	runID, failed3 := accept()
	now := time.Now().UTC()
	require.NoError(t, e.st.Runs().SetStatus(ctx, tid, runID, store.RunCanceled, &now))
	_, err = e.svc.Replay(ctx, w.prod, failed3)
	require.ErrorIs(t, err, trigger.ErrReplayConflict)

	// A pending replay blocks only its own original, not a sibling.
	res, err := e.svc.Accept(ctx, w.prod, trigger.Request{Workflow: "order", Recipients: recipients(2), Payload: map[string]any{"id": "A1"},
		Channels: []string{"sms"}, Source: "rest"})
	require.NoError(t, err)
	for _, o := range res.Notifications {
		finish(t, e, tid, o.ID, store.NotifFailed)
	}
	_, err = e.svc.Replay(ctx, w.prod, res.Notifications[0].ID)
	require.NoError(t, err)
	_, err = e.svc.Replay(ctx, w.prod, res.Notifications[1].ID)
	require.NoError(t, err, "a sibling in the same run")

	// Concurrent replays: one wins.
	_, failed4 := accept()
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins, conflicts := 0, 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.svc.Replay(ctx, w.prod, failed4)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				wins++
			} else if assert.ErrorIs(t, err, trigger.ErrReplayConflict) {
				conflicts++
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, 1, wins)
	assert.Equal(t, 7, conflicts)
}

// TestStreamScope: a stream's target must be in the caller's environment.
func TestStreamScope(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	res, err := e.svc.Accept(ctx, w.prod, trigger.Request{Workflow: "order", Recipients: recipients(1), Payload: map[string]any{"id": "A1"}, Source: "rest"})
	require.NoError(t, err)
	send := func(store.NotificationEvent) error { return nil }
	// A short deadline: a stream that wrongly opened would end with nil.
	ctx, cancelShort := context.WithTimeout(ctx, 2*time.Second)
	defer cancelShort()
	err = e.svc.StreamEvents(ctx, w.dev, trigger.StreamTarget{NotificationID: res.Notifications[0].ID}, uuid.Nil, send)
	require.ErrorIs(t, err, store.ErrNotFound, "a notification of another environment")
	err = e.svc.StreamEvents(ctx, w.dev, trigger.StreamTarget{RunID: res.Run.ID}, uuid.Nil, send)
	require.ErrorIs(t, err, store.ErrNotFound, "a run of another environment")
	// In its own environment the stream opens and ends with the context.
	cctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	require.NoError(t, e.svc.StreamEvents(cctx, w.prod, trigger.StreamTarget{RunID: res.Run.ID}, uuid.Nil, send), "a deadline ends it cleanly")
}
