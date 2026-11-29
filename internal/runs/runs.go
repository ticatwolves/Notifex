// Package runs keeps run status current (the finalizer, ADR-016 §3) and
// serves the console's run reads (ADR-016 §7).
package runs

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/ticatwolves/notifex/internal/rbac"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/tenant"
	"github.com/ticatwolves/notifex/internal/trigger"
)

// Finalizer bounds (ADR-016 §3).
const (
	// SettledWindow: settled runs are re-evaluated for this long after they
	// settle, which catches late bounces and the 72 h sweeper.
	SettledWindow = 4 * 24 * time.Hour
	// settledLookback bounds the id range the settled pass scans: the
	// latest a run can settle is the 7-day schedule horizon plus dispatch.
	settledLookback = 11 * 24 * time.Hour
	batchSize       = 500
	maxBatches      = 20 // per pass per run: up to 10,000 runs a minute each
)

// Service is the run service.
type Service struct {
	st  store.Store
	log *slog.Logger
	now func() time.Time

	// Finalizer cursors (leader-local; a new leader starts from the top).
	cursor [2]uuid.UUID

	mEvaluated *prometheus.CounterVec
	mChanges   *prometheus.CounterVec
	mWrapped   *prometheus.CounterVec
}

// New builds the service.
func New(st store.Store, log *slog.Logger, reg prometheus.Registerer) *Service {
	s := &Service{st: st, log: log, now: time.Now,
		mEvaluated: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "notifex_run_settle_evaluated_total", Help: "Runs the finalizer evaluated, by pass (unsettled, settled).",
		}, []string{"pass"}),
		mChanges: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "notifex_run_status_changes_total", Help: "Run status changes made by the finalizer, by new status.",
		}, []string{"status"}),
		mWrapped: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "notifex_run_settle_cycles_total", Help: "Completed finalizer cycles over all candidate runs, by pass (a slow rate means a backlog).",
		}, []string{"pass"}),
	}
	if reg != nil {
		reg.MustRegister(s.mEvaluated, s.mChanges, s.mWrapped)
	}
	return s
}

// SetClock overrides the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// SettleResult is one finalizer run.
type SettleResult struct {
	Evaluated int
	Changes   []store.RunChange
}

// Settle runs both finalizer passes (every minute on the scheduler
// leader): unsettled runs of any age, then runs settled within
// SettledWindow. Each pass resumes where the last one stopped and wraps
// around when it reaches the end, so the work per run is bounded.
func (s *Service) Settle(ctx context.Context) (SettleResult, error) {
	var res SettleResult
	now := s.now().UTC()
	for i, unsettled := range []bool{true, false} {
		pass := "settled"
		minID := v7Floor(now.Add(-settledLookback))
		if unsettled {
			pass, minID = "unsettled", uuid.Nil
		}
		for range maxBatches {
			b, err := s.st.RunJobs().Settle(ctx, unsettled, minID, s.cursor[i], now.Add(-SettledWindow), batchSize, now)
			if err != nil {
				return res, fmt.Errorf("runs: settle %s: %w", pass, err)
			}
			res.Evaluated += b.Evaluated
			res.Changes = append(res.Changes, b.Changes...)
			s.mEvaluated.WithLabelValues(pass).Add(float64(b.Evaluated))
			if b.Evaluated < batchSize {
				s.cursor[i] = uuid.Nil
				s.mWrapped.WithLabelValues(pass).Inc()
				break
			}
			s.cursor[i] = b.Last
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
		}
	}
	for _, c := range res.Changes {
		s.mChanges.WithLabelValues(string(c.To)).Inc()
		s.log.DebugContext(ctx, "run status", slog.String("tenant_id", c.TenantID.String()), slog.String("run_id", c.RunID.String()),
			slog.String("from", string(c.From)), slog.String("to", string(c.To)))
	}
	return res, nil
}

// v7Floor is the smallest UUIDv7 of time t: a lower bound for ids
// generated at or after t.
func v7Floor(t time.Time) uuid.UUID {
	var u uuid.UUID
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(max(t.UnixMilli(), 0)))
	copy(u[0:6], ms[2:8])
	return u
}

// ---- console reads (any member, ADR-016 §7)

// Query filters an application's run list.
type Query struct {
	Environment *store.EnvironmentName
	Workflow    string
	Status      *store.RunStatus
	From, To    *time.Time
	Page        store.Page
}

// Summary is a run in a list, with its environment's name.
type Summary struct {
	trigger.RunSummary
	Environment store.EnvironmentName
}

// View is a run with its notifications.
type View struct {
	trigger.RunView
	Environment store.EnvironmentName
}

func require(a tenant.Actor, c rbac.Capability) error {
	if !rbac.Allow(a.Role, c) {
		return fmt.Errorf("%w: %s requires %s", tenant.ErrForbidden, a.Role, c)
	}
	return nil
}

// environments maps an application's environment ids to names; an unknown
// application is ErrNotFound.
func (s *Service) environments(ctx context.Context, tid store.TenantID, appID uuid.UUID) (map[uuid.UUID]store.EnvironmentName, error) {
	if _, err := s.st.Applications().Get(ctx, tid, appID); err != nil {
		return nil, err
	}
	envs, err := s.st.Environments().List(ctx, tid, appID)
	if err != nil {
		return nil, err
	}
	m := make(map[uuid.UUID]store.EnvironmentName, len(envs))
	for _, e := range envs {
		m[e.ID] = e.Name
	}
	return m, nil
}

// List returns an application's runs across its environments, newest first.
func (s *Service) List(ctx context.Context, a tenant.Actor, appID uuid.UUID, q Query) ([]Summary, error) {
	if err := require(a, rbac.ViewTenant); err != nil {
		return nil, err
	}
	envs, err := s.environments(ctx, a.TenantID, appID)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	f := store.RunFilter{ApplicationID: appID, WorkflowKey: q.Workflow, Status: q.Status, From: q.From, To: q.To, Page: q.Page}
	if q.Environment != nil {
		id, ok := envID(envs, *q.Environment)
		if !ok {
			return []Summary{}, nil
		}
		f.EnvironmentID = &id
	}
	rs, err := trigger.Summaries(ctx, s.st, a.TenantID, f)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, len(rs))
	for i, r := range rs {
		out[i] = Summary{RunSummary: r, Environment: envs[r.Run.EnvironmentID]}
	}
	return out, nil
}

func envID(envs map[uuid.UUID]store.EnvironmentName, name store.EnvironmentName) (uuid.UUID, bool) {
	for id, n := range envs {
		if n == name {
			return id, true
		}
	}
	return uuid.Nil, false
}

// Get returns one of the application's runs with its notifications.
func (s *Service) Get(ctx context.Context, a tenant.Actor, appID, id uuid.UUID) (View, error) {
	if err := require(a, rbac.ViewTenant); err != nil {
		return View{}, err
	}
	r, err := s.st.Runs().Get(ctx, a.TenantID, id)
	if err != nil {
		return View{}, fmt.Errorf("get run: %w", err)
	}
	if r.ApplicationID != appID {
		return View{}, fmt.Errorf("get run: %w", store.ErrNotFound)
	}
	envs, err := s.environments(ctx, a.TenantID, appID)
	if err != nil {
		return View{}, fmt.Errorf("get run: %w", err)
	}
	ns, err := s.st.Notifications().ListForRun(ctx, a.TenantID, r)
	if err != nil {
		return View{}, fmt.Errorf("get run: %w", err)
	}
	outs := trigger.OutcomesOf(r, ns)
	return View{RunView: trigger.RunView{Run: r, Counts: trigger.CountOutcomes(outs), Notifications: outs}, Environment: envs[r.EnvironmentID]}, nil
}

// GetNotification returns one of the application's notifications with its
// timeline (metadata only).
func (s *Service) GetNotification(ctx context.Context, a tenant.Actor, appID, id uuid.UUID) (trigger.NotificationView, error) {
	if err := require(a, rbac.ViewTenant); err != nil {
		return trigger.NotificationView{}, err
	}
	n, err := s.st.Notifications().Get(ctx, a.TenantID, id)
	if err != nil {
		return trigger.NotificationView{}, fmt.Errorf("get notification: %w", err)
	}
	if n.ApplicationID != appID {
		return trigger.NotificationView{}, fmt.Errorf("get notification: %w", store.ErrNotFound)
	}
	evs, err := s.st.Events().List(ctx, a.TenantID, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return trigger.NotificationView{}, fmt.Errorf("get notification: %w", err)
	}
	return trigger.NotificationViewOf(n, evs), nil
}
