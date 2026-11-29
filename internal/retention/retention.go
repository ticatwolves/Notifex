// Package retention enforces ADR-006's retention promise (ADR-016 §6): the
// hourly payload purge and the daily metadata cleanup (old partitions, old
// runs, unreferenced config snapshots). Both are irreversible, so both ship
// as dry runs that only count and log until enabled per environment.
package retention

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ticatwolves/notifex/internal/db/partition"
	"github.com/ticatwolves/notifex/internal/store"
)

// Retention constants (ADR-006, ADR-016 §6).
const (
	// MetadataRetention is how long notification metadata, runs and their
	// snapshots are kept: 90 days + the 7-day schedule horizon + margin.
	MetadataRetention = 100 * 24 * time.Hour
	batch             = 1000
	maxBatches        = 50
)

// Tables are the partitioned tables the metadata cleanup drops from.
var Tables = []string{"notifications", "notification_events"}

// Service runs the retention jobs. It works across tenants.
type Service struct {
	st    store.Store
	parts *partition.Manager
	log   *slog.Logger
	now   func() time.Time

	mChanged  *prometheus.CounterVec
	mCoverage *prometheus.GaugeVec
}

// New builds the service. db may be nil (no partition operations).
func New(st store.Store, db *sql.DB, log *slog.Logger, reg prometheus.Registerer) *Service {
	s := &Service{st: st, log: log, now: time.Now,
		mChanged: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "notifex_retention_rows_total", Help: "Rows purged or deleted by retention, by kind and mode (enforced or dry_run).",
		}, []string{"kind", "mode"}),
		mCoverage: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "notifex_partition_coverage_days", Help: "Days of daily partitions ahead of today, by table (alert below 7).",
		}, []string{"table"}),
	}
	if db != nil {
		s.parts = partition.New(db)
	}
	if reg != nil {
		reg.MustRegister(s.mChanged, s.mCoverage)
	}
	return s
}

// SetClock overrides the clock (tests); it also drives the partition
// manager's retention guard.
func (s *Service) SetClock(now func() time.Time) {
	s.now = now
	if s.parts != nil {
		s.parts.Now = now
	}
}

func mode(enforce bool) string {
	if enforce {
		return "enforced"
	}
	return "dry_run"
}

// loop runs one batched operation until a batch comes back short. In a dry
// run nothing changes, so the first batch is the whole answer.
func (s *Service) loop(ctx context.Context, kind string, enforce bool, op func(dryRun bool) (int, error)) (int, error) {
	total := 0
	for range maxBatches {
		n, err := op(!enforce)
		if err != nil {
			return total, fmt.Errorf("retention: %s: %w", kind, err)
		}
		total += n
		if !enforce || n < batch || ctx.Err() != nil {
			break
		}
	}
	s.mChanged.WithLabelValues(kind, mode(enforce)).Add(float64(total))
	return total, nil
}

// PurgeResult is one purge run.
type PurgeResult struct {
	Notifications int // notifications whose personal data was cleared
	Runs          int // runs whose payload was cleared
}

// Purge clears personal data past each tenant's retention (hourly). With
// enforce false it only counts.
func (s *Service) Purge(ctx context.Context, enforce bool) (PurgeResult, error) {
	var r PurgeResult
	var err error
	now := s.now().UTC()
	if r.Notifications, err = s.loop(ctx, "notification_payload", enforce, func(dry bool) (int, error) {
		return s.st.Retention().PurgeNotifications(ctx, now, batch, dry)
	}); err != nil {
		return r, err
	}
	if r.Runs, err = s.loop(ctx, "run_payload", enforce, func(dry bool) (int, error) {
		return s.st.Retention().PurgeRunPayloads(ctx, now, batch, dry)
	}); err != nil {
		return r, err
	}
	if r.Notifications+r.Runs > 0 {
		s.log.InfoContext(ctx, "payload purge", slog.Int("notifications", r.Notifications), slog.Int("runs", r.Runs), slog.Bool("enforce", enforce))
	}
	return r, nil
}

// CleanupResult is one metadata cleanup run.
type CleanupResult struct {
	Partitions []string // dropped (or, in a dry run, due to be dropped)
	Runs       int
	Snapshots  int
}

// Cleanup removes metadata older than MetadataRetention (daily): daily
// partitions of the notification tables (the partition manager refuses
// anything under 90 days), then runs, then config snapshots no run uses.
func (s *Service) Cleanup(ctx context.Context, enforce bool) (CleanupResult, error) {
	var r CleanupResult
	now := s.now().UTC()
	cutoff := now.Add(-MetadataRetention)
	if s.parts != nil {
		for _, t := range Tables {
			if enforce {
				dropped, err := s.parts.Drop(ctx, t, cutoff)
				r.Partitions = append(r.Partitions, dropped...)
				if err != nil {
					return r, fmt.Errorf("retention: drop %s: %w", t, err)
				}
				continue
			}
			parts, err := s.parts.List(ctx, t)
			if err != nil {
				return r, fmt.Errorf("retention: list %s: %w", t, err)
			}
			for _, p := range parts {
				if !p.To.After(partition.Day(cutoff)) {
					r.Partitions = append(r.Partitions, p.Name)
				}
			}
		}
		s.mChanged.WithLabelValues("partition", mode(enforce)).Add(float64(len(r.Partitions)))
	}
	var err error
	if r.Runs, err = s.loop(ctx, "run", enforce, func(dry bool) (int, error) {
		return s.st.Retention().DeleteRunsBefore(ctx, cutoff, batch, dry)
	}); err != nil {
		return r, err
	}
	if r.Snapshots, err = s.loop(ctx, "snapshot", enforce, func(dry bool) (int, error) {
		return s.st.Retention().DeleteUnreferencedSnapshots(ctx, cutoff, batch, dry)
	}); err != nil {
		return r, err
	}
	if len(r.Partitions)+r.Runs+r.Snapshots > 0 {
		s.log.InfoContext(ctx, "metadata cleanup", slog.Any("partitions", r.Partitions), slog.Int("runs", r.Runs),
			slog.Int("snapshots", r.Snapshots), slog.Bool("enforce", enforce))
	}
	return r, nil
}

// Coverage records how many days of partitions exist ahead of today.
func (s *Service) Coverage(ctx context.Context) error {
	if s.parts == nil {
		return nil
	}
	today := partition.Day(s.now())
	for _, t := range Tables {
		end, err := s.parts.Coverage(ctx, t)
		if err != nil {
			return fmt.Errorf("retention: coverage %s: %w", t, err)
		}
		days := 0.0
		if !end.IsZero() {
			days = end.Sub(today).Hours() / 24
		}
		s.mCoverage.WithLabelValues(t).Set(days)
	}
	return nil
}
