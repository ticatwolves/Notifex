package receipt_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/receipt"
	"github.com/ticatwolves/notifex/internal/store"
)

// The sweeper and the reputation job work across tenants, so these tests
// don't call t.Parallel: Go runs them before the parallel tests resume, so
// no other test's rows are in flight.

// TestSweeper: delivery-billed notifications `sent` for 72 h become
// `sent_unconfirmed` (unbilled); sent-billed ones (platform SMS, push) and
// other statuses are never touched; dry run changes nothing.
func TestSweeper(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tid := e.tenant(t)
	stale := e.notif(t, tid, "email", "byo", "delivered", store.NotifSent)
	staleWA := e.notif(t, tid, "whatsapp", "byo", "delivered", store.NotifSent)
	platformSMS := e.notif(t, tid, "sms", "platform", "sent", store.NotifSent)
	push := e.notif(t, tid, "push", "byo", "sent", store.NotifSent)
	delivered := e.notif(t, tid, "email", "byo", "delivered", store.NotifDelivered)
	sending := e.notif(t, tid, "email", "byo", "delivered", store.NotifSending)

	// Not yet 72 h: nothing to do.
	res, err := e.svc.Sweep(ctx, true)
	require.NoError(t, err)
	for _, n := range []store.Notification{stale, staleWA} {
		assert.Equal(t, store.NotifSent, e.get(t, tid, n.ID).Status)
	}

	// 73 h later.
	e.clk.add(receipt.UnconfirmedAfter + time.Hour)
	res, err = e.svc.Sweep(ctx, false)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.Candidates, 2)
	assert.Equal(t, 0, res.Changed, "dry run")
	assert.Equal(t, store.NotifSent, e.get(t, tid, stale.ID).Status)

	res, err = e.svc.Sweep(ctx, true)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.Changed, 2)
	for _, n := range []store.Notification{stale, staleWA} {
		got := e.get(t, tid, n.ID)
		assert.Equal(t, store.NotifSentUnconfirmed, got.Status, n.Channel)
		assert.NotNil(t, got.TerminalAt)
		assert.Equal(t, 0, e.usage(t, n.ID), "not billed")
	}
	var dims int
	require.NoError(t, e.db.QueryRowContext(ctx, `SELECT count(*) FROM notification_events WHERE notification_id = $1 AND type = 'sent_unconfirmed'
		AND application_id = $2 AND workflow_key = 'k' AND channel = 'email'`, stale.ID, stale.ApplicationID).Scan(&dims))
	assert.Equal(t, 1, dims, "sweeper events carry the rollup dimensions")
	assert.Equal(t, store.NotifSent, e.get(t, tid, platformSMS.ID).Status, "billed on sent: never swept")
	assert.Equal(t, store.NotifSent, e.get(t, tid, push.ID).Status, "billed on sent: never swept")
	assert.Equal(t, store.NotifDelivered, e.get(t, tid, delivered.ID).Status)
	assert.Equal(t, store.NotifSending, e.get(t, tid, sending.ID).Status)

	// Idempotent; and a late receipt still delivers and bills.
	res, err = e.svc.Sweep(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, 0, res.Changed)
	_, err = e.svc.Ingest(ctx, tid, ev(stale, store.ReceiptDelivered))
	require.NoError(t, err)
	assert.Equal(t, store.NotifDelivered, e.get(t, tid, stale.ID).Status)
	assert.Equal(t, 1, e.usage(t, stale.ID))
}

func TestReputationSuspension(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	now := time.Now()
	add := func(tid store.TenantID, c store.ReputationCounts, at time.Time) {
		require.NoError(t, e.st.Reputation().Add(ctx, tid, "email", at, c))
	}
	bouncy, complainy, small, edge, old := e.tenant(t), e.tenant(t), e.tenant(t), e.tenant(t), e.tenant(t)
	add(bouncy, store.ReputationCounts{Sends: 200, Bounces: 11}, now)                        // 5.5 %
	add(complainy, store.ReputationCounts{Sends: 200, Complaints: 1}, now.Add(-2*time.Hour)) // 0.5 %
	add(small, store.ReputationCounts{Sends: 50, Bounces: 25}, now)                          // under 100 sends
	add(edge, store.ReputationCounts{Sends: 1000, Bounces: 50, Complaints: 1}, now)          // exactly at the limits
	add(old, store.ReputationCounts{Sends: 500, Bounces: 400}, now.Add(-30*time.Hour))       // outside the window

	got, err := e.svc.CheckReputation(ctx, false)
	require.NoError(t, err)
	over := map[store.TenantID]receipt.Suspension{}
	for _, s := range got {
		over[s.TenantID] = s
		assert.False(t, s.Applied, "dry run")
	}
	assert.Contains(t, over, bouncy)
	assert.Contains(t, over, complainy)
	for _, tid := range []store.TenantID{small, edge, old} {
		assert.NotContains(t, over, tid)
	}
	ten, err := e.st.Tenants().Get(ctx, bouncy)
	require.NoError(t, err)
	assert.Nil(t, ten.PlatformEmailSuspendedAt)

	got, err = e.svc.CheckReputation(ctx, true)
	require.NoError(t, err)
	applied := 0
	for _, s := range got {
		if s.TenantID == bouncy || s.TenantID == complainy {
			assert.True(t, s.Applied)
			applied++
		}
	}
	assert.Equal(t, 2, applied)
	for _, tid := range []store.TenantID{bouncy, complainy} {
		ten, err := e.st.Tenants().Get(ctx, tid)
		require.NoError(t, err)
		assert.NotNil(t, ten.PlatformEmailSuspendedAt)
		evs, err := e.st.Audit().List(ctx, tid, store.Page{})
		require.NoError(t, err)
		found := false
		for _, a := range evs {
			found = found || a.Action == "tenant.platform_email.suspend"
		}
		assert.True(t, found, "suspension is audited")
	}
	// Already suspended: not applied again.
	got, err = e.svc.CheckReputation(ctx, true)
	require.NoError(t, err)
	for _, s := range got {
		assert.False(t, s.Applied)
	}
}
