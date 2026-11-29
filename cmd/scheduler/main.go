// Command scheduler is the leader-elected background service (ADR-014 §7):
// outbox relay, scheduled_dispatch mover, partition maintenance and cleanup.
// Run two or more tasks for availability; one holds the lease at a time.
// Also the receipt jobs (ADR-015): parked-receipt replay, the
// sent_unconfirmed sweeper and the sender-reputation check. Payload purge
// and rollups arrive in Phase 5.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/ticatwolves/notifex/internal/app"
	"github.com/ticatwolves/notifex/internal/db"
	"github.com/ticatwolves/notifex/internal/dispatch/sqsqueue"
	"github.com/ticatwolves/notifex/internal/lifecycle"
	"github.com/ticatwolves/notifex/internal/receipt"
	"github.com/ticatwolves/notifex/internal/retention"
	"github.com/ticatwolves/notifex/internal/scheduler"
	"github.com/ticatwolves/notifex/internal/store/entstore"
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
		WithRetention(retention.New(st, sqlDB, rt.Logger, rt.Metrics), rt.Config.PurgeEnforce, rt.Config.PartitionDropEnforce)
	return []lifecycle.Component{s}, nil
}
