package entstore

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/store"
)

func (f fixture) runAt(t *testing.T, g graph, envID uuid.UUID, key string, at time.Time, st store.RunStatus) store.Run {
	t.Helper()
	ctx := context.Background()
	hash := sha256.Sum256([]byte(uuid.NewString()))
	require.NoError(t, f.s.Snapshots().Put(ctx, g.tenant.ID, hash[:], map[string]any{"workflow": key}, at))
	r, err := f.s.Runs().Create(ctx, g.tenant.ID, store.Run{
		ID: v7At(at), ApplicationID: g.app.ID, EnvironmentID: envID, WorkflowID: uuid.Must(uuid.NewV7()),
		WorkflowKey: key, SnapshotHash: hash[:], Source: "rest", ActorType: "api_key", ActorID: "k", Status: st,
	})
	require.NoError(t, err)
	return r
}

func TestRunListFiltersAndPages(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	g := f.graph(t)
	tid := g.tenant.ID
	staging, err := f.s.Environments().Create(ctx, tid, g.app.ID, store.EnvStaging)
	require.NoError(t, err)
	base := time.Now().Add(-time.Hour)
	var prod []store.Run
	for i := range 5 {
		prod = append(prod, f.runAt(t, g, g.env.ID, "order", base.Add(time.Duration(i)*time.Minute), store.RunAccepted))
	}
	other := f.runAt(t, g, g.env.ID, "invoice", base.Add(10*time.Minute), store.RunFailed)
	stg := f.runAt(t, g, staging.ID, "order", base.Add(11*time.Minute), store.RunAccepted)

	ids := func(rs []store.Run) []uuid.UUID {
		out := make([]uuid.UUID, len(rs))
		for i, r := range rs {
			out[i] = r.ID
		}
		return out
	}
	env := g.env.ID
	all, err := f.s.Runs().List(ctx, tid, store.RunFilter{ApplicationID: g.app.ID})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{stg.ID, other.ID, prod[4].ID, prod[3].ID, prod[2].ID, prod[1].ID, prod[0].ID}, ids(all), "newest first, every environment")

	got, err := f.s.Runs().List(ctx, tid, store.RunFilter{ApplicationID: g.app.ID, EnvironmentID: &env})
	require.NoError(t, err)
	assert.NotContains(t, ids(got), stg.ID, "environment filter")
	got, err = f.s.Runs().List(ctx, tid, store.RunFilter{ApplicationID: g.app.ID, WorkflowKey: "invoice"})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{other.ID}, ids(got))
	failed := store.RunFailed
	got, err = f.s.Runs().List(ctx, tid, store.RunFilter{ApplicationID: g.app.ID, Status: &failed})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{other.ID}, ids(got))
	from, to := prod[1].CreatedAt, prod[3].CreatedAt
	got, err = f.s.Runs().List(ctx, tid, store.RunFilter{ApplicationID: g.app.ID, From: &from, To: &to})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{prod[2].ID, prod[1].ID}, ids(got), "from inclusive, to exclusive")

	// Keyset pages walk everything once.
	var walked []uuid.UUID
	p := store.Page{Limit: 3}
	for range 5 {
		page, err := f.s.Runs().List(ctx, tid, store.RunFilter{ApplicationID: g.app.ID, Page: p})
		require.NoError(t, err)
		walked = append(walked, ids(page)...)
		if len(page) < p.Limit {
			break
		}
		p.After = page[len(page)-1].ID
	}
	assert.Equal(t, ids(all), walked)

	// Tenant isolation: another tenant sees nothing with this app id.
	g2 := f.graph(t)
	got, err = f.s.Runs().List(ctx, g2.tenant.ID, store.RunFilter{ApplicationID: g.app.ID})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestRunCounts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	g := f.graph(t)
	tid := g.tenant.ID
	r1, r2, empty := f.newRun(t, g), f.newRun(t, g), f.newRun(t, g)
	var ns []store.Notification
	for _, st := range []string{store.NotifQueued, store.NotifSending, store.NotifSent, store.NotifDelivered, store.NotifDelivered,
		store.NotifFailed, store.NotifCanceled, store.NotifExpired, store.NotifSentUnconfirmed} {
		n := newNotif(r1, "email")
		n.Status = st
		ns = append(ns, n)
	}
	n2 := newNotif(r2, "sms")
	n2.Status = store.NotifFailed
	require.NoError(t, f.s.Notifications().CreateBatch(ctx, tid, append(ns, n2)))

	got, err := f.s.Runs().Counts(ctx, tid, []store.Run{r1, r2, empty})
	require.NoError(t, err)
	assert.Equal(t, store.RunCounts{Total: 9, Pending: 2, Sent: 1, Delivered: 2, Failed: 1, Canceled: 1, Other: 2}, got[r1.ID])
	assert.Equal(t, store.RunCounts{Total: 1, Failed: 1}, got[r2.ID])
	_, ok := got[empty.ID]
	assert.False(t, ok)
	got, err = f.s.Runs().Counts(ctx, tid, nil)
	require.NoError(t, err)
	assert.Empty(t, got)

	// Tenant isolation: the same run ids from another tenant count nothing.
	other := f.graph(t)
	got, err = f.s.Runs().Counts(ctx, other.tenant.ID, []store.Run{r1, r2})
	require.NoError(t, err)
	assert.Empty(t, got)
}

// TestEventsAfter: the stream's poll returns a run's (or one
// notification's) events after the cursor, before the grace cutoff, in id
// order, and nothing of another tenant.
func TestEventsAfter(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	g := f.graph(t)
	tid := g.tenant.ID
	r, other := f.newRun(t, g), f.newRun(t, g)
	a, b, c := newNotif(r, "email"), newNotif(r, "sms"), newNotif(other, "email")
	require.NoError(t, f.s.Notifications().CreateBatch(ctx, tid, []store.Notification{a, b, c}))
	// "now" is a little after the notifications were created.
	now := time.Now().UTC().Add(4 * time.Second)
	ev := func(n store.Notification, typ string, at time.Time) store.NotificationEvent {
		e := store.EventFor(n, typ, nil)
		e.ID = v7At(at)
		return e
	}
	e1, e2, e3, eOther := ev(a, "accepted", now.Add(-3*time.Second)), ev(b, "accepted", now.Add(-2*time.Second)), ev(a, "sent", now.Add(-time.Second)), ev(c, "accepted", now.Add(-2*time.Second))
	young := ev(b, "sent", now.Add(time.Second))
	require.NoError(t, f.s.Events().Append(ctx, tid, []store.NotificationEvent{e3, e1, young, eOther, e2}))

	ids := func(evs []store.NotificationEvent) []uuid.UUID {
		out := []uuid.UUID{}
		for _, e := range evs {
			out = append(out, e.ID)
		}
		return out
	}
	got, err := f.s.Events().After(ctx, tid, store.EventQuery{Run: &r, Before: now})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{e1.ID, e2.ID, e3.ID}, ids(got), "the run's events in id order; younger than the cutoff held back")
	got, err = f.s.Events().After(ctx, tid, store.EventQuery{Run: &r, After: e1.ID, Before: now.Add(2 * time.Second)})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{e2.ID, e3.ID, young.ID}, ids(got), "after the cursor, exclusive")
	got, err = f.s.Events().After(ctx, tid, store.EventQuery{NotificationID: a.ID, Before: now})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{e1.ID, e3.ID}, ids(got), "one notification")
	got, err = f.s.Events().After(ctx, tid, store.EventQuery{Run: &r, Before: now, Limit: 2})
	require.NoError(t, err)
	assert.Len(t, got, 2)

	// Tenant isolation.
	g2 := f.graph(t)
	got, err = f.s.Events().After(ctx, g2.tenant.ID, store.EventQuery{Run: &r, Before: now.Add(time.Hour)})
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = f.s.Events().After(ctx, g2.tenant.ID, store.EventQuery{NotificationID: a.ID, Before: now.Add(time.Hour)})
	require.NoError(t, err)
	assert.Empty(t, got)
}
