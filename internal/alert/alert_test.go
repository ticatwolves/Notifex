package alert_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/alert"
	"github.com/ticatwolves/notifex/internal/audit"
	"github.com/ticatwolves/notifex/internal/auth"
	"github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/entstore"
	"github.com/ticatwolves/notifex/internal/store/storetest"
	"github.com/ticatwolves/notifex/internal/tenant"
	"github.com/ticatwolves/notifex/internal/trigger"
)

// The evaluator works across tenants, so these tests don't call
// t.Parallel: they run alone in this package's database.

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeTrigger records alert triggers; err, when set, fails them.
// fakeTrigger records the triggers of the tenants the test created.
// Evaluate checks every enabled rule in the database, which other tests
// (and earlier -count runs) share, so their rules' triggers are not
// counted.
type fakeTrigger struct {
	mu      sync.Mutex
	calls   []call
	err     error
	tenants map[store.TenantID]bool
}

type call struct {
	p   auth.Principal
	req trigger.Request
}

func (f *fakeTrigger) Accept(_ context.Context, p auth.Principal, req trigger.Request) (trigger.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.tenants[p.TenantID] {
		return trigger.Result{}, nil
	}
	f.calls = append(f.calls, call{p, req})
	return trigger.Result{}, f.err
}

func (f *fakeTrigger) last() call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

func (f *fakeTrigger) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type env struct {
	st   *entstore.Store
	db   *sql.DB
	kp   *crypto.Local
	trig *fakeTrigger
	svc  *alert.Service
	now  time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	mk := make([]byte, 32)
	_, _ = rand.Read(mk)
	kp, err := crypto.NewLocal(mk)
	require.NoError(t, err)
	db := storetest.DB(t)
	st := entstore.New(storetest.Pools(t))
	// The clock starts one minute into the current hour: traffic is stored
	// in hourly rollups, and the tests move the clock forward by up to 45
	// minutes before they mean to cross an hour, so a start late in the
	// hour would split one step's traffic across two buckets (flaky).
	start := time.Now().UTC().Truncate(time.Hour).Add(time.Minute)
	e := &env{st: st, db: db, kp: kp, trig: &fakeTrigger{}, now: start}
	e.svc = alert.New(st, e.trig, quiet, nil)
	e.svc.SetClock(func() time.Time { return e.now })
	return e
}

type world struct {
	tid   store.TenantID
	app   store.Application
	prod  store.Environment
	owner tenant.Actor
}

func (e *env) world(t *testing.T) world {
	t.Helper()
	ctx := context.Background()
	ten, err := tenant.Provision(ctx, e.st, e.kp, audit.System, tenant.ProvisionInput{
		Name: "Acme", Slug: "a-" + strings.ReplaceAll(uuid.NewString()[:10], "-", ""), Plan: "free"})
	require.NoError(t, err)
	w := world{tid: ten.ID}
	e.trig.mu.Lock()
	if e.trig.tenants == nil {
		e.trig.tenants = map[store.TenantID]bool{}
	}
	e.trig.tenants[ten.ID] = true
	e.trig.mu.Unlock()
	w.app, err = e.st.Applications().Create(ctx, ten.ID, store.NewApplication{Name: "Shop", Key: "shop"})
	require.NoError(t, err)
	_, err = e.st.Environments().Create(ctx, ten.ID, w.app.ID, store.EnvDev)
	require.NoError(t, err)
	w.prod, err = e.st.Environments().Create(ctx, ten.ID, w.app.ID, store.EnvProd)
	require.NoError(t, err)
	_, err = e.st.Workflows().Create(ctx, ten.ID, store.NewWorkflow{ApplicationID: w.app.ID, Key: "ops-alert", Name: "Ops alert"})
	require.NoError(t, err)
	w.owner = tenant.Actor{User: tenant.User{ID: uuid.Must(uuid.NewV7())}, TenantID: ten.ID, Role: store.RoleOwner}
	return w
}

// traffic writes an hourly rollup row for the current hour.
func (e *env) traffic(t *testing.T, w world, accepted, failed int64, dispatch []int64) {
	t.Helper()
	hist := "[" + strings.Repeat("0,", len(store.LatencyBounds)) + "0]"
	if dispatch != nil {
		parts := make([]string, len(dispatch))
		for i, c := range dispatch {
			parts[i] = strings.TrimSpace(strings.Repeat(" ", 0) + itoa(c))
		}
		hist = "[" + strings.Join(parts, ",") + "]"
	}
	_, err := e.db.ExecContext(context.Background(), `INSERT INTO notification_rollups_hourly (id, tenant_id, application_id, environment_id,
		workflow_key, channel, hour, accepted, failed, dispatch_latency, delivery_latency, computed_at)
		VALUES (uuidv7(), $1, $2, $3, 'order', 'email', $4, $5, $6, $7::jsonb, $7::jsonb, now())
		ON CONFLICT (tenant_id, application_id, environment_id, workflow_key, channel, hour) DO UPDATE SET accepted = EXCLUDED.accepted,
		failed = EXCLUDED.failed, dispatch_latency = EXCLUDED.dispatch_latency`,
		w.tid.UUID(), w.app.ID, w.prod.ID, e.now.Truncate(time.Hour), accepted, failed, hist)
	require.NoError(t, err)
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func rule(metric string, threshold float64) store.AlertRule {
	return store.AlertRule{Name: "Failures", Metric: metric, Threshold: threshold, WindowMinutes: 60, CooldownMinutes: 30, Workflow: "ops-alert", Enabled: true}
}

func (e *env) get(t *testing.T, w world, id uuid.UUID) store.AlertRule {
	t.Helper()
	r, err := e.svc.Get(context.Background(), w.owner, w.app.ID, id)
	require.NoError(t, err)
	return r
}

// TestRuleCRUD: validation, RBAC (any member reads, admin/owner write),
// audit events, the per-app limit and tenant isolation.
func TestRuleCRUD(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	r, err := e.svc.Create(ctx, w.owner, w.app.ID, rule(store.AlertFailureRate, 0.1))
	require.NoError(t, err)
	assert.Equal(t, store.AlertOK, r.State)

	for name, mut := range map[string]func(*store.AlertRule){
		"metric":             func(r *store.AlertRule) { r.Metric = "uptime" },
		"rate above 1":       func(r *store.AlertRule) { r.Threshold = 1.5 },
		"latency zero":       func(r *store.AlertRule) { r.Metric, r.Threshold = store.AlertLatencyP95, 0 },
		"sms negative":       func(r *store.AlertRule) { r.Metric, r.Threshold = store.AlertPlatformSMSRemaining, -1 },
		"window too short":   func(r *store.AlertRule) { r.WindowMinutes = 10 },
		"cooldown too long":  func(r *store.AlertRule) { r.CooldownMinutes = 2000 },
		"unknown workflow":   func(r *store.AlertRule) { r.Workflow = "nope" },
		"empty name":         func(r *store.AlertRule) { r.Name = "" },
		"bad channel filter": func(r *store.AlertRule) { c := "fax"; r.FilterChannel = &c },
	} {
		bad := rule(store.AlertFailureRate, 0.1)
		mut(&bad)
		_, err := e.svc.Create(ctx, w.owner, w.app.ID, bad)
		assert.ErrorIs(t, err, alert.ErrInvalid, name)
	}

	name := "Renamed"
	none := true
	up, err := e.svc.Update(ctx, w.owner, w.app.ID, r.ID, store.AlertRulePatch{Name: &name, ClearFilterChannel: none})
	require.NoError(t, err)
	assert.Equal(t, "Renamed", up.Name)
	bad := 2.0
	_, err = e.svc.Update(ctx, w.owner, w.app.ID, r.ID, store.AlertRulePatch{Threshold: &bad})
	require.ErrorIs(t, err, alert.ErrInvalid, "a patch is validated against the whole rule")

	dev := w.owner
	dev.Role = store.RoleDeveloper
	_, err = e.svc.Create(ctx, dev, w.app.ID, rule(store.AlertFailureRate, 0.1))
	require.ErrorIs(t, err, tenant.ErrForbidden)
	require.ErrorIs(t, e.svc.Delete(ctx, dev, w.app.ID, r.ID), tenant.ErrForbidden)
	viewer := w.owner
	viewer.Role = store.RoleViewer
	list, err := e.svc.List(ctx, viewer, w.app.ID)
	require.NoError(t, err)
	assert.Len(t, list, 1)

	// Another tenant: not found everywhere.
	w2 := e.world(t)
	_, err = e.svc.Get(ctx, w2.owner, w.app.ID, r.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = e.svc.List(ctx, w2.owner, w.app.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = e.svc.Update(ctx, w2.owner, w.app.ID, r.ID, store.AlertRulePatch{Name: &name})
	require.ErrorIs(t, err, store.ErrNotFound)
	require.ErrorIs(t, e.svc.Delete(ctx, w2.owner, w.app.ID, r.ID), store.ErrNotFound)
	_, err = e.svc.Create(ctx, w2.owner, w.app.ID, rule(store.AlertFailureRate, 0.1))
	require.ErrorIs(t, err, store.ErrNotFound)

	require.NoError(t, e.svc.Delete(ctx, w.owner, w.app.ID, r.ID))
	evs, err := e.st.Audit().List(ctx, w.tid, store.Page{Limit: 20})
	require.NoError(t, err)
	var actions []string
	for _, ev := range evs {
		if strings.HasPrefix(ev.Action, "alert_rule.") {
			actions = append(actions, ev.Action)
		}
	}
	assert.Equal(t, []string{"alert_rule.delete", "alert_rule.update", "alert_rule.create"}, actions, "every change is audited")

	for range alert.MaxRulesPerApp {
		_, err := e.svc.Create(ctx, w.owner, w.app.ID, rule(store.AlertFailureRate, 0.1))
		require.NoError(t, err)
	}
	_, err = e.svc.Create(ctx, w.owner, w.app.ID, rule(store.AlertFailureRate, 0.1))
	require.ErrorIs(t, err, alert.ErrInvalid, "at most 50 rules per application")
}

// TestEvaluate: a breach fires once (triggering the rule's workflow in
// prod with source alert and the alert payload), stays quiet while
// firing, resolves when the metric recovers, respects the cooldown, and a
// transient trigger failure is retried on the next evaluation.
func TestEvaluate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	r, err := e.svc.Create(ctx, w.owner, w.app.ID, rule(store.AlertFailureRate, 0.2))
	require.NoError(t, err)

	e.traffic(t, w, 10, 1, nil) // 10%: fine
	require.NoError(t, e.svc.Evaluate(ctx))
	assert.Equal(t, 0, e.trig.count())
	got := e.get(t, w, r.ID)
	assert.Equal(t, store.AlertOK, got.State)
	require.NotNil(t, got.LastValue)
	assert.InDelta(t, 0.1, *got.LastValue, 1e-9)

	e.traffic(t, w, 10, 5, nil) // 50%: fires
	require.NoError(t, e.svc.Evaluate(ctx))
	require.Equal(t, 1, e.trig.count())
	c := e.trig.last()
	assert.Equal(t, w.prod.ID, c.p.EnvironmentID, "triggered in prod")
	assert.Equal(t, "ops-alert", c.req.Workflow)
	assert.Equal(t, "alert", c.req.Source)
	assert.Equal(t, store.ActorSystem, c.req.ActorType)
	assert.NotEmpty(t, c.req.IdempotencyKey)
	payload := c.req.Payload["alert"].(map[string]any)
	assert.Equal(t, "firing", payload["status"])
	assert.InDelta(t, 0.5, payload["value"].(float64), 1e-9)
	assert.Equal(t, store.AlertFiring, e.get(t, w, r.ID).State)

	require.NoError(t, e.svc.Evaluate(ctx))
	assert.Equal(t, 1, e.trig.count(), "no repeat while firing")

	e.traffic(t, w, 100, 5, nil) // 5%: resolves
	e.now = e.now.Add(5 * time.Minute)
	require.NoError(t, e.svc.Evaluate(ctx))
	require.Equal(t, 2, e.trig.count())
	assert.Equal(t, "resolved", e.trig.last().req.Payload["alert"].(map[string]any)["status"])
	assert.Equal(t, store.AlertOK, e.get(t, w, r.ID).State)

	// Breaching again within the 30-minute cooldown: quiet.
	e.traffic(t, w, 10, 9, nil)
	e.now = e.now.Add(5 * time.Minute)
	require.NoError(t, e.svc.Evaluate(ctx))
	assert.Equal(t, 2, e.trig.count(), "cooldown")
	assert.Equal(t, store.AlertOK, e.get(t, w, r.ID).State)

	// After the cooldown, a transient trigger failure leaves it ok, so the
	// next evaluation retries.
	e.now = e.now.Add(30 * time.Minute)
	e.trig.err = errors.New("database unavailable")
	require.Error(t, e.svc.Evaluate(ctx))
	assert.Equal(t, store.AlertOK, e.get(t, w, r.ID).State, "state put back")
	e.trig.err = nil
	e.now = e.now.Add(5 * time.Minute)
	require.NoError(t, e.svc.Evaluate(ctx))
	assert.Equal(t, store.AlertFiring, e.get(t, w, r.ID).State)
	assert.Equal(t, 4, e.trig.count())

	// The rule's workflow can't run (inactive): the transition stands, no retry loop.
	e.traffic(t, w, 100, 1, nil)
	e.now = e.now.Add(5 * time.Minute)
	e.trig.err = trigger.ErrWorkflowNotActive
	require.NoError(t, e.svc.Evaluate(ctx))
	assert.Equal(t, store.AlertOK, e.get(t, w, r.ID).State)
	e.trig.err = nil

	// A stale evaluator (state changed meanwhile) can't overwrite the rule.
	cur := e.get(t, w, r.ID)
	stale := store.AlertFiring
	if cur.State == store.AlertFiring {
		stale = store.AlertOK
	}
	ok, err := e.st.AlertRules().SetState(ctx, w.tid, r.ID, stale, store.AlertState{State: store.AlertFiring, Value: 9, EvaluatedAt: e.now})
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Equal(t, cur.State, e.get(t, w, r.ID).State)

	// A channel filter only sees that channel's traffic (this traffic is email).
	sms := rule(store.AlertFailureRate, 0.2)
	ch := "sms"
	sms.FilterChannel = &ch
	filtered, err := e.svc.Create(ctx, w.owner, w.app.ID, sms)
	require.NoError(t, err)
	e.traffic(t, w, 10, 9, nil)
	e.now = e.now.Add(time.Hour)
	require.NoError(t, e.svc.Evaluate(ctx))
	assert.Equal(t, store.AlertOK, e.get(t, w, filtered.ID).State, "no sms traffic: no data")
	require.NoError(t, e.svc.Delete(ctx, w.owner, w.app.ID, filtered.ID))

	// Disabled rules aren't evaluated.
	off := false
	_, err = e.svc.Update(ctx, w.owner, w.app.ID, r.ID, store.AlertRulePatch{Enabled: &off})
	require.NoError(t, err)
	e.traffic(t, w, 10, 9, nil)
	e.now = e.now.Add(time.Hour)
	n := e.trig.count()
	require.NoError(t, e.svc.Evaluate(ctx))
	assert.Equal(t, n, e.trig.count())
}

// TestMetricValues: latency p95 from the dispatch histogram, platform SMS
// left today (alerting when at or below the threshold), and no data.
func TestMetricValues(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	lat := rule(store.AlertLatencyP95, 1000)
	lat.TenantID, lat.ApplicationID = w.tid, w.app.ID
	_, ok, err := e.svc.Value(ctx, lat, e.now)
	require.NoError(t, err)
	assert.False(t, ok, "no samples, no value")
	hist := make([]int64, len(store.LatencyBounds)+1)
	hist[2] = 90 // [100, 250) ms
	hist[6] = 10 // [2500, 5000) ms
	e.traffic(t, w, 100, 0, hist)
	v, ok, err := e.svc.Value(ctx, lat, e.now)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.InDelta(t, 5000, v, 0, "p95 falls in the 2.5-5 s bucket")

	limit := 100
	_, err = e.st.Tenants().Update(ctx, w.tid, store.TenantPatch{PlatformSMSDailyLimit: &limit})
	require.NoError(t, err)
	ok, err = e.st.SMSLimits().Reserve(ctx, w.tid, e.now, 95, limit)
	require.NoError(t, err)
	require.True(t, ok)
	sms := rule(store.AlertPlatformSMSRemaining, 10)
	sms.TenantID, sms.ApplicationID = w.tid, w.app.ID
	v, ok, err = e.svc.Value(ctx, sms, e.now)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.InDelta(t, 5, v, 0)
	created, err := e.svc.Create(ctx, w.owner, w.app.ID, rule(store.AlertPlatformSMSRemaining, 10))
	require.NoError(t, err)
	require.NoError(t, e.svc.Evaluate(ctx))
	assert.Equal(t, store.AlertFiring, e.get(t, w, created.ID).State, "5 left is at or below 10")
}

// losingStore's state updates always lose the race (another evaluator won).
type losingStore struct {
	*entstore.Store
}

type losingRules struct {
	store.AlertRuleStore
}

func (l losingStore) AlertRules() store.AlertRuleStore { return losingRules{l.Store.AlertRules()} }

func (losingRules) SetState(context.Context, store.TenantID, uuid.UUID, string, store.AlertState) (bool, error) {
	return false, nil
}

// TestLostTransitionDoesNotNotify: an evaluator whose transition lost the
// race doesn't trigger the workflow (the winner did).
func TestLostTransitionDoesNotNotify(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	_, err := e.svc.Create(ctx, w.owner, w.app.ID, rule(store.AlertFailureRate, 0.2))
	require.NoError(t, err)
	e.traffic(t, w, 10, 9, nil)
	trig := &fakeTrigger{}
	loser := alert.New(losingStore{e.st}, trig, quiet, nil)
	loser.SetClock(func() time.Time { return e.now })
	require.NoError(t, loser.Evaluate(ctx))
	assert.Equal(t, 0, trig.count())
}
