// Command scheduler is the leader-elected background service (ADR-014 §7):
// outbox relay, scheduled_dispatch mover, partition maintenance and cleanup.
// Run two or more tasks for availability; one holds the lease at a time.
// Also the receipt jobs (ADR-015): parked-receipt replay, the
// sent_unconfirmed sweeper and the sender-reputation check. Payload purge
// rollups, the run-status finalizer and tenant alerts are Phase 5 (ADR-016).
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/ticatwolves/notifex/internal/alert"
	"github.com/ticatwolves/notifex/internal/app"
	"github.com/ticatwolves/notifex/internal/credential"
	"github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/db"
	"github.com/ticatwolves/notifex/internal/dispatch/sqsqueue"
	"github.com/ticatwolves/notifex/internal/lifecycle"
	"github.com/ticatwolves/notifex/internal/receipt"
	"github.com/ticatwolves/notifex/internal/retention"
	"github.com/ticatwolves/notifex/internal/rollup"
	"github.com/ticatwolves/notifex/internal/runs"
	"github.com/ticatwolves/notifex/internal/scheduler"
	"github.com/ticatwolves/notifex/internal/store/entstore"
	"github.com/ticatwolves/notifex/internal/tenant"
	"github.com/ticatwolves/notifex/internal/trigger"
)

func main() { os.Exit(app.Main("scheduler", build)) }

func build(ctx context.Context, rt *app.Runtime) ([]lifecycle.Component, error) {
	if rt.Config.DatabaseURL == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	sqlDB, err := db.Open(ctx, rt.Config.DatabaseURL, db.PoolConfig{})
	if err != nil {
		return nil, err
	}
	rt.OnShutdown(sqlDB.Close)
	rt.Health.Register("postgres", sqlDB.PingContext)

	client, err := sqsqueue.NewClient(ctx, rt.Config.AWSRegion, rt.Config.SQSEndpoint)
	if err != nil {
		return nil, err
	}
	q := sqsqueue.New(client, sqsqueue.Options{
		Prefix: rt.Config.QueuePrefix, FairQueues: rt.Config.SQSFairQueues, Log: rt.Logger, Metrics: rt.Metrics,
	})
	host, _ := os.Hostname()
	holder := fmt.Sprintf("%s/%d", host, os.Getpid())
	st := entstore.New(sqlDB)
	receipts := receipt.New(st, rt.Logger, rt.Metrics)
	if !rt.Config.SweeperEnforce || !rt.Config.SuspensionEnforce {
		rt.Logger.Warn("receipt jobs in dry run (they count and log, change nothing)",
			slog.Bool("sweeper_enforce", rt.Config.SweeperEnforce), slog.Bool("suspension_enforce", rt.Config.SuspensionEnforce))
	}
	if !rt.Config.PurgeEnforce || !rt.Config.PartitionDropEnforce {
		rt.Logger.Warn("retention jobs in dry run (they count and log, delete nothing)",
			slog.Bool("purge_enforce", rt.Config.PurgeEnforce), slog.Bool("partition_drop_enforce", rt.Config.PartitionDropEnforce))
	}
	s := scheduler.New(st, sqlDB, q, holder, rt.Logger, rt.Metrics).
		WithReceipts(receipts, rt.Config.SweeperEnforce, rt.Config.SuspensionEnforce).
		WithRuns(runs.New(st, rt.Logger, rt.Metrics)).
		WithRollups(rollup.New(st, rt.Logger, rt.Metrics)).
		WithRetention(retention.New(st, sqlDB, rt.Logger, rt.Metrics), rt.Config.PurgeEnforce, rt.Config.PartitionDropEnforce)
	if rt.Config.AlertsEnabled {
		triggers, err := alertTriggers(ctx, rt, st)
		if err != nil {
			return nil, err
		}
		s.WithAlerts(alert.New(st, triggers, rt.Logger, rt.Metrics))
	}
	return []lifecycle.Component{s}, nil
}

// alertTriggers builds the trigger service tenant alerts start runs with.
// No publisher: this process's relay publishes the outbox rows.
func alertTriggers(ctx context.Context, rt *app.Runtime, st *entstore.Store) (*trigger.Service, error) {
	keys, err := app.KeyProvider(ctx, rt)
	if err != nil {
		return nil, err
	}
	recipientKey, err := base64.StdEncoding.DecodeString(rt.Config.RecipientHashKey)
	if err != nil || len(recipientKey) < 32 {
		return nil, errors.New("RECIPIENT_HASH_KEY must be base64 of at least 32 bytes (ALERTS_ENABLED)")
	}
	tenants := tenant.NewService(st, keys, nil, rt.Logger, rt.Config.ConsoleURL, tenant.DefaultPolicy)
	cipher := crypto.NewCipher(keys, st.Tenants(), crypto.CipherOptions{Metrics: rt.Metrics})
	return trigger.NewService(st, tenants, credential.NewService(st, cipher), cipher, nil,
		trigger.Config{RecipientHashKey: recipientKey, PlatformSMSDailyCap: rt.Config.PlatformSMSDailyCap}, rt.Logger, nil), nil
}
