package worker

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/store"
)

// QuotaDispatchConcurrency is the tenant quota key that sets a per-tenant
// concurrency cap (ADR-019 §3). 0 or absent means no cap.
const QuotaDispatchConcurrency = "dispatch_concurrency"

// Cap cache: how long a tenant's cap is kept, how long a failed lookup's
// default is kept, and the size at which expired entries are swept.
const (
	capTTL      = time.Minute
	capErrTTL   = 5 * time.Second
	capCacheMax = 10000
)

// TenantGetter reads a tenant (store.TenantStore satisfies it).
type TenantGetter interface {
	Get(ctx context.Context, id store.TenantID) (store.Tenant, error)
}

// TenantCaps bounds how many handlers one tenant may hold in one channel's
// pool on this task (ADR-019 §3). Off by default (owner decision,
// 2026-12-17): a tenant without the quota may use the whole pool, so nothing
// is ever deferred; an operator sets the quota to throttle one tenant, for
// example during an incident. The cap is per task: the fleet-wide ceiling is
// the cap times the task count, and SQS fair queues handle dwell time
// across tasks.
type TenantCaps struct {
	concurrency int
	def         int
	tenants     TenantGetter
	log         *slog.Logger
	now         func() time.Time

	mu       sync.Mutex
	inflight map[capKey]int
	cache    map[uuid.UUID]capEntry
}

type capKey struct {
	channel string
	tenant  uuid.UUID
}

type capEntry struct {
	limit   int
	expires time.Time
}

// NewTenantCaps builds caps for pools of concurrency handlers. The default
// is the whole pool: no cap.
func NewTenantCaps(concurrency int, tenants TenantGetter, log *slog.Logger) *TenantCaps {
	if concurrency < 1 {
		concurrency = 1
	}
	return &TenantCaps{
		concurrency: concurrency, def: concurrency, tenants: tenants, log: log, now: time.Now,
		inflight: map[capKey]int{}, cache: map[uuid.UUID]capEntry{},
	}
}

// Default is the cap for tenants without the quota: the whole pool.
func (c *TenantCaps) Default() int { return c.def }

// Limit is tenant's cap: its quota clamped to [1, concurrency], or the
// default. A lookup failure uses the default (never blocks dispatch).
func (c *TenantCaps) Limit(ctx context.Context, tenant uuid.UUID) int {
	now := c.now()
	c.mu.Lock()
	e, ok := c.cache[tenant]
	c.mu.Unlock()
	if ok && now.Before(e.expires) {
		return e.limit
	}
	limit := c.def
	t, err := c.tenants.Get(ctx, store.TenantID(tenant))
	switch {
	case err != nil:
		c.log.WarnContext(ctx, "tenant concurrency cap lookup failed; using the default", slog.Any("error", err))
	case t.Quotas[QuotaDispatchConcurrency] > 0:
		limit = int(min(t.Quotas[QuotaDispatchConcurrency], int64(c.concurrency)))
	}
	ttl := capTTL
	if err != nil {
		ttl = capErrTTL // don't query on every message while the store is failing
	}
	c.mu.Lock()
	if len(c.cache) >= capCacheMax {
		for id, e := range c.cache {
			if !now.Before(e.expires) {
				delete(c.cache, id)
			}
		}
	}
	c.cache[tenant] = capEntry{limit: limit, expires: now.Add(ttl)}
	c.mu.Unlock()
	return limit
}

// Acquire takes a slot for tenant in channel's pool. ok is false when the
// tenant is at its cap; otherwise release must be called exactly once.
func (c *TenantCaps) Acquire(ctx context.Context, channel string, tenant uuid.UUID) (release func(), ok bool) {
	limit := c.Limit(ctx, tenant)
	k := capKey{channel: channel, tenant: tenant}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inflight[k] >= limit {
		return nil, false
	}
	c.inflight[k]++
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.inflight[k]--; c.inflight[k] <= 0 {
				delete(c.inflight, k)
			}
		})
	}, true
}

// InFlight is how many slots tenant holds in channel's pool (tests, metrics).
func (c *TenantCaps) InFlight(channel string, tenant uuid.UUID) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inflight[capKey{channel: channel, tenant: tenant}]
}
