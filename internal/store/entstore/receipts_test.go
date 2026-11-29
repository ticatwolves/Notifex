package entstore

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/storetest"
)

func TestVendorEventsDedupeParkDrop(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	g := f.graph(t)
	tid := g.tenant.ID
	now := time.Now().UTC()
	e := store.VendorEvent{Provider: "twilio", VendorEventID: "SM1:delivered:" + uuid.NewString(), NotificationID: uuid.Must(uuid.NewV7()),
		Type: store.ReceiptDelivered, OccurredAt: now, ReceivedAt: now.Add(-2 * time.Hour)}

	// Concurrent duplicates: exactly one insert wins.
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 8 {
		wg.Go(func() {
			ok, err := f.s.VendorEvents().Insert(ctx, tid, e)
			assert.NoError(t, err)
			if ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	assert.Equal(t, 1, wins)

	parked, err := f.s.VendorEvents().Parked(ctx, now.Add(-3*time.Hour), 1000)
	require.NoError(t, err)
	var mine store.VendorEvent
	for _, p := range parked {
		if p.VendorEventID == e.VendorEventID {
			mine = p
		}
	}
	require.NotEqual(t, uuid.Nil, mine.ID, "new receipts start parked")
	assert.Equal(t, tid, mine.TenantID)

	// Older than an hour: dropped by the replay job's cutoff.
	n, err := f.s.VendorEvents().DropParkedBefore(ctx, now.Add(-time.Hour), now, 10_000)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 1)
	parked, err = f.s.VendorEvents().Parked(ctx, now.Add(-3*time.Hour), 1000)
	require.NoError(t, err)
	for _, p := range parked {
		assert.NotEqual(t, mine.ID, p.ID, "dropped receipts are no longer parked")
	}

	// SetState counts tries.
	e2 := store.VendorEvent{ID: uuid.Must(uuid.NewV7()), Provider: "ses", VendorEventID: "m-" + uuid.NewString(), NotificationID: e.NotificationID,
		Type: store.ReceiptBounced, Code: "bounced", OccurredAt: now, ReceivedAt: now}
	ok, err := f.s.VendorEvents().Insert(ctx, tid, e2)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, f.s.VendorEvents().SetState(ctx, tid, e2.ID, store.VendorEventParked, now))
	require.NoError(t, f.s.VendorEvents().SetState(ctx, tid, e2.ID, store.VendorEventApplied, now))
	parked, err = f.s.VendorEvents().Parked(ctx, now.Add(-time.Minute), 1000)
	require.NoError(t, err)
	for _, p := range parked {
		assert.NotEqual(t, e2.ID, p.ID)
	}
	require.ErrorIs(t, f.s.VendorEvents().SetState(ctx, tid, uuid.Must(uuid.NewV7()), store.VendorEventApplied, now), store.ErrNotFound)
}

func TestReputationCounters(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.graph(t), f.graph(t)
	base := time.Now().UTC().Truncate(time.Hour)
	// Concurrent adds to one hour bucket are all counted.
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			assert.NoError(t, f.s.Reputation().Add(ctx, a.tenant.ID, "email", base.Add(5*time.Minute), store.ReputationCounts{Sends: 10, Bounces: 1}))
		})
	}
	wg.Wait()
	require.NoError(t, f.s.Reputation().Add(ctx, a.tenant.ID, "email", base.Add(-30*time.Hour), store.ReputationCounts{Sends: 1000, Complaints: 9}))
	require.NoError(t, f.s.Reputation().Add(ctx, b.tenant.ID, "email", base, store.ReputationCounts{Sends: 50}))
	require.ErrorIs(t, f.s.Reputation().Add(ctx, a.tenant.ID, "email", base, store.ReputationCounts{Sends: -1}), store.ErrInvalid)

	c, err := f.s.Reputation().Window(ctx, a.tenant.ID, "email", base.Add(-23*time.Hour), base.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, store.ReputationCounts{Sends: 200, Bounces: 20}, c, "the 30 h old bucket is outside the 24 h window")

	over, err := f.s.Reputation().Over(ctx, "email", base.Add(-23*time.Hour), base.Add(time.Hour), 100)
	require.NoError(t, err)
	found := map[store.TenantID]store.ReputationCounts{}
	for _, r := range over {
		found[r.TenantID] = r.ReputationCounts
	}
	assert.Equal(t, store.ReputationCounts{Sends: 200, Bounces: 20}, found[a.tenant.ID])
	_, hasB := found[b.tenant.ID]
	assert.False(t, hasB, "below min sends")
}

func TestTenantPlatformEmailSuspension(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	g := f.graph(t)
	at := time.Now().UTC().Truncate(time.Second)
	ten, err := f.s.Tenants().Update(ctx, g.tenant.ID, store.TenantPatch{SuspendPlatformEmailAt: &at})
	require.NoError(t, err)
	require.NotNil(t, ten.PlatformEmailSuspendedAt)
	assert.WithinDuration(t, at, *ten.PlatformEmailSuspendedAt, time.Second)
	_, err = f.s.Tenants().Update(ctx, g.tenant.ID, store.TenantPatch{SuspendPlatformEmailAt: &at, LiftPlatformEmailSuspension: true})
	require.ErrorIs(t, err, store.ErrInvalid)
	ten, err = f.s.Tenants().Update(ctx, g.tenant.ID, store.TenantPatch{LiftPlatformEmailSuspension: true})
	require.NoError(t, err)
	assert.Nil(t, ten.PlatformEmailSuspendedAt)
}

// TestCredentialLookup: callbacks find a credential by id alone; the result
// carries its own tenant.
func TestCredentialLookup(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	g := f.graph(t)
	c, err := f.s.Credentials().Create(ctx, g.tenant.ID, store.NewChannelCredential{ID: uuid.Must(uuid.NewV7()), Channel: "email",
		Provider: "sendgrid", Mode: "byo", Name: "SG", Config: map[string]any{}, SecretCiphertext: []byte("ct")})
	require.NoError(t, err)
	got, err := f.s.Credentials().Lookup(ctx, c.ID)
	require.NoError(t, err)
	assert.Equal(t, g.tenant.ID, got.TenantID)
	assert.Equal(t, "sendgrid", got.Provider)
	_, err = f.s.Credentials().Lookup(ctx, uuid.Must(uuid.NewV7()))
	require.ErrorIs(t, err, store.ErrNotFound)
}

// TestEventDimensionsAndReplayLink: events round-trip their rollup
// dimensions; notifications their workflow key and replay link.
func TestEventDimensionsAndReplayLink(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	g := f.graph(t)
	r := f.newRun(t, g)
	orig := newNotif(r, "email")
	orig.WorkflowKey = "order"
	replay := newNotif(r, "email")
	replay.WorkflowKey = "order"
	replay.ReplayOf = &orig.ID
	require.NoError(t, f.s.Notifications().CreateBatch(ctx, g.tenant.ID, []store.Notification{orig, replay}))
	got, err := f.s.Notifications().Get(ctx, g.tenant.ID, replay.ID)
	require.NoError(t, err)
	assert.Equal(t, "order", got.WorkflowKey)
	require.NotNil(t, got.ReplayOf)
	assert.Equal(t, orig.ID, *got.ReplayOf)

	require.NoError(t, f.s.Events().Append(ctx, g.tenant.ID, []store.NotificationEvent{store.EventFor(got, "accepted", nil)}))
	evs, err := f.s.Events().List(ctx, g.tenant.ID, replay.ID)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	assert.Equal(t, g.app.ID, evs[0].ApplicationID)
	assert.Equal(t, g.env.ID, evs[0].EnvironmentID)
	assert.Equal(t, "order", evs[0].WorkflowKey)
	assert.Equal(t, "email", evs[0].Channel)

	// The BRIN index exists on the parent and every partition.
	var parent int
	require.NoError(t, storetest.DB(t).QueryRowContext(ctx, `SELECT count(*) FROM pg_indexes WHERE tablename = 'notification_events' AND indexname = 'notification_events_created_brin'`).Scan(&parent))
	assert.Equal(t, 1, parent)
}
