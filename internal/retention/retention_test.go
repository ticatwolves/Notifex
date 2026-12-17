package retention_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/audit"
	"github.com/ticatwolves/notifex/internal/auth"
	"github.com/ticatwolves/notifex/internal/credential"
	"github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/db/partition"
	"github.com/ticatwolves/notifex/internal/devseed"
	"github.com/ticatwolves/notifex/internal/mail"
	"github.com/ticatwolves/notifex/internal/retention"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/entstore"
	"github.com/ticatwolves/notifex/internal/store/storetest"
	"github.com/ticatwolves/notifex/internal/tenant"
	"github.com/ticatwolves/notifex/internal/trigger"
)

// The retention jobs work across tenants, so these tests don't call
// t.Parallel: they run alone in this package's database.

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type env struct {
	st  *entstore.Store
	db  *sql.DB
	kp  *crypto.Local
	svc *retention.Service
	reg *prometheus.Registry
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
	reg := prometheus.NewRegistry()
	e := &env{st: st, db: db, kp: kp, svc: retention.New(st, db, quiet, reg), reg: reg, now: time.Now()}
	e.svc.SetClock(func() time.Time { return e.now })
	return e
}

func (e *env) tenant(t *testing.T, retentionDays *int) store.TenantID {
	t.Helper()
	ten, err := tenant.Provision(context.Background(), e.st, e.kp, audit.System, tenant.ProvisionInput{
		Name: "Acme", Slug: "r-" + strings.ReplaceAll(uuid.NewString()[:10], "-", ""), Plan: "free"})
	require.NoError(t, err)
	if retentionDays != nil {
		_, err = e.st.Policies().Put(context.Background(), ten.ID, nil, map[string]any{}, retentionDays)
		require.NoError(t, err)
	}
	return ten.ID
}

// uuidAt is a UUIDv7 for time t (rows whose created_at derives from the id).
func uuidAt(t time.Time) uuid.UUID {
	u := uuid.Must(uuid.NewV7())
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(t.UnixMilli()))
	copy(u[0:6], ms[2:8])
	return u
}

func (e *env) run(t *testing.T, tid store.TenantID, at time.Time) store.Run {
	t.Helper()
	ctx := context.Background()
	hash := sha256.Sum256([]byte(uuid.NewString()))
	require.NoError(t, e.st.Snapshots().Put(ctx, tid, hash[:], map[string]any{"workflow": "k"}, at))
	r, err := e.st.Runs().Create(ctx, tid, store.Run{ID: uuidAt(at), ApplicationID: uuid.Must(uuid.NewV7()), EnvironmentID: uuid.Must(uuid.NewV7()),
		WorkflowID: uuid.Must(uuid.NewV7()), WorkflowKey: "k", SnapshotHash: hash[:], Payload: []byte("payload-ct"),
		Source: "rest", ActorType: "api_key", ActorID: "k"})
	require.NoError(t, err)
	return r
}

// notif is a notification of r with personal data, terminal at terminal (nil: still pending).
func (e *env) notif(t *testing.T, tid store.TenantID, r store.Run, status string, terminal *time.Time) store.Notification {
	t.Helper()
	n := store.Notification{ID: uuid.Must(uuid.NewV7()), RunID: r.ID, ApplicationID: r.ApplicationID, EnvironmentID: r.EnvironmentID,
		ActionID: uuid.Must(uuid.NewV7()), Channel: "email", Status: status, Recipient: []byte("recipient-ct"), RecipientMasked: "a***@b***.test",
		CredentialMode: "platform", Provider: "platform", BillingBasis: "delivered", TerminalAt: terminal, WorkflowKey: "k"}
	require.NoError(t, e.st.Notifications().CreateBatch(context.Background(), tid, []store.Notification{n}))
	// Rendered content and the vendor response arrive with the outcome.
	_, err := e.db.ExecContext(context.Background(), `UPDATE notifications SET rendered_content = 'rendered-ct', vendor_response = 'vendor-ct' WHERE id = $1`, n.ID)
	require.NoError(t, err)
	return n
}

type pii struct {
	recipient, rendered, vendor bool
	purgedAt                    bool
}

func (e *env) pii(t *testing.T, id uuid.UUID) pii {
	t.Helper()
	var p pii
	require.NoError(t, e.db.QueryRowContext(context.Background(), `SELECT recipient IS NOT NULL, rendered_content IS NOT NULL,
		vendor_response IS NOT NULL, purged_at IS NOT NULL FROM notifications WHERE id = $1`, id).Scan(&p.recipient, &p.rendered, &p.vendor, &p.purgedAt))
	return p
}

func (e *env) runPayload(t *testing.T, id uuid.UUID) (has, purged bool) {
	t.Helper()
	require.NoError(t, e.db.QueryRowContext(context.Background(), `SELECT payload IS NOT NULL, purged_at IS NOT NULL FROM runs WHERE id = $1`, id).Scan(&has, &purged))
	return has, purged
}

var kept = pii{recipient: true, rendered: true, vendor: true}
var purged = pii{purgedAt: true}

func days(n int) *int { return &n }

// TestPurgeBoundaries: each tenant's retention (1-7 days, default 7) runs
// from terminal_at; pending notifications are never touched; a run's
// payload goes only when all its notifications are purged; a dry run
// changes nothing.
func TestPurgeBoundaries(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	base := time.Now().UTC()
	oneDay, threeDays, defaultT := e.tenant(t, days(1)), e.tenant(t, days(3)), e.tenant(t, nil)

	rA := e.run(t, oneDay, base)
	a := e.notif(t, oneDay, rA, store.NotifDelivered, &base)
	rC := e.run(t, threeDays, base)
	c := e.notif(t, threeDays, rC, store.NotifFailed, &base)
	rB := e.run(t, defaultT, base)
	b := e.notif(t, defaultT, rB, store.NotifSentUnconfirmed, &base)
	// A run with one finished and one still-pending notification.
	rMixed := e.run(t, oneDay, base)
	done := e.notif(t, oneDay, rMixed, store.NotifDelivered, &base)
	pending := e.notif(t, oneDay, rMixed, store.NotifRetrying, nil)

	at := func(d time.Duration) { e.now = base.Add(d) }

	// Dry run past every boundary: counted, nothing changed.
	at(30 * 24 * time.Hour)
	res, err := e.svc.Purge(ctx, false)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.Notifications, 4)
	for _, n := range []store.Notification{a, b, c, done, pending} {
		assert.Equal(t, kept, e.pii(t, n.ID), "dry run")
	}

	at(24*time.Hour - time.Minute)
	_, err = e.svc.Purge(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, kept, e.pii(t, a.ID), "just inside one day")

	at(24*time.Hour + time.Minute)
	_, err = e.svc.Purge(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, purged, e.pii(t, a.ID), "past one day")
	assert.Equal(t, purged, e.pii(t, done.ID))
	assert.Equal(t, kept, e.pii(t, c.ID), "three-day tenant")
	assert.Equal(t, kept, e.pii(t, b.ID), "default tenant")
	has, gone := e.runPayload(t, rA.ID)
	assert.False(t, has, "rA's only notification is purged: its payload goes")
	assert.True(t, gone)
	has, _ = e.runPayload(t, rMixed.ID)
	assert.True(t, has, "a pending notification keeps the run payload")

	at(3*24*time.Hour + time.Minute)
	_, err = e.svc.Purge(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, purged, e.pii(t, c.ID))
	assert.Equal(t, kept, e.pii(t, b.ID))

	at(7*24*time.Hour + time.Minute)
	_, err = e.svc.Purge(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, purged, e.pii(t, b.ID), "default is 7 days")

	at(90 * 24 * time.Hour)
	_, err = e.svc.Purge(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, kept, e.pii(t, pending.ID), "never purge a notification that hasn't finished")
	has, _ = e.runPayload(t, rMixed.ID)
	assert.True(t, has)

	// Idempotent.
	again, err := e.svc.Purge(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, 0, again.Notifications)
}

// TestNoPIIAfterRetention: a real trigger (encrypted payload and
// recipients), notifications finished, then the purge past retention:
// nothing personal is left, the metadata stays, and the API reports the
// payload as expired.
func TestNoPIIAfterRetention(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pepper := make([]byte, 32)
	_, _ = rand.Read(pepper)
	hasher, err := auth.NewHasher(base64.StdEncoding.EncodeToString(pepper))
	require.NoError(t, err)
	suffix := hex.EncodeToString(pepper[:5])
	seed, err := devseed.Run(ctx, e.st, e.kp, hasher, devseed.Options{TenantSlug: "p-" + suffix, OwnerEmail: "o" + suffix + "@example.com",
		AppKey: "shop", Env: store.EnvDev})
	require.NoError(t, err)
	_, err = e.st.Policies().Put(ctx, seed.Tenant.ID, nil, map[string]any{}, days(2))
	require.NoError(t, err)
	cipher := crypto.NewCipher(e.kp, e.st.Tenants(), crypto.CipherOptions{})
	ts := tenant.NewService(e.st, e.kp, &mail.Recorder{}, quiet, "https://console.test", tenant.DefaultPolicy)
	rk := make([]byte, 32)
	_, _ = rand.Read(rk)
	svc := trigger.NewService(e.st, ts, credential.NewService(e.st, cipher), cipher, nil,
		trigger.Config{RecipientHashKey: rk, PlatformSMSDailyCap: 1_000_000}, quiet, nil)
	p := auth.Principal{TenantID: seed.Tenant.ID, ApplicationID: seed.Application.ID, EnvironmentID: seed.Environment.ID,
		Environment: seed.Environment.Name, APIKeyID: seed.APIKey.Key.ID}
	res, err := svc.Accept(ctx, p, trigger.Request{Workflow: devseed.WorkflowKey,
		Payload:    map[string]any{"order_id": "SECRET-ORDER", "tracking_url": "https://example.test/t"},
		Recipients: []trigger.Recipient{{ID: "r1", Email: "ada@example.com", Phone: "+919876543210"}}})
	require.NoError(t, err)

	// Finish every notification the way the dispatcher would.
	now := time.Now().UTC()
	for _, o := range res.Notifications {
		st := store.NotifDelivered
		ok, err := e.st.Notifications().Update(ctx, p.TenantID, o.ID, []string{store.NotifQueued},
			store.NotificationChange{Status: &st, TerminalAt: &now, RenderedContent: []byte("rendered-ct"), VendorResponse: []byte("vendor-ct")}, now)
		require.NoError(t, err)
		require.True(t, ok)
	}
	e.now = now.Add(2*24*time.Hour + time.Hour)
	_, err = e.svc.Purge(ctx, true)
	require.NoError(t, err)

	var left int
	require.NoError(t, e.db.QueryRowContext(ctx, `SELECT count(*) FROM notifications WHERE tenant_id = $1
		AND (recipient IS NOT NULL OR rendered_content IS NOT NULL OR vendor_response IS NOT NULL OR purged_at IS NULL)`, p.TenantID.UUID()).Scan(&left))
	assert.Equal(t, 0, left, "no personal data on any notification")
	require.NoError(t, e.db.QueryRowContext(ctx, `SELECT count(*) FROM runs WHERE tenant_id = $1 AND (payload IS NOT NULL OR purged_at IS NULL)`,
		p.TenantID.UUID()).Scan(&left))
	assert.Equal(t, 0, left, "no payload on the run")

	v, err := svc.GetNotification(ctx, p, res.Notifications[0].ID)
	require.NoError(t, err)
	assert.NotNil(t, v.Notification.PurgedAt, "the API reports payload_expired")
	assert.Equal(t, store.NotifDelivered, v.Notification.Status, "metadata stays for 90 days")
	assert.Contains(t, v.Notification.RecipientMasked, "***")
	assert.NotEmpty(t, v.Events, "the timeline stays")
	run, err := svc.GetRun(ctx, p, res.Run.ID)
	require.NoError(t, err)
	assert.Nil(t, run.Run.Payload)
}

// TestCleanup: partitions, runs and snapshots older than 100 days go;
// newer ones and snapshots still in use stay; the dry run only lists.
func TestCleanup(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()
	parts := partition.New(e.db)
	for _, tbl := range retention.Tables {
		_, err := parts.Ensure(ctx, tbl, now.AddDate(0, 0, -130), 5)
		require.NoError(t, err)
	}
	tid := e.tenant(t, nil)
	old := e.run(t, tid, now.AddDate(0, 0, -120))
	recent := e.run(t, tid, now.AddDate(0, 0, -10))
	// An old snapshot still used by a recent run.
	shared := e.run(t, tid, now.AddDate(0, 0, -120))
	_, err := e.db.ExecContext(ctx, `UPDATE runs SET snapshot_hash = $1, created_at = $2 WHERE id = $3`, shared.SnapshotHash, now.AddDate(0, 0, -5), shared.ID)
	require.NoError(t, err)

	dry, err := e.svc.Cleanup(ctx, false)
	require.NoError(t, err)
	assert.NotEmpty(t, dry.Partitions, "lists due partitions")
	assert.GreaterOrEqual(t, dry.Runs, 1)
	for _, tbl := range retention.Tables {
		ps, err := parts.List(ctx, tbl)
		require.NoError(t, err)
		assert.True(t, ps[0].From.Before(now.AddDate(0, 0, -125)), "dry run drops nothing")
	}

	res, err := e.svc.Cleanup(ctx, true)
	require.NoError(t, err)
	assert.ElementsMatch(t, dry.Partitions, res.Partitions, "the dry run listed exactly what was dropped")
	for _, tbl := range retention.Tables {
		ps, err := parts.List(ctx, tbl)
		require.NoError(t, err)
		for _, p := range ps {
			assert.True(t, p.To.After(partition.Day(now.Add(-retention.MetadataRetention))), "%s: nothing older than 100 days", p.Name)
		}
	}
	count := func(q string, args ...any) int {
		var n int
		require.NoError(t, e.db.QueryRowContext(ctx, q, args...).Scan(&n))
		return n
	}
	assert.Equal(t, 0, count(`SELECT count(*) FROM runs WHERE id = $1`, old.ID), "old run deleted")
	assert.Equal(t, 0, count(`SELECT count(*) FROM config_snapshots WHERE tenant_id = $1 AND hash = $2`, tid.UUID(), old.SnapshotHash), "its snapshot too")
	assert.Equal(t, 1, count(`SELECT count(*) FROM runs WHERE id = $1`, recent.ID))
	assert.Equal(t, 1, count(`SELECT count(*) FROM config_snapshots WHERE tenant_id = $1 AND hash = $2`, tid.UUID(), shared.SnapshotHash),
		"an old snapshot still used by a recent run stays")

	require.NoError(t, e.svc.Coverage(ctx))
	cov := testutil.ToFloat64(gauge(t, e.reg, "notifex_partition_coverage_days", "notifications"))
	assert.GreaterOrEqual(t, cov, 1.0)
}

// gauge finds a labelled gauge in a registry.
func gauge(t *testing.T, reg *prometheus.Registry, name, table string) prometheus.Collector {
	t.Helper()
	mfs, err := reg.Gather()
	require.NoError(t, err)
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "table" && l.GetValue() == table {
					g := prometheus.NewGauge(prometheus.GaugeOpts{Name: "x"})
					g.Set(m.GetGauge().GetValue())
					return g
				}
			}
		}
	}
	t.Fatalf("metric %s{table=%s} not found", name, table)
	return nil
}
