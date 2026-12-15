package runs_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/audit"
	"github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/db/partition"
	"github.com/ticatwolves/notifex/internal/runs"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/entstore"
	"github.com/ticatwolves/notifex/internal/store/storetest"
	"github.com/ticatwolves/notifex/internal/tenant"
)

// The finalizer works across tenants, so these tests don't call
// t.Parallel: they run alone in this package's database.

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type env struct {
	st  *entstore.Store
	db  *sql.DB
	kp  *crypto.Local
	svc *runs.Service
	now time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	mk := make([]byte, 32)
	_, _ = rand.Read(mk)
	kp, err := crypto.NewLocal(mk)
	require.NoError(t, err)
	db := storetest.DB(t)
	st := entstore.New(storetest.Pools(t))
	e := &env{st: st, db: db, kp: kp, svc: runs.New(st, quiet, prometheus.NewRegistry()), now: time.Now().UTC()}
	parts := partition.New(db)
	for _, tbl := range []string{"notifications", "notification_events"} {
		_, err := parts.Ensure(context.Background(), tbl, e.now.AddDate(0, 0, -12), 14)
		require.NoError(t, err)
	}
	e.svc.SetClock(func() time.Time { return e.now })
	return e
}

type world struct {
	tid      store.TenantID
	app      store.Application
	prod     store.Environment
	staging  store.Environment
	otherApp store.Application
}

func (e *env) world(t *testing.T) world {
	t.Helper()
	ctx := context.Background()
	ten, err := tenant.Provision(ctx, e.st, e.kp, audit.System, tenant.ProvisionInput{
		Name: "Acme", Slug: "u-" + strings.ReplaceAll(uuid.NewString()[:10], "-", ""), Plan: "free"})
	require.NoError(t, err)
	w := world{tid: ten.ID}
	w.app, err = e.st.Applications().Create(ctx, ten.ID, store.NewApplication{Name: "Shop", Key: "shop"})
	require.NoError(t, err)
	w.prod, err = e.st.Environments().Create(ctx, ten.ID, w.app.ID, store.EnvProd)
	require.NoError(t, err)
	w.staging, err = e.st.Environments().Create(ctx, ten.ID, w.app.ID, store.EnvStaging)
	require.NoError(t, err)
	w.otherApp, err = e.st.Applications().Create(ctx, ten.ID, store.NewApplication{Name: "Blog", Key: "blog"})
	require.NoError(t, err)
	return w
}

func v7At(at time.Time) uuid.UUID {
	u := uuid.Must(uuid.NewV7())
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(at.UnixMilli()))
	copy(u[0:6], ms[2:8])
	return u
}

// run creates a run at time at with one notification per status.
func (e *env) run(t *testing.T, w world, envID uuid.UUID, at time.Time, st store.RunStatus, statuses ...string) store.Run {
	t.Helper()
	ctx := context.Background()
	hash := sha256.Sum256([]byte(uuid.NewString()))
	require.NoError(t, e.st.Snapshots().Put(ctx, w.tid, hash[:], map[string]any{"workflow": "order"}, at))
	var terminal *time.Time
	if st == store.RunCompleted || st == store.RunFailed || st == store.RunPartiallyFailed {
		terminal = &at
	}
	r, err := e.st.Runs().Create(ctx, w.tid, store.Run{ID: v7At(at), ApplicationID: w.app.ID, EnvironmentID: envID,
		WorkflowID: uuid.Must(uuid.NewV7()), WorkflowKey: "order", SnapshotHash: hash[:], Source: "rest",
		ActorType: "api_key", ActorID: "k", Status: st, TerminalAt: terminal})
	require.NoError(t, err)
	var ns []store.Notification
	for i, s := range statuses {
		n := store.Notification{ID: v7At(at.Add(time.Duration(i+1) * time.Millisecond)), RunID: r.ID, ApplicationID: w.app.ID, EnvironmentID: envID,
			ActionID: uuid.Must(uuid.NewV7()), Channel: "email", Status: s, Recipient: []byte("ct"), RecipientMasked: "a***@b***.test",
			CredentialMode: "platform", Provider: "platform", BillingBasis: "delivered", WorkflowKey: "order"}
		if s != store.NotifQueued && s != store.NotifDeferred && s != store.NotifSending && s != store.NotifRetrying {
			tt := at.Add(time.Minute * time.Duration(i+1))
			n.TerminalAt = &tt
		}
		ns = append(ns, n)
	}
	require.NoError(t, e.st.Notifications().CreateBatch(ctx, w.tid, ns))
	return r
}

func (e *env) status(t *testing.T, w world, id uuid.UUID) (store.RunStatus, *time.Time) {
	t.Helper()
	r, err := e.st.Runs().Get(context.Background(), w.tid, id)
	require.NoError(t, err)
	return r.Status, r.TerminalAt
}

func (e *env) setNotif(t *testing.T, runID uuid.UUID, from, to string) {
	t.Helper()
	res, err := e.db.ExecContext(context.Background(), `UPDATE notifications SET status = $1, terminal_at = now() WHERE run_id = $2 AND status = $3`, to, runID, from)
	require.NoError(t, err)
	n, _ := res.RowsAffected()
	require.EqualValues(t, 1, n)
}

// TestSettleDerivesStatus: ADR-016 §3's rules, one case per row.
func TestSettleDerivesStatus(t *testing.T) {
	e := newEnv(t)
	w := e.world(t)
	at := e.now.Add(-time.Hour)
	cases := []struct {
		name     string
		statuses []string
		want     store.RunStatus
		terminal bool
	}{
		{"all queued", []string{store.NotifQueued, store.NotifDeferred}, store.RunAccepted, false},
		{"one sending", []string{store.NotifQueued, store.NotifSending}, store.RunProcessing, false},
		{"retrying after a send", []string{store.NotifSent, store.NotifRetrying}, store.RunProcessing, false},
		{"all delivered or sent", []string{store.NotifDelivered, store.NotifSent}, store.RunCompleted, true},
		{"none sent", []string{store.NotifFailed, store.NotifExpired, store.NotifSuppressed}, store.RunFailed, true},
		{"mixed", []string{store.NotifDelivered, store.NotifFailed}, store.RunPartiallyFailed, true},
		{"unconfirmed counts as not sent", []string{store.NotifDelivered, store.NotifSentUnconfirmed}, store.RunPartiallyFailed, true},
	}
	ids := make([]uuid.UUID, len(cases))
	for i, c := range cases {
		ids[i] = e.run(t, w, w.prod.ID, at.Add(time.Duration(i)*time.Second), store.RunAccepted, c.statuses...).ID
	}
	res, err := e.svc.Settle(context.Background())
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.Evaluated, len(cases))
	for i, c := range cases {
		st, term := e.status(t, w, ids[i])
		assert.Equal(t, c.want, st, c.name)
		assert.Equal(t, c.terminal, term != nil, c.name+": terminal_at")
	}
	_, term := e.status(t, w, ids[5])
	assert.WithinDuration(t, at.Add(5*time.Second+2*time.Minute), *term, time.Second, "terminal_at is the last notification's")

	again, err := e.svc.Settle(context.Background())
	require.NoError(t, err)
	assert.Empty(t, again.Changes, "idempotent")
}

// TestSettleReevaluates: progress moves a run along; a late bounce
// reopens a completed run within the window but not after it; canceled
// runs and runs without notifications are never touched.
func TestSettleReevaluates(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	at := e.now.Add(-time.Hour)
	r := e.run(t, w, w.prod.ID, at, store.RunAccepted, store.NotifQueued, store.NotifQueued)
	_, err := e.svc.Settle(ctx)
	require.NoError(t, err)
	st, _ := e.status(t, w, r.ID)
	assert.Equal(t, store.RunAccepted, st)

	_, err = e.db.ExecContext(ctx, `UPDATE notifications SET status = 'delivered', terminal_at = now() WHERE run_id = $1`, r.ID)
	require.NoError(t, err)
	_, err = e.svc.Settle(ctx)
	require.NoError(t, err)
	st, _ = e.status(t, w, r.ID)
	assert.Equal(t, store.RunCompleted, st)

	// A late bounce: completed -> partially_failed.
	e.setNotifOne(t, r.ID, store.NotifDelivered, store.NotifFailed)
	res, err := e.svc.Settle(ctx)
	require.NoError(t, err)
	st, _ = e.status(t, w, r.ID)
	assert.Equal(t, store.RunPartiallyFailed, st)
	assert.Contains(t, res.Changes, store.RunChange{TenantID: w.tid, RunID: r.ID, From: store.RunCompleted, To: store.RunPartiallyFailed})

	// Past the window, a settled run is final.
	old := e.run(t, w, w.prod.ID, e.now.Add(-6*24*time.Hour), store.RunCompleted, store.NotifDelivered)
	_, err = e.db.ExecContext(ctx, `UPDATE runs SET terminal_at = $1 WHERE id = $2`, e.now.Add(-runs.SettledWindow-time.Hour), old.ID)
	require.NoError(t, err)
	e.setNotif(t, old.ID, store.NotifDelivered, store.NotifFailed)
	_, err = e.svc.Settle(ctx)
	require.NoError(t, err)
	st, _ = e.status(t, w, old.ID)
	assert.Equal(t, store.RunCompleted, st, "settled more than 4 days ago")

	// An old unsettled run (scheduled a week ahead) is still evaluated.
	sched := e.run(t, w, w.prod.ID, e.now.Add(-8*24*time.Hour), store.RunAccepted, store.NotifDeferred)
	e.setNotif(t, sched.ID, store.NotifDeferred, store.NotifDelivered)
	_, err = e.svc.Settle(ctx)
	require.NoError(t, err)
	st, _ = e.status(t, w, sched.ID)
	assert.Equal(t, store.RunCompleted, st, "unsettled runs have no age limit")

	canceled := e.run(t, w, w.prod.ID, at.Add(time.Second), store.RunCanceled, store.NotifDelivered)
	none := e.run(t, w, w.prod.ID, at.Add(2*time.Second), store.RunAccepted)
	_, err = e.svc.Settle(ctx)
	require.NoError(t, err)
	st, _ = e.status(t, w, canceled.ID)
	assert.Equal(t, store.RunCanceled, st)
	st, _ = e.status(t, w, none.ID)
	assert.Equal(t, store.RunAccepted, st)
}

func (e *env) setNotifOne(t *testing.T, runID uuid.UUID, from, to string) {
	t.Helper()
	_, err := e.db.ExecContext(context.Background(), `UPDATE notifications SET status = $1 WHERE id = (
		SELECT id FROM notifications WHERE run_id = $2 AND status = $3 ORDER BY id LIMIT 1)`, to, runID, from)
	require.NoError(t, err)
}

// TestSettleLosesToConcurrentChange: the write matches the status it read,
// so a run canceled between the read and the write stays canceled.
func TestSettleLosesToConcurrentChange(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	r := e.run(t, w, w.prod.ID, e.now.Add(-time.Minute), store.RunAccepted, store.NotifDelivered)
	tx, err := e.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `UPDATE runs SET status = 'canceled' WHERE id = $1`, r.ID)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.Settle(ctx) // blocks on the row lock
		done <- err
	}()
	time.Sleep(200 * time.Millisecond)
	require.NoError(t, tx.Commit())
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("settle did not finish")
	}
	st, _ := e.status(t, w, r.ID)
	assert.Equal(t, store.RunCanceled, st)
}

// TestConsoleReads: any member reads an application's runs across its
// environments with counts and filters; runs and notifications of another
// application are not found.
func TestConsoleReads(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	at := e.now.Add(-time.Hour)
	p := e.run(t, w, w.prod.ID, at, store.RunAccepted, store.NotifDelivered, store.NotifFailed)
	s := e.run(t, w, w.staging.ID, at.Add(time.Second), store.RunAccepted, store.NotifQueued)
	viewer := tenant.Actor{User: tenant.User{ID: uuid.Must(uuid.NewV7())}, TenantID: w.tid, Role: store.RoleViewer}
	// A run of the tenant's other application never shows in this one's list.
	otherEnv, err := e.st.Environments().Create(ctx, w.tid, w.otherApp.ID, store.EnvProd)
	require.NoError(t, err)
	ow := w
	ow.app = w.otherApp
	e.run(t, ow, otherEnv.ID, at.Add(2*time.Second), store.RunAccepted, store.NotifQueued)

	list, err := e.svc.List(ctx, viewer, w.app.ID, runs.Query{})
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, s.ID, list[0].Run.ID)
	assert.Equal(t, store.EnvStaging, list[0].Environment)
	assert.Equal(t, store.RunCounts{Total: 2, Delivered: 1, Failed: 1}, list[1].Counts)

	prod := store.EnvProd
	list, err = e.svc.List(ctx, viewer, w.app.ID, runs.Query{Environment: &prod})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, p.ID, list[0].Run.ID)
	dev := store.EnvDev
	list, err = e.svc.List(ctx, viewer, w.app.ID, runs.Query{Environment: &dev})
	require.NoError(t, err)
	assert.Empty(t, list, "an environment the app doesn't have")

	v, err := e.svc.Get(ctx, viewer, w.app.ID, p.ID)
	require.NoError(t, err)
	assert.Len(t, v.Notifications, 2)
	assert.Equal(t, store.EnvProd, v.Environment)
	assert.Equal(t, 2, v.Counts.Total)
	n, err := e.svc.GetNotification(ctx, viewer, w.app.ID, v.Notifications[0].ID)
	require.NoError(t, err)
	assert.Nil(t, n.Notification.Recipient, "never ciphertext")

	_, err = e.svc.List(ctx, viewer, uuid.Must(uuid.NewV7()), runs.Query{})
	require.ErrorIs(t, err, store.ErrNotFound, "unknown application")
	_, err = e.svc.Get(ctx, viewer, w.otherApp.ID, p.ID)
	require.ErrorIs(t, err, store.ErrNotFound, "run of another application")
	_, err = e.svc.GetNotification(ctx, viewer, w.otherApp.ID, v.Notifications[0].ID)
	require.ErrorIs(t, err, store.ErrNotFound, "notification of another application")

	// Another tenant's member can't read them.
	w2 := e.world(t)
	stranger := tenant.Actor{User: tenant.User{ID: uuid.Must(uuid.NewV7())}, TenantID: w2.tid, Role: store.RoleOwner}
	_, err = e.svc.Get(ctx, stranger, w.app.ID, p.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = e.svc.List(ctx, stranger, w.app.ID, runs.Query{})
	require.ErrorIs(t, err, store.ErrNotFound)

	// No role, no read.
	_, err = e.svc.List(ctx, tenant.Actor{TenantID: w.tid, Role: "nobody"}, w.app.ID, runs.Query{})
	require.ErrorIs(t, err, tenant.ErrForbidden)
}
