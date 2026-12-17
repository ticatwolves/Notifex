package worker_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/channel"
	"github.com/ticatwolves/notifex/internal/dispatch"
	"github.com/ticatwolves/notifex/internal/dispatch/sqsqueue"
	"github.com/ticatwolves/notifex/internal/dispatch/sqsqueue/sqstest"
	"github.com/ticatwolves/notifex/internal/dispatch/worker"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/trigger"
)

// fakeTenants serves quotas and counts lookups.
type fakeTenants struct {
	mu     sync.Mutex
	quotas map[uuid.UUID]map[string]int64
	err    error
	calls  int
}

func (f *fakeTenants) Get(_ context.Context, id store.TenantID) (store.Tenant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return store.Tenant{}, f.err
	}
	return store.Tenant{ID: id, Quotas: f.quotas[id.UUID()]}, nil
}

func (f *fakeTenants) lookups() int { f.mu.Lock(); defer f.mu.Unlock(); return f.calls }

func TestTenantCapLimits(t *testing.T) {
	t.Parallel()
	a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	ft := &fakeTenants{quotas: map[uuid.UUID]map[string]int64{
		a: nil,                                    // no quota: no cap
		b: {worker.QuotaDispatchConcurrency: 3},   // override
		c: {worker.QuotaDispatchConcurrency: 999}, // clamped to the pool
		d: {worker.QuotaDispatchConcurrency: 0},   // 0 = default
	}}
	ctx := context.Background()
	for _, tc := range []struct {
		pool, want int
		tenant     uuid.UUID
		name       string
	}{
		{10, 10, a, "no quota: the whole pool (off by default)"},
		{9, 9, a, "no quota, odd pool"},
		{1, 1, a, "a pool of one"},
		{10, 3, b, "quota sets a cap"},
		{10, 10, c, "quota clamped to the pool"},
		{10, 10, d, "zero means no cap"},
	} {
		caps := worker.NewTenantCaps(tc.pool, ft, quiet)
		assert.Equal(t, tc.want, caps.Limit(ctx, tc.tenant), tc.name)
	}
}

func TestTenantCapAcquireRelease(t *testing.T) {
	t.Parallel()
	noisy, quiet2 := uuid.New(), uuid.New()
	caps := worker.NewTenantCaps(4, &fakeTenants{quotas: map[uuid.UUID]map[string]int64{noisy: {worker.QuotaDispatchConcurrency: 2}}}, quiet)
	ctx := context.Background()

	r1, ok := caps.Acquire(ctx, "sms", noisy)
	require.True(t, ok)
	r2, ok := caps.Acquire(ctx, "sms", noisy)
	require.True(t, ok)
	_, ok = caps.Acquire(ctx, "sms", noisy)
	assert.False(t, ok, "third slot for the same tenant and channel")

	_, ok = caps.Acquire(ctx, "email", noisy)
	assert.True(t, ok, "another channel's pool is separate")
	_, ok = caps.Acquire(ctx, "sms", quiet2)
	assert.True(t, ok, "another tenant is unaffected")

	r1()
	r1() // releasing twice is harmless
	assert.Equal(t, 1, caps.InFlight("sms", noisy))
	_, ok = caps.Acquire(ctx, "sms", noisy)
	assert.True(t, ok, "a released slot is reusable")
	r2()
}

func TestTenantCapNeverExceededUnderContention(t *testing.T) {
	t.Parallel()
	tenant := uuid.New()
	caps := worker.NewTenantCaps(6, &fakeTenants{quotas: map[uuid.UUID]map[string]int64{tenant: {worker.QuotaDispatchConcurrency: 3}}}, quiet)
	ctx := context.Background()
	var cur, peak atomic.Int32
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			release, ok := caps.Acquire(ctx, "webhook", tenant)
			if !ok {
				return
			}
			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			cur.Add(-1)
			release()
		})
	}
	wg.Wait()
	assert.LessOrEqual(t, peak.Load(), int32(3))
	assert.Equal(t, 0, caps.InFlight("webhook", tenant))
}

func TestTenantCapLookupIsCachedAndFailsOpenToDefault(t *testing.T) {
	t.Parallel()
	tenant := uuid.New()
	ft := &fakeTenants{quotas: map[uuid.UUID]map[string]int64{tenant: {worker.QuotaDispatchConcurrency: 1}}}
	caps := worker.NewTenantCaps(10, ft, quiet)
	ctx := context.Background()
	for range 5 {
		assert.Equal(t, 1, caps.Limit(ctx, tenant))
	}
	assert.Equal(t, 1, ft.lookups(), "cached")

	broken := &fakeTenants{err: errors.New("db down")}
	caps = worker.NewTenantCaps(10, broken, quiet)
	for range 5 {
		assert.Equal(t, 10, caps.Limit(ctx, tenant), "a failed lookup uses the default: no cap")
	}
	assert.Equal(t, 1, broken.lookups(), "a failed lookup is cached briefly too")
}

// TestDispatcherDefersOverCap: a delivery for a tenant at its cap is
// republished unchanged and acked, before any database work: the
// notification is untouched and nothing is sent.
func TestDispatcherDefersOverCap(t *testing.T) {
	t.Parallel()
	x := newH(t)
	x.sms()
	x.activate()
	ctx := context.Background()
	res, err := x.svc.Accept(ctx, x.prod, trigger.Request{Workflow: "order",
		Recipients: []trigger.Recipient{{Phone: "+919876543210"}}, Payload: map[string]any{"id": "C"}})
	require.NoError(t, err)
	_, err = x.st.Tenants().Update(ctx, x.prod.TenantID, store.TenantPatch{Quotas: map[string]int64{worker.QuotaDispatchConcurrency: 1}})
	require.NoError(t, err)

	caps := worker.NewTenantCaps(4, x.st.Tenants(), quiet)
	hold, ok := caps.Acquire(ctx, "sms", x.prod.TenantID.UUID()) // another handler holds the only slot
	require.True(t, ok)
	defer hold()

	before := x.q.Peek("sms")
	require.Len(t, before, 1)
	d := x.q.ReceiveOne("sms")
	require.NotNil(t, d)
	worker.NewDispatcher(x.q, x.w, []string{"sms"}, caps).Handler("sms")(ctx, d)

	assert.Equal(t, 1, x.q.Deferred())
	after := x.q.Peek("sms")
	require.Len(t, after, 1, "the original was acked and one copy republished")
	assert.Equal(t, before[0], after[0], "republished unchanged (same attempt and EnqueuedAt)")
	assert.Equal(t, 0, x.mock.SendsFor(res.Notifications[0].ID))
	got := x.get(res.Notifications[0].ID)
	assert.Equal(t, store.NotifQueued, got.Status, "no claim was taken")
	assert.Equal(t, 0, got.Attempt)
}

// TestTenantCapOverElasticMQ: a tenant capped at 1 never has two sends in
// flight on a pool of 4, yet every notification is sent exactly once, with
// deferrals in between (real queue, real store).
func TestTenantCapOverElasticMQ(t *testing.T) {
	t.Parallel()
	x := newH(t)
	x.sms()
	x.activate()
	ctx := context.Background()
	_, err := x.st.Tenants().Update(ctx, x.prod.TenantID, store.TenantPatch{Quotas: map[string]int64{worker.QuotaDispatchConcurrency: 1}})
	require.NoError(t, err)

	c := sqstest.Client(t)
	prefix := sqstest.Prefix()
	require.NoError(t, sqsqueue.EnsureQueues(ctx, c, prefix, 30*time.Second, 5))
	q := sqsqueue.New(c, sqsqueue.Options{Prefix: prefix, FairQueues: true, Wait: time.Second, Concurrency: 4})
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	svc := trigger.NewService(x.st, x.ten, x.creds, x.cipher, dispatch.OutboxPublisher{Q: q},
		trigger.Config{RecipientHashKey: key, PlatformSMSDailyCap: 1_000_000}, quiet, nil)
	rs := make([]trigger.Recipient, 6)
	for i := range rs {
		rs[i] = trigger.Recipient{Phone: fmt.Sprintf("+9198765433%02d", i)}
	}
	res, err := svc.Accept(ctx, x.prod, trigger.Request{Workflow: "order", Recipients: rs, Payload: map[string]any{"id": "N"}})
	require.NoError(t, err)

	var cur, peak atomic.Int32
	x.mock.Outcome = func(m channel.Message, attempt int) (channel.Result, error) {
		n := cur.Add(1)
		defer cur.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(300 * time.Millisecond)
		return channel.Result{VendorMessageID: fmt.Sprintf("m-%s-%d", m.NotificationID, attempt)}, nil
	}
	w := worker.New(x.st, x.cipher, x.creds, x.reg, worker.DefaultConfig, quiet, nil)
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- worker.NewDispatcher(q, w, []string{"sms"}, worker.NewTenantCaps(4, x.st.Tenants(), quiet)).Start(cctx)
	}()
	defer func() { cancel(); require.NoError(t, <-done) }()

	require.Eventually(t, func() bool {
		for _, o := range res.Notifications {
			if x.get(o.ID).Status != store.NotifSent {
				return false
			}
		}
		return true
	}, 60*time.Second, 100*time.Millisecond)
	assert.Equal(t, int32(1), peak.Load(), "never more than the tenant's cap in flight")
	for _, o := range res.Notifications {
		assert.Equal(t, 1, x.mock.SendsFor(o.ID), "sent exactly once despite deferrals")
	}
}

// TestNoCapByDefault: without the quota a tenant may hold every handler in
// the pool, so a busy tenant is never deferred (owner decision, 2026-12-17).
func TestNoCapByDefault(t *testing.T) {
	t.Parallel()
	tenant := uuid.New()
	caps := worker.NewTenantCaps(8, &fakeTenants{}, quiet)
	ctx := context.Background()
	releases := make([]func(), 0, 8)
	for range 8 {
		r, ok := caps.Acquire(ctx, "webhook", tenant)
		require.True(t, ok, "every slot of the pool is available to one tenant")
		releases = append(releases, r)
	}
	for _, r := range releases {
		r()
	}
}
