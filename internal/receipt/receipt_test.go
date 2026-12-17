package receipt_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/audit"
	"github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/receipt"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/entstore"
	"github.com/ticatwolves/notifex/internal/store/storetest"
	"github.com/ticatwolves/notifex/internal/tenant"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// TestDecide covers every (status, receipt) pair against ADR-015 §1.
func TestDecide(t *testing.T) {
	t.Parallel()
	pre := []string{store.NotifQueued, store.NotifDeferred, store.NotifSending, store.NotifRetrying}
	sent := []string{store.NotifSent, store.NotifSentUnconfirmed}
	terminal := []string{store.NotifFailed, store.NotifExpired, store.NotifCanceled, store.NotifSuppressed}
	all := []string{store.ReceiptDelivered, store.ReceiptBounced, store.ReceiptComplained, store.ReceiptSoftBounced,
		store.ReceiptDeferred, store.ReceiptSent, store.ReceiptOpened, store.ReceiptRead}
	want := func(status, r string) receipt.Decision {
		switch {
		case contains(pre, status):
			if r == store.ReceiptDelivered || r == store.ReceiptBounced {
				return receipt.Decision{Action: receipt.Park}
			}
			return receipt.Decision{Action: receipt.EventOnly}
		case contains(sent, status):
			switch r {
			case store.ReceiptDelivered:
				return receipt.Decision{Action: receipt.Transition, To: store.NotifDelivered}
			case store.ReceiptBounced:
				return receipt.Decision{Action: receipt.Transition, To: store.NotifFailed}
			case store.ReceiptSent:
				return receipt.Decision{Action: receipt.Ignore}
			}
			return receipt.Decision{Action: receipt.EventOnly}
		case status == store.NotifDelivered:
			if r == store.ReceiptDelivered || r == store.ReceiptSent {
				return receipt.Decision{Action: receipt.Ignore}
			}
			return receipt.Decision{Action: receipt.EventOnly}
		default:
			if r == store.ReceiptSent {
				return receipt.Decision{Action: receipt.Ignore}
			}
			return receipt.Decision{Action: receipt.EventOnly}
		}
	}
	statuses := append(append(append(append([]string{}, pre...), sent...), store.NotifDelivered), terminal...)
	for _, st := range statuses {
		for _, r := range all {
			assert.Equal(t, want(st, r), receipt.Decide(st, r), "%s + %s", st, r)
		}
	}
	// The properties that matter, stated directly.
	for _, r := range all {
		d := receipt.Decide(store.NotifDelivered, r)
		assert.NotEqual(t, receipt.Transition, d.Action, "nothing moves a delivered notification (%s)", r)
	}
	for _, st := range terminal {
		assert.NotEqual(t, receipt.Transition, receipt.Decide(st, store.ReceiptDelivered).Action, "terminal %s stays", st)
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

type env struct {
	st  *entstore.Store
	db  *sql.DB
	svc *receipt.Service
	clk *clock
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func newEnv(t *testing.T) env {
	t.Helper()
	db := storetest.DB(t)
	st := entstore.New(storetest.Pools(t))
	svc := receipt.New(st, quiet, nil)
	c := &clock{t: time.Now()}
	svc.SetClock(c.now)
	return env{st: st, db: db, svc: svc, clk: c}
}

func (e env) tenant(t *testing.T) store.TenantID {
	t.Helper()
	mk := make([]byte, 32)
	_, _ = rand.Read(mk)
	kp, err := crypto.NewLocal(mk)
	require.NoError(t, err)
	ten, err := tenant.Provision(context.Background(), e.st, kp, audit.System, tenant.ProvisionInput{
		Name: "Acme", Slug: "r-" + strings.ReplaceAll(uuid.NewString()[:10], "-", ""), Plan: "free"})
	require.NoError(t, err)
	return ten.ID
}

// notif creates a notification in status (no real run graph is needed:
// runs and notifications carry no foreign keys to configuration).
func (e env) notif(t *testing.T, tid store.TenantID, channel, mode, basis, status string) store.Notification {
	t.Helper()
	ctx := context.Background()
	hash := sha256.Sum256([]byte(uuid.NewString()))
	require.NoError(t, e.st.Snapshots().Put(ctx, tid, hash[:], map[string]any{"workflow": "k"}, time.Now()))
	r, err := e.st.Runs().Create(ctx, tid, store.Run{ID: uuid.Must(uuid.NewV7()), ApplicationID: uuid.Must(uuid.NewV7()),
		EnvironmentID: uuid.Must(uuid.NewV7()), WorkflowID: uuid.Must(uuid.NewV7()), WorkflowKey: "k", SnapshotHash: hash[:],
		Payload: []byte("ct"), Source: "rest", ActorType: "api_key", ActorID: "k"})
	require.NoError(t, err)
	n := store.Notification{ID: uuid.Must(uuid.NewV7()), RunID: r.ID, ApplicationID: r.ApplicationID, EnvironmentID: r.EnvironmentID,
		ActionID: uuid.Must(uuid.NewV7()), Channel: channel, Status: status, Recipient: []byte("enc"), RecipientMasked: "a***@b***.test",
		CredentialMode: mode, Provider: "x", BillingBasis: basis, WorkflowKey: "k"}
	require.NoError(t, e.st.Notifications().CreateBatch(ctx, tid, []store.Notification{n}))
	return n
}

func (e env) get(t *testing.T, tid store.TenantID, id uuid.UUID) store.Notification {
	t.Helper()
	n, err := e.st.Notifications().Get(context.Background(), tid, id)
	require.NoError(t, err)
	return n
}

func (e env) usage(t *testing.T, id uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, e.db.QueryRowContext(context.Background(), `SELECT count(*) FROM usage_records WHERE notification_id = $1`, id).Scan(&n))
	return n
}

func ev(n store.Notification, typ string) receipt.Event {
	return receipt.Event{Provider: "sendgrid", VendorEventID: typ + "-" + uuid.NewString(), NotificationID: n.ID, Type: typ, OccurredAt: time.Now()}
}

func TestDeliveredBillsOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	tid := e.tenant(t)
	n := e.notif(t, tid, "email", "byo", "delivered", store.NotifSent)

	r := ev(n, store.ReceiptDelivered)
	state, err := e.svc.Ingest(ctx, tid, r)
	require.NoError(t, err)
	assert.Equal(t, store.VendorEventApplied, state)
	got := e.get(t, tid, n.ID)
	assert.Equal(t, store.NotifDelivered, got.Status)
	assert.NotNil(t, got.TerminalAt)
	assert.Equal(t, 1, e.usage(t, n.ID), "BYO email bills on delivery")
	var dims int
	require.NoError(t, e.db.QueryRowContext(ctx, `SELECT count(*) FROM notification_events WHERE notification_id = $1 AND type = 'delivered'
		AND application_id = $2 AND environment_id = $3 AND workflow_key = 'k' AND channel = 'email'`, n.ID, n.ApplicationID, n.EnvironmentID).Scan(&dims))
	assert.Equal(t, 1, dims, "receipt events carry the rollup dimensions")

	// The vendor retries the same event; a second delivered event arrives.
	state, err = e.svc.Ingest(ctx, tid, r)
	require.NoError(t, err)
	assert.Equal(t, "duplicate", state)
	state, err = e.svc.Ingest(ctx, tid, ev(n, store.ReceiptDelivered))
	require.NoError(t, err)
	assert.Equal(t, store.VendorEventIgnored, state)
	// A late bounce never overrides delivered.
	state, err = e.svc.Ingest(ctx, tid, ev(n, store.ReceiptBounced))
	require.NoError(t, err)
	assert.Equal(t, store.VendorEventApplied, state, "recorded on the timeline")
	assert.Equal(t, store.NotifDelivered, e.get(t, tid, n.ID).Status)
	assert.Equal(t, 1, e.usage(t, n.ID))
}

func TestConcurrentReceiptsBillOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	tid := e.tenant(t)
	n := e.notif(t, tid, "sms", "byo", "delivered", store.NotifSent)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			_, err := e.svc.Ingest(ctx, tid, ev(n, store.ReceiptDelivered))
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.Equal(t, store.NotifDelivered, e.get(t, tid, n.ID).Status)
	assert.Equal(t, 1, e.usage(t, n.ID))
}

func TestBounceFailsAndCountsReputation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	tid := e.tenant(t)
	n := e.notif(t, tid, "email", "platform", "delivered", store.NotifSent)
	b := ev(n, store.ReceiptBounced)
	b.Provider, b.Code = "ses", "recipient_rejected"
	_, err := e.svc.Ingest(ctx, tid, b)
	require.NoError(t, err)
	got := e.get(t, tid, n.ID)
	assert.Equal(t, store.NotifFailed, got.Status)
	assert.Equal(t, "recipient_rejected", got.LastErrorCode)
	assert.Equal(t, 0, e.usage(t, n.ID), "a bounce is never billed")

	n2 := e.notif(t, tid, "email", "platform", "delivered", store.NotifDelivered)
	c := ev(n2, store.ReceiptComplained)
	c.Provider = "ses"
	_, err = e.svc.Ingest(ctx, tid, c)
	require.NoError(t, err)
	assert.Equal(t, store.NotifDelivered, e.get(t, tid, n2.ID).Status, "a complaint is timeline only")

	rep, err := e.st.Reputation().Window(ctx, tid, "email", time.Now().Truncate(time.Hour).Add(-time.Hour), time.Now().Add(time.Hour)) // whole hours: rows are bucketed by hour
	require.NoError(t, err)
	assert.Equal(t, store.ReputationCounts{Bounces: 1, Complaints: 1}, rep)

	// BYO email bounces don't count against platform reputation.
	n3 := e.notif(t, tid, "email", "byo", "delivered", store.NotifSent)
	_, err = e.svc.Ingest(ctx, tid, ev(n3, store.ReceiptBounced))
	require.NoError(t, err)
	rep, err = e.st.Reputation().Window(ctx, tid, "email", time.Now().Truncate(time.Hour).Add(-time.Hour), time.Now().Add(time.Hour)) // whole hours: rows are bucketed by hour
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Bounces)
}

func TestLateReceiptAfterUnconfirmed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tid := e.tenant(t)
	n := e.notif(t, tid, "email", "byo", "delivered", store.NotifSentUnconfirmed)
	_, err := e.svc.Ingest(context.Background(), tid, ev(n, store.ReceiptDelivered))
	require.NoError(t, err)
	assert.Equal(t, store.NotifDelivered, e.get(t, tid, n.ID).Status)
	assert.Equal(t, 1, e.usage(t, n.ID), "late evidence of delivery is billed")
}

// TestParkThenReplay: a receipt that beats the dispatcher's `sent` commit is
// parked, then applied by the replay job once `sent` lands; one parked for
// over an hour is dropped.
func TestParkThenReplay(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	tid := e.tenant(t)
	n := e.notif(t, tid, "email", "byo", "delivered", store.NotifSending)
	state, err := e.svc.Ingest(ctx, tid, ev(n, store.ReceiptDelivered))
	require.NoError(t, err)
	assert.Equal(t, store.VendorEventParked, state)
	assert.Equal(t, store.NotifSending, e.get(t, tid, n.ID).Status)

	// The dispatcher commits `sent`.
	sent := store.NotifSent
	ok, err := e.st.Notifications().Update(ctx, tid, n.ID, []string{store.NotifSending}, store.NotificationChange{Status: &sent}, time.Now())
	require.NoError(t, err)
	require.True(t, ok)
	applied, _, err := e.svc.ReplayParked(ctx, 1000)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, applied, 1)
	assert.Equal(t, store.NotifDelivered, e.get(t, tid, n.ID).Status)
	assert.Equal(t, 1, e.usage(t, n.ID))

	// A receipt for a notification stuck in sending is dropped after an hour.
	stuck := e.notif(t, tid, "email", "byo", "delivered", store.NotifSending)
	state, err = e.svc.Ingest(ctx, tid, ev(stuck, store.ReceiptDelivered))
	require.NoError(t, err)
	require.Equal(t, store.VendorEventParked, state)
	e.clk.add(receipt.ParkFor + time.Minute)
	_, dropped, err := e.svc.ReplayParked(ctx, 1000)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, dropped, 1)
	assert.Equal(t, store.NotifSending, e.get(t, tid, stuck.ID).Status)
}

// TestForeignNotificationDropped: a receipt arriving through tenant B's
// credential can't touch tenant A's notification.
func TestForeignNotificationDropped(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	a, b := e.tenant(t), e.tenant(t)
	n := e.notif(t, a, "email", "byo", "delivered", store.NotifSent)
	state, err := e.svc.Ingest(ctx, b, ev(n, store.ReceiptDelivered))
	require.NoError(t, err)
	assert.Equal(t, store.VendorEventDropped, state)
	assert.Equal(t, store.NotifSent, e.get(t, a, n.ID).Status)
	assert.Equal(t, 0, e.usage(t, n.ID))
}

func TestPlatformSMSDeliveredDoesNotDoubleBill(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	tid := e.tenant(t)
	n := e.notif(t, tid, "sms", "platform", "sent", store.NotifSent)
	// Billed at sent by the dispatcher.
	_, err := e.st.Usage().Record(ctx, tid, store.UsageRecord{NotificationID: n.ID, Channel: "sms", CredentialMode: "platform", BillingBasis: "sent", BillableAt: time.Now()})
	require.NoError(t, err)
	_, err = e.svc.Ingest(ctx, tid, ev(n, store.ReceiptDelivered))
	require.NoError(t, err)
	assert.Equal(t, store.NotifDelivered, e.get(t, tid, n.ID).Status)
	assert.Equal(t, 1, e.usage(t, n.ID))
}

func TestInvalidEvents(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tid := e.tenant(t)
	n := e.notif(t, tid, "email", "byo", "delivered", store.NotifSent)
	for name, r := range map[string]receipt.Event{
		"unknown type":     {Provider: "ses", VendorEventID: "x", NotificationID: n.ID, Type: "exploded"},
		"unknown provider": {Provider: "mailgun", VendorEventID: "x", NotificationID: n.ID, Type: store.ReceiptDelivered},
		"no event id":      {Provider: "ses", NotificationID: n.ID, Type: store.ReceiptDelivered},
		"no notification":  {Provider: "ses", VendorEventID: "x", Type: store.ReceiptDelivered},
		"huge event id":    {Provider: "ses", VendorEventID: strings.Repeat("x", 300), NotificationID: n.ID, Type: store.ReceiptDelivered},
	} {
		_, err := e.svc.Ingest(context.Background(), tid, r)
		assert.ErrorIs(t, err, receipt.ErrInvalid, name)
	}
	assert.Equal(t, store.NotifSent, e.get(t, tid, n.ID).Status)
}

// TestIngestRacesReplay: receipts ingested while the replay job runs are
// applied exactly once (a new receipt isn't visible as parked until its own
// transaction commits; replays lock the parked row).
func TestIngestRacesReplay(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// A deadline turns a lock-up between ingest and replay into a failure.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tid := e.tenant(t)
	const n = 30
	ns := make([]store.Notification, n)
	for i := range ns {
		ns[i] = e.notif(t, tid, "email", "platform", "delivered", store.NotifDelivered)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, _, err := e.svc.ReplayParked(ctx, 1000); err != nil {
					assert.NoError(t, err)
					return
				}
			}
		})
	}
	var ing sync.WaitGroup
	for _, x := range ns {
		ing.Go(func() {
			r := ev(x, store.ReceiptComplained)
			r.Provider = "ses"
			_, err := e.svc.Ingest(ctx, tid, r)
			assert.NoError(t, err)
		})
	}
	ing.Wait()
	close(stop)
	wg.Wait()
	rep, err := e.st.Reputation().Window(ctx, tid, "email", time.Now().Truncate(time.Hour).Add(-time.Hour), time.Now().Add(time.Hour)) // whole hours: rows are bucketed by hour
	require.NoError(t, err)
	assert.Equal(t, n, rep.Complaints, "each complaint counted once")
}
