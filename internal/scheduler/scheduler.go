// Package scheduler is the leader-elected background loop (ADR-004,
// ADR-014 §7): outbox relay, scheduled-dispatch mover, partition
// maintenance and cleanup. Exactly one scheduler task is leader at a time,
// through a lease row; the others stand by.
package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ticatwolves/notifex/internal/db/partition"
	"github.com/ticatwolves/notifex/internal/dispatch"
	"github.com/ticatwolves/notifex/internal/receipt"
	"github.com/ticatwolves/notifex/internal/retention"
	"github.com/ticatwolves/notifex/internal/runs"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/tenantscope"
)

// Defaults (ADR-014 §7).
const (
	LeaseName        = "scheduler"
	LeaseTTL         = 15 * time.Second
	RenewEvery       = 5 * time.Second
	Tick             = time.Second
	MaintainEvery    = time.Hour
	BatchSize        = 100
	PartitionsAhead  = 14
	PublishedKeepFor = 24 * time.Hour
	ReplayEvery      = time.Minute
	SweepEvery       = time.Hour
	ReputationEvery  = time.Hour
	// VendorEventsKeepFor matches notification metadata retention (ADR-006);
	// ReputationKeepFor is a week of hourly counters.
	SettleEvery         = time.Minute
	RollupEvery         = 5 * time.Minute
	AlertEvery          = 5 * time.Minute
	PurgeEvery          = time.Hour
	CleanupEvery        = 24 * time.Hour
	VendorEventsKeepFor = 90 * 24 * time.Hour
	ReputationKeepFor   = 7 * 24 * time.Hour
)

// Alerts evaluates tenant alert rules (ADR-016 §9).
type Alerts interface {
	Evaluate(ctx context.Context) error
}

// Rollups are the rollup jobs (ADR-016 §1).
type Rollups interface {
	Run(ctx context.Context) error
	Prune(ctx context.Context) error
}

// Runs is the run-status finalizer (ADR-016 §3).
type Runs interface {
	Settle(ctx context.Context) (runs.SettleResult, error)
}

// Retention is the retention service's job surface (ADR-016 §6).
type Retention interface {
	Purge(ctx context.Context, enforce bool) (retention.PurgeResult, error)
	Cleanup(ctx context.Context, enforce bool) (retention.CleanupResult, error)
	Coverage(ctx context.Context) error
}

// Receipts is the receipt service's job surface (ADR-015 §1, §4, §6).
type Receipts interface {
	ReplayParked(ctx context.Context, limit int) (applied, dropped int, err error)
	Sweep(ctx context.Context, enforce bool) (receipt.SweepResult, error)
	CheckReputation(ctx context.Context, enforce bool) ([]receipt.Suspension, error)
}

// PartitionedTables are kept PartitionsAhead days ahead.
var PartitionedTables = []string{"notifications", "notification_events"}

// Scheduler runs the leader jobs. It is a lifecycle.Component.
type Scheduler struct {
	st     store.Store
	parts  *partition.Manager
	q      dispatch.JobQueue
	holder string
	log    *slog.Logger
	now    func() time.Time

	leader         bool
	lastRenew      time.Time
	lastMaintain   time.Time
	lastReplay     time.Time
	lastSweep      time.Time
	lastReputation time.Time

	receipts       Receipts
	sweepEnforce   bool
	suspendEnforce bool

	runs       Runs
	lastSettle time.Time

	alerts    Alerts
	lastAlert time.Time

	rollups         Rollups
	lastRollup      time.Time
	lastRollupPrune time.Time

	retention    Retention
	purgeEnforce bool
	dropEnforce  bool
	lastPurge    time.Time
	lastCleanup  time.Time

	mLeader   prometheus.Gauge
	mLag      prometheus.Gauge
	mRelayed  prometheus.Counter
	mMoved    prometheus.Counter
	mFailures *prometheus.CounterVec
}

// New builds a scheduler. holder identifies this task (hostname + pid).
func New(st store.Store, db *sql.DB, q dispatch.JobQueue, holder string, log *slog.Logger, reg prometheus.Registerer) *Scheduler {
	s := &Scheduler{
		st: st, q: q, holder: holder, log: log, now: time.Now,
		mLeader:   prometheus.NewGauge(prometheus.GaugeOpts{Name: "notifex_scheduler_leader", Help: "1 while this task holds the scheduler lease."}),
		mLag:      prometheus.NewGauge(prometheus.GaugeOpts{Name: "notifex_outbox_lag_seconds", Help: "Age of the oldest unpublished outbox row."}),
		mRelayed:  prometheus.NewCounter(prometheus.CounterOpts{Name: "notifex_outbox_relayed_total", Help: "Outbox rows published by the relay."}),
		mMoved:    prometheus.NewCounter(prometheus.CounterOpts{Name: "notifex_scheduled_moved_total", Help: "Due scheduled_dispatch rows moved to the outbox."}),
		mFailures: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "notifex_scheduler_job_failures_total", Help: "Scheduler job failures by job."}, []string{"job"}),
	}
	if db != nil {
		s.parts = partition.New(db)
	}
	if reg != nil {
		reg.MustRegister(s.mLeader, s.mLag, s.mRelayed, s.mMoved, s.mFailures)
	}
	return s
}

// WithReceipts enables the receipt jobs: parked-receipt replay, the
// sent_unconfirmed sweeper and the reputation check. The enforce flags turn
// the last two from dry runs into changes (SWEEPER_ENFORCE,
// SUSPENSION_ENFORCE).
func (s *Scheduler) WithReceipts(r Receipts, sweepEnforce, suspendEnforce bool) *Scheduler {
	s.receipts, s.sweepEnforce, s.suspendEnforce = r, sweepEnforce, suspendEnforce
	return s
}

// WithAlerts enables tenant alert evaluation (every 5 minutes, after the
// rollups it reads).
func (s *Scheduler) WithAlerts(a Alerts) *Scheduler {
	s.alerts = a
	return s
}

// WithRollups enables the rollups (every 5 minutes) and their pruning (daily).
func (s *Scheduler) WithRollups(r Rollups) *Scheduler {
	s.rollups = r
	return s
}

// WithRuns enables the run-status finalizer (every minute).
func (s *Scheduler) WithRuns(r Runs) *Scheduler {
	s.runs = r
	return s
}

// WithRetention enables the retention jobs: the hourly payload purge, the
// daily metadata cleanup and the partition coverage gauge. The enforce flags
// (PURGE_ENFORCE, PARTITION_DROP_ENFORCE) turn dry runs into changes.
func (s *Scheduler) WithRetention(r Retention, purgeEnforce, dropEnforce bool) *Scheduler {
	s.retention, s.purgeEnforce, s.dropEnforce = r, purgeEnforce, dropEnforce
	return s
}

// SetClock overrides the clock (tests).
func (s *Scheduler) SetClock(now func() time.Time) { s.now = now }

// Name implements lifecycle.Component.
func (s *Scheduler) Name() string { return "scheduler" }

// Start implements lifecycle.Component: it ticks until ctx is done.
func (s *Scheduler) Start(ctx context.Context) error {
	t := time.NewTicker(Tick)
	defer t.Stop()
	for {
		s.Step(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// Stop implements lifecycle.Component: it gives up the lease so another
// task takes over at once.
func (s *Scheduler) Stop(ctx context.Context) error {
	if !s.leader {
		return nil
	}
	s.leader = false
	s.mLeader.Set(0)
	if err := s.st.Leases().Release(ctx, LeaseName, s.holder); err != nil {
		return fmt.Errorf("scheduler: release lease: %w", err)
	}
	return nil
}

// IsLeader reports whether this task held the lease at its last renewal.
func (s *Scheduler) IsLeader() bool { return s.leader }

// Step renews (or takes) the lease and, as leader, runs one round of jobs.
func (s *Scheduler) Step(ctx context.Context) {
	now := s.now()
	if !s.leader || now.Sub(s.lastRenew) >= RenewEvery {
		ok, err := s.st.Leases().Acquire(ctx, LeaseName, s.holder, now, LeaseTTL)
		if err != nil {
			s.fail(ctx, "lease", err)
			ok = false
		}
		if ok != s.leader {
			s.log.InfoContext(ctx, "scheduler leadership changed", slog.Bool("leader", ok))
		}
		s.leader = ok
		s.lastRenew = now
		s.mLeader.Set(map[bool]float64{true: 1, false: 0}[ok])
	}
	if !s.leader {
		return
	}
	if _, err := s.MoveDue(ctx); err != nil {
		s.fail(ctx, "move", err)
	}
	for {
		n, err := s.RelayOnce(ctx)
		if err != nil {
			s.fail(ctx, "relay", err)
			break
		}
		if n < BatchSize || ctx.Err() != nil {
			break
		}
	}
	if oldest, err := s.st.Outbox().OldestUnpublished(ctx); err == nil {
		lag := 0.0
		if !oldest.IsZero() {
			lag = now.Sub(oldest).Seconds()
		}
		s.mLag.Set(lag)
	}
	s.receiptJobs(ctx, now)
	if s.runs != nil && now.Sub(s.lastSettle) >= SettleEvery {
		if _, err := s.runs.Settle(ctx); err != nil {
			s.fail(ctx, "settle_runs", err)
		} else {
			s.lastSettle = now
		}
	}
	if s.rollups != nil {
		if now.Sub(s.lastRollup) >= RollupEvery {
			if err := s.rollups.Run(ctx); err != nil {
				s.fail(ctx, "rollup", err)
			} else {
				s.lastRollup = now
			}
		}
		if now.Sub(s.lastRollupPrune) >= CleanupEvery {
			if err := s.rollups.Prune(ctx); err != nil {
				s.fail(ctx, "rollup_prune", err)
			} else {
				s.lastRollupPrune = now
			}
		}
	}
	if s.alerts != nil && now.Sub(s.lastAlert) >= AlertEvery {
		if err := s.alerts.Evaluate(ctx); err != nil {
			s.fail(ctx, "alerts", err)
		}
		s.lastAlert = now // one rule's failure doesn't make the others re-run early
	}
	s.retentionJobs(ctx, now)
	if now.Sub(s.lastMaintain) >= MaintainEvery {
		if err := s.Maintain(ctx); err != nil {
			s.fail(ctx, "maintain", err)
		} else {
			s.lastMaintain = now
		}
	}
}

func (s *Scheduler) receiptJobs(ctx context.Context, now time.Time) {
	if s.receipts == nil {
		return
	}
	if now.Sub(s.lastReplay) >= ReplayEvery {
		if _, _, err := s.receipts.ReplayParked(ctx, BatchSize*10); err != nil {
			s.fail(ctx, "receipt_replay", err)
		} else {
			s.lastReplay = now
		}
	}
	if now.Sub(s.lastSweep) >= SweepEvery {
		if res, err := s.receipts.Sweep(ctx, s.sweepEnforce); err != nil {
			s.fail(ctx, "sweeper", err)
		} else {
			s.lastSweep = now
			if res.Candidates > 0 {
				s.log.InfoContext(ctx, "sent_unconfirmed sweep", slog.Int("candidates", res.Candidates),
					slog.Int("changed", res.Changed), slog.Bool("enforce", s.sweepEnforce))
			}
		}
	}
	if now.Sub(s.lastReputation) >= ReputationEvery {
		if _, err := s.receipts.CheckReputation(ctx, s.suspendEnforce); err != nil {
			s.fail(ctx, "reputation", err)
		} else {
			s.lastReputation = now
		}
	}
}

func (s *Scheduler) retentionJobs(ctx context.Context, now time.Time) {
	if s.retention == nil {
		return
	}
	if now.Sub(s.lastPurge) >= PurgeEvery {
		if _, err := s.retention.Purge(ctx, s.purgeEnforce); err != nil {
			s.fail(ctx, "purge", err)
		} else {
			s.lastPurge = now
			if err := s.retention.Coverage(ctx); err != nil {
				s.fail(ctx, "coverage", err)
			}
		}
	}
	if now.Sub(s.lastCleanup) >= CleanupEvery {
		if _, err := s.retention.Cleanup(ctx, s.dropEnforce); err != nil {
			s.fail(ctx, "cleanup", err)
		} else {
			s.lastCleanup = now
		}
	}
}

func (s *Scheduler) fail(ctx context.Context, job string, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	s.mFailures.WithLabelValues(job).Inc()
	s.log.WarnContext(ctx, "scheduler job failed", slog.String("job", job), slog.Any("error", err))
}

// RelayOnce publishes up to BatchSize unpublished outbox rows: lock them
// (SKIP LOCKED, so concurrent relays never take the same rows), publish,
// mark published, commit. A publish failure rolls back; the rows stay
// unpublished for the next round (ADR-004).
func (s *Scheduler) RelayOnce(ctx context.Context) (int, error) {
	// Every tenant's rows (ADR-019 §5: with RLS, on the system pool).
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	n := 0
	err := s.st.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
		rows, err := tx.Outbox().ClaimUnpublished(ctx, BatchSize)
		if err != nil || len(rows) == 0 {
			return err
		}
		now := s.now().UTC()
		msgs := make([]dispatch.OutboundMessage, len(rows))
		ids := make([]int64, len(rows))
		for i, r := range rows {
			msgs[i] = dispatch.FromOutbox(r, now)
			ids[i] = r.ID
		}
		if err := s.q.Publish(ctx, msgs); err != nil {
			return err
		}
		if err := tx.Outbox().MarkPublished(ctx, ids, now); err != nil {
			return err
		}
		n = len(rows)
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("scheduler: relay: %w", err)
	}
	s.mRelayed.Add(float64(n))
	return n, nil
}

// MoveDue moves due scheduled_dispatch rows into the outbox in one
// transaction (taken rows are deleted as they are enqueued).
func (s *Scheduler) MoveDue(ctx context.Context) (int, error) {
	// Every tenant's rows (ADR-019 §5: with RLS, on the system pool).
	ctx = tenantscope.Bypass(ctx, tenantscope.ReasonSystemJob)
	n := 0
	err := s.st.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
		now := s.now().UTC()
		due, err := tx.Scheduled().TakeDue(ctx, now, BatchSize)
		if err != nil || len(due) == 0 {
			return err
		}
		byTenant := map[store.TenantID][]store.OutboxMessage{}
		for _, d := range due {
			byTenant[d.TenantID] = append(byTenant[d.TenantID], store.OutboxMessage{
				TenantID: d.TenantID, NotificationID: d.NotificationID, RunID: d.RunID, Channel: d.Channel,
				Attempt: d.Attempt, TraceParent: d.TraceParent,
			})
		}
		for tid, msgs := range byTenant {
			if _, err := tx.Outbox().Enqueue(ctx, tid, msgs, now); err != nil {
				return err
			}
		}
		n = len(due)
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("scheduler: move due: %w", err)
	}
	s.mMoved.Add(float64(n))
	return n, nil
}

// Maintain keeps partitions ahead and deletes expired bookkeeping rows.
func (s *Scheduler) Maintain(ctx context.Context) error {
	now := s.now().UTC()
	if s.parts != nil {
		for _, t := range PartitionedTables {
			if _, err := s.parts.Ensure(ctx, t, now.AddDate(0, 0, -1), PartitionsAhead+2); err != nil {
				return fmt.Errorf("scheduler: partitions %s: %w", t, err)
			}
		}
	}
	if _, err := s.st.Outbox().DeletePublishedBefore(ctx, now.Add(-PublishedKeepFor), 10_000); err != nil {
		return fmt.Errorf("scheduler: outbox cleanup: %w", err)
	}
	if _, err := s.st.Idempotency().DeleteExpired(ctx, now, 10_000); err != nil {
		return fmt.Errorf("scheduler: idempotency cleanup: %w", err)
	}
	if _, err := s.st.VendorEvents().DeleteBefore(ctx, now.Add(-VendorEventsKeepFor), 10_000); err != nil {
		return fmt.Errorf("scheduler: vendor events cleanup: %w", err)
	}
	if _, err := s.st.Reputation().DeleteBefore(ctx, now.Add(-ReputationKeepFor)); err != nil {
		return fmt.Errorf("scheduler: reputation cleanup: %w", err)
	}
	return nil
}
