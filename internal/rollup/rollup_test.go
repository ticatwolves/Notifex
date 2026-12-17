package rollup_test

import (
	"context"
	"crypto/rand"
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
	"github.com/ticatwolves/notifex/internal/rollup"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/entstore"
	"github.com/ticatwolves/notifex/internal/store/storetest"
	"github.com/ticatwolves/notifex/internal/tenant"
)

// The rollup jobs work across tenants, so these tests don't call
// t.Parallel: they run alone in this package's database.

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type env struct {
	st  *entstore.Store
	db  *sql.DB
	kp  *crypto.Local
	svc *rollup.Service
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
	// A fixed clock mid-hour, so the trailing window is predictable.
	now := time.Now().UTC().Truncate(time.Hour).Add(30 * time.Minute)
	e := &env{st: st, db: db, kp: kp, svc: rollup.New(st, quiet, prometheus.NewRegistry()), now: now}
	e.svc.SetClock(func() time.Time { return e.now })
	parts := partition.New(db)
	for _, tbl := range []string{"notifications", "notification_events"} {
		_, err := parts.Ensure(context.Background(), tbl, now.AddDate(0, 0, -3), 5)
		require.NoError(t, err)
	}
	return e
}

type world struct {
	tid       store.TenantID
	app       store.Application
	prod, dev store.Environment
}

func (e *env) world(t *testing.T) world {
	t.Helper()
	ctx := context.Background()
	ten, err := tenant.Provision(ctx, e.st, e.kp, audit.System, tenant.ProvisionInput{
		Name: "Acme", Slug: "m-" + strings.ReplaceAll(uuid.NewString()[:10], "-", ""), Plan: "free"})
	require.NoError(t, err)
	w := world{tid: ten.ID}
	w.app, err = e.st.Applications().Create(ctx, ten.ID, store.NewApplication{Name: "Shop", Key: "shop"})
	require.NoError(t, err)
	w.prod, err = e.st.Environments().Create(ctx, ten.ID, w.app.ID, store.EnvProd)
	require.NoError(t, err)
	w.dev, err = e.st.Environments().Create(ctx, ten.ID, w.app.ID, store.EnvDev)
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

// notif is a notification identity created at `at` (its id carries the time).
func notif(w world, envID uuid.UUID, wf, ch string, at time.Time) store.Notification {
	return store.Notification{ID: v7At(at), ApplicationID: w.app.ID, EnvironmentID: envID, WorkflowKey: wf, Channel: ch}
}

// ev appends an event of n at time at.
func (e *env) ev(t *testing.T, w world, n store.Notification, typ string, at time.Time, detail map[string]any) {
	t.Helper()
	x := store.EventFor(n, typ, detail)
	x.ID = v7At(at)
	require.NoError(t, e.st.Events().Append(context.Background(), w.tid, []store.NotificationEvent{x}))
}

func (e *env) hourly(t *testing.T, w world, hour time.Time, wf, ch string) (counts [9]int64, dispatch, delivery []int64) {
	t.Helper()
	var d, r []byte
	err := e.db.QueryRowContext(context.Background(), `SELECT accepted, sent, delivered, failed, sent_unconfirmed, expired, canceled, deferred, retrying,
		dispatch_latency, delivery_latency FROM notification_rollups_hourly WHERE tenant_id = $1 AND hour = $2 AND workflow_key = $3 AND channel = $4`,
		w.tid.UUID(), hour, wf, ch).Scan(&counts[0], &counts[1], &counts[2], &counts[3], &counts[4], &counts[5], &counts[6], &counts[7], &counts[8], &d, &r)
	require.NoError(t, err)
	return counts, parse(d), parse(r)
}

func parse(b []byte) []int64 {
	var out []int64
	for _, f := range strings.Split(strings.Trim(string(b), "[]"), ",") {
		var n int64
		for _, c := range strings.TrimSpace(f) {
			n = n*10 + int64(c-'0')
		}
		out = append(out, n)
	}
	return out
}

func bucketOf(ms int64) int {
	i := 0
	for i < len(store.LatencyBounds) && ms >= store.LatencyBounds[i] {
		i++
	}
	return i
}

// TestRollupHourly: counts per measure and dimension, latency histograms
// (dispatch from the notification's id time to the dispatcher's sent
// event; delivery from sent to the delivered receipt), events without
// dimensions excluded, idempotent recompute, late events within the
// trailing window picked up and hours before it left final.
func TestRollupHourly(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	h := e.now.Truncate(time.Hour) // current hour
	t0 := h.Add(time.Minute)

	a := notif(w, w.prod.ID, "order", "email", t0)
	e.ev(t, w, a, "accepted", t0, map[string]any{"status": "queued"})
	e.ev(t, w, a, "sent", t0.Add(700*time.Millisecond), map[string]any{"attempt": 1})
	e.ev(t, w, a, "delivered", t0.Add(3*time.Second), map[string]any{"source": "receipt"})
	b := notif(w, w.prod.ID, "order", "email", t0.Add(time.Second))
	e.ev(t, w, b, "accepted", t0.Add(time.Second), nil)
	e.ev(t, w, b, "retrying", t0.Add(2*time.Second), nil)
	e.ev(t, w, b, "failed", t0.Add(4*time.Second), map[string]any{"code": "vendor_rejected"})
	c := notif(w, w.prod.ID, "order", "email", t0.Add(2*time.Second))
	e.ev(t, w, c, "rejected", t0.Add(2*time.Second), map[string]any{"code": "recipient_missing"})
	s := notif(w, w.dev.ID, "order", "sms", t0)
	e.ev(t, w, s, "accepted", t0, nil)
	e.ev(t, w, s, "delivered", t0.Add(20*time.Second), map[string]any{"attempt": 1}) // synchronous channel: dispatch latency
	// An event written before dimensions existed is excluded.
	legacy := store.NotificationEvent{ID: v7At(t0), NotificationID: v7At(t0), Type: "accepted"}
	require.NoError(t, e.st.Events().Append(ctx, w.tid, []store.NotificationEvent{legacy}))

	require.NoError(t, e.svc.Run(ctx))
	counts, disp, deliv := e.hourly(t, w, h, "order", "email")
	// accepted, sent, delivered, failed, sent_unconfirmed, expired, canceled, deferred, retrying
	assert.Equal(t, [9]int64{3, 1, 1, 2, 0, 0, 0, 0, 1}, counts, "a rejection counts as accepted and failed")
	want := make([]int64, len(store.LatencyBounds)+1)
	want[bucketOf(700)] = 1
	assert.Equal(t, want, disp, "dispatch latency: id time -> sent")
	want = make([]int64, len(store.LatencyBounds)+1)
	want[bucketOf(2300)] = 1
	assert.Equal(t, want, deliv, "delivery latency: sent -> receipt")
	counts, disp, _ = e.hourly(t, w, h, "order", "sms")
	assert.Equal(t, int64(1), counts[2])
	assert.Equal(t, int64(1), disp[bucketOf(20000)], "a synchronous delivery is a dispatch latency sample")

	// Idempotent.
	require.NoError(t, e.svc.Run(ctx))
	counts, _, _ = e.hourly(t, w, h, "order", "email")
	assert.Equal(t, int64(3), counts[0])

	// A late event two hours back is picked up; three hours back is final.
	e.ev(t, w, notif(w, w.prod.ID, "order", "email", h.Add(-2*time.Hour)), "accepted", h.Add(-2*time.Hour), nil)
	e.ev(t, w, notif(w, w.prod.ID, "order", "email", h.Add(-3*time.Hour)), "accepted", h.Add(-3*time.Hour), nil)
	require.NoError(t, e.svc.Run(ctx))
	counts, _, _ = e.hourly(t, w, h.Add(-2*time.Hour), "order", "email")
	assert.Equal(t, int64(1), counts[0])
	var n int
	require.NoError(t, e.db.QueryRowContext(ctx, `SELECT count(*) FROM notification_rollups_hourly WHERE tenant_id = $1 AND hour = $2`,
		w.tid.UUID(), h.Add(-3*time.Hour)).Scan(&n))
	assert.Equal(t, 0, n, "hours before the trailing window are not recomputed")

	// Daily rows are the sum of the hours.
	var acc, failed int64
	require.NoError(t, e.db.QueryRowContext(ctx, `SELECT sum(accepted), sum(failed) FROM notification_rollups_daily WHERE tenant_id = $1 AND channel = 'email'`,
		w.tid.UUID()).Scan(&acc, &failed))
	assert.Equal(t, int64(4), acc)
	assert.Equal(t, int64(2), failed)
}

// TestReads: metrics (grouping, filters, percentiles, environment names),
// failures (top codes, then the notifications of a code), usage, tenant
// isolation and RBAC.
func TestReads(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	h := e.now.Truncate(time.Hour)
	t0 := h.Add(time.Minute)
	for i, wf := range []string{"order", "order", "invoice"} {
		n := notif(w, w.prod.ID, wf, "email", t0.Add(time.Duration(i)*time.Second))
		e.ev(t, w, n, "accepted", t0.Add(time.Duration(i)*time.Second), nil)
		e.ev(t, w, n, "sent", t0.Add(time.Duration(i)*time.Second+200*time.Millisecond), nil)
	}
	d := notif(w, w.dev.ID, "order", "sms", t0)
	e.ev(t, w, d, "rejected", t0, map[string]any{"code": "recipient_missing"})

	// Failed notifications for the drill-down.
	hash := []byte(strings.Repeat("h", 32))
	require.NoError(t, e.st.Snapshots().Put(ctx, w.tid, hash, map[string]any{}, t0))
	r, err := e.st.Runs().Create(ctx, w.tid, store.Run{ID: v7At(t0), ApplicationID: w.app.ID, EnvironmentID: w.dev.ID, WorkflowID: uuid.Must(uuid.NewV7()),
		WorkflowKey: "order", SnapshotHash: hash, Source: "rest", ActorType: "api_key", ActorID: "k"})
	require.NoError(t, err)
	var failed []store.Notification
	for i := range 3 {
		failed = append(failed, store.Notification{ID: v7At(t0.Add(time.Duration(i) * time.Millisecond)), RunID: r.ID, ApplicationID: w.app.ID,
			EnvironmentID: w.dev.ID, ActionID: uuid.Must(uuid.NewV7()), Channel: "sms", Status: store.NotifFailed, LastErrorCode: "recipient_missing",
			RecipientMasked: "+91******1234", CredentialMode: "platform", Provider: "platform", BillingBasis: "sent", WorkflowKey: "order"})
	}
	other := failed[0]
	other.ID, other.LastErrorCode = v7At(t0.Add(5*time.Millisecond)), "vendor_rejected"
	require.NoError(t, e.st.Notifications().CreateBatch(ctx, w.tid, append(append([]store.Notification{}, failed...), other)))
	for _, n := range failed[:2] {
		_, err := e.st.Usage().Record(ctx, w.tid, store.UsageRecord{NotificationID: n.ID, Channel: "sms", CredentialMode: "platform",
			BillingBasis: "sent", BillableAt: t0})
		require.NoError(t, err)
	}
	require.NoError(t, e.svc.Run(ctx))

	owner := tenant.Actor{User: tenant.User{ID: uuid.Must(uuid.NewV7())}, TenantID: w.tid, Role: store.RoleOwner}
	viewer := owner
	viewer.Role = store.RoleViewer
	q := rollup.MetricsQuery{From: h.Add(-time.Hour), To: h.Add(time.Hour)}
	series, err := e.svc.Metrics(ctx, viewer, w.app.ID, q)
	require.NoError(t, err)
	require.Len(t, series, 1)
	require.Len(t, series[0].Points, 1)
	p := series[0].Points[0]
	assert.Equal(t, int64(4), p.Accepted)
	assert.Equal(t, int64(1), p.Failed)
	require.NotNil(t, p.Dispatch)
	assert.Equal(t, store.LatencyBounds[bucketOf(200)], p.Dispatch.P50, "estimated as the bucket's upper bound")
	assert.Nil(t, p.Delivery, "no samples")

	q.GroupBy = "workflow"
	series, err = e.svc.Metrics(ctx, viewer, w.app.ID, q)
	require.NoError(t, err)
	require.Len(t, series, 2)
	assert.Equal(t, "invoice", series[0].Group)
	assert.Equal(t, int64(1), series[0].Points[0].Accepted)
	q.GroupBy = "environment"
	series, err = e.svc.Metrics(ctx, viewer, w.app.ID, q)
	require.NoError(t, err)
	groups := []string{series[0].Group, series[1].Group}
	assert.ElementsMatch(t, []string{"dev", "prod"}, groups, "environment names, not ids")
	q.GroupBy, q.Filter = "", rollup.Filter{Channel: "sms"}
	series, err = e.svc.Metrics(ctx, viewer, w.app.ID, q)
	require.NoError(t, err)
	assert.Equal(t, int64(1), series[0].Points[0].Accepted)
	staging := store.EnvStaging
	q.Filter = rollup.Filter{Environment: &staging}
	series, err = e.svc.Metrics(ctx, viewer, w.app.ID, q)
	require.NoError(t, err)
	assert.Empty(t, series, "an environment the app doesn't have")
	q.Filter, q.Daily = rollup.Filter{}, true
	series, err = e.svc.Metrics(ctx, viewer, w.app.ID, rollup.MetricsQuery{From: h.Add(-time.Minute), To: h.Add(time.Hour), Daily: true})
	require.NoError(t, err)
	require.Len(t, series, 1, "a mid-day from includes that day")
	_, err = e.svc.Metrics(ctx, viewer, w.app.ID, rollup.MetricsQuery{From: h, To: h})
	require.ErrorIs(t, err, rollup.ErrInvalid)
	_, err = e.svc.Metrics(ctx, viewer, w.app.ID, rollup.MetricsQuery{From: e.now.Add(-40 * 24 * time.Hour), To: e.now})
	require.ErrorIs(t, err, rollup.ErrInvalid, "older than hourly retention")

	fr, err := e.svc.Failures(ctx, viewer, w.app.ID, rollup.FailureQuery{From: h, To: h.Add(time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, []store.CodeCount{{Code: "recipient_missing", Count: 1}}, fr.Codes)
	assert.Nil(t, fr.Notifications)
	fr, err = e.svc.Failures(ctx, viewer, w.app.ID, rollup.FailureQuery{From: h, To: h.Add(time.Hour), Code: "recipient_missing", Page: store.Page{Limit: 2}})
	require.NoError(t, err)
	require.Len(t, fr.Notifications, 2)
	assert.Equal(t, failed[2].ID, fr.Notifications[0].ID, "newest first")
	fr, err = e.svc.Failures(ctx, viewer, w.app.ID, rollup.FailureQuery{From: h, To: h.Add(time.Hour), Code: "recipient_missing",
		Page: store.Page{Limit: 2, After: fr.Notifications[1].ID}})
	require.NoError(t, err)
	require.Len(t, fr.Notifications, 1, "only this code")
	assert.Equal(t, failed[0].ID, fr.Notifications[0].ID)

	usage, err := e.svc.Usage(ctx, owner, e.now.Truncate(24*time.Hour), e.now.Truncate(24*time.Hour))
	require.NoError(t, err)
	require.Len(t, usage.Days, 1)
	assert.Equal(t, int64(2), usage.Days[0].Count)
	// Today's platform SMS against the tenant's limit (ADR-017 §8).
	assert.Equal(t, rollup.PlatformSMS{}, usage.PlatformSMS, "no limit, nothing reserved")
	limit := 50
	_, err = e.st.Tenants().Update(ctx, w.tid, store.TenantPatch{PlatformSMSDailyLimit: &limit})
	require.NoError(t, err)
	ok, err := e.st.SMSLimits().Reserve(ctx, w.tid, e.now, 12, limit)
	require.NoError(t, err)
	require.True(t, ok)
	usage, err = e.svc.Usage(ctx, owner, e.now.Truncate(24*time.Hour), e.now.Truncate(24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, rollup.PlatformSMS{Limit: 50, UsedToday: 12, Remaining: 38}, usage.PlatformSMS)
	_, err = e.svc.Usage(ctx, viewer, e.now, e.now)
	require.ErrorIs(t, err, tenant.ErrForbidden, "usage is admin/owner")

	// Another tenant sees nothing of this one.
	w2 := e.world(t)
	stranger := tenant.Actor{User: tenant.User{ID: uuid.Must(uuid.NewV7())}, TenantID: w2.tid, Role: store.RoleOwner}
	_, err = e.svc.Metrics(ctx, stranger, w.app.ID, rollup.MetricsQuery{From: h, To: h.Add(time.Hour)})
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = e.svc.Failures(ctx, stranger, w.app.ID, rollup.FailureQuery{From: h, To: h.Add(time.Hour), Code: "recipient_missing"})
	require.ErrorIs(t, err, store.ErrNotFound)
	usage, err = e.svc.Usage(ctx, stranger, e.now.Truncate(24*time.Hour), e.now)
	require.NoError(t, err)
	assert.Empty(t, usage.Days)
	assert.Equal(t, 0, usage.PlatformSMS.UsedToday, "another tenant's SMS count is its own")
	// The store's reads are tenant-scoped on their own, even given this app's id.
	rows, err := e.st.Rollups().Metrics(ctx, w2.tid, store.MetricsQuery{ApplicationID: w.app.ID, From: h.Add(-time.Hour), To: h.Add(time.Hour)})
	require.NoError(t, err)
	assert.Empty(t, rows)
	fq := store.FailureQuery{ApplicationID: w.app.ID, From: h, To: h.Add(time.Hour)}
	codes, err := e.st.Rollups().ErrorCodes(ctx, w2.tid, fq)
	require.NoError(t, err)
	assert.Empty(t, codes)
	ns, err := e.st.Rollups().Failed(ctx, w2.tid, fq, "recipient_missing", store.Page{})
	require.NoError(t, err)
	assert.Empty(t, ns)
}

// TestPrune: hourly rollups go after 35 days, daily and error rollups after 400.
func TestPrune(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	ins := func(table, col string, at time.Time) {
		extra, vals := "", ""
		if table == "error_rollups_daily" {
			extra, vals = ", code, count", ", 'x', 1"
		}
		_, err := e.db.ExecContext(ctx, `INSERT INTO `+table+` (id, tenant_id, application_id, environment_id, workflow_key, channel, `+col+extra+`, computed_at)
			VALUES (uuidv7(), $1, $2, $3, 'k', 'email', $4`+vals+`, now())`, w.tid.UUID(), w.app.ID, w.prod.ID, at)
		require.NoError(t, err)
	}
	ins("notification_rollups_hourly", "hour", e.now.Add(-36*24*time.Hour))
	ins("notification_rollups_hourly", "hour", e.now.Add(-34*24*time.Hour))
	ins("notification_rollups_daily", "day", e.now.Add(-401*24*time.Hour).Truncate(24*time.Hour))
	ins("notification_rollups_daily", "day", e.now.Add(-36*24*time.Hour).Truncate(24*time.Hour))
	ins("error_rollups_daily", "day", e.now.Add(-401*24*time.Hour).Truncate(24*time.Hour))
	require.NoError(t, e.svc.Prune(ctx))
	for table, want := range map[string]int{"notification_rollups_hourly": 1, "notification_rollups_daily": 1, "error_rollups_daily": 0} {
		var n int
		require.NoError(t, e.db.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE tenant_id = $1`, w.tid.UUID()).Scan(&n))
		assert.Equal(t, want, n, table)
	}
}
