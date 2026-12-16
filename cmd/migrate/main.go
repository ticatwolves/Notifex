// Command migrate applies the versioned SQL migrations embedded from
// migrations/. It runs as a one-off ECS task before each deploy (and as a
// one-shot compose service locally). Forward-only: there is no down command;
// schema changes follow expand/contract.
//
//	migrate up        apply pending migrations (default)
//	migrate version   print the applied version
//
// With MIGRATE_MANAGE_ROLES (required outside local), `up` connects as the
// RDS master user, ensures the group roles, applies migrations as
// notifex_owner and ensures the service logins (ADR-019 slice 5).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/ticatwolves/notifex/internal/app"
	"github.com/ticatwolves/notifex/internal/config"
	"github.com/ticatwolves/notifex/internal/db"
	"github.com/ticatwolves/notifex/internal/observability"
)

func main() { os.Exit(run()) }

func run() int {
	cmd := "up"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	cfg, err := config.Load("migrate", app.Version)
	if err != nil {
		fmt.Fprintln(os.Stderr, "notifex-migrate: config:", err)
		return 2
	}
	log := observability.NewLogger(cfg, os.Stdout)
	if cfg.DatabaseURL == "" {
		log.Error("DATABASE_URL is required")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	switch cmd {
	case "up":
		if cfg.Deployed() && !cfg.MigrateManageRoles {
			log.Error("MIGRATE_MANAGE_ROLES is required outside local: services connect as their own logins, never the master user")
			return 2
		}
		if err := up(ctx, cfg, log); err != nil {
			log.Error("migration failed", slog.Any("error", err))
			return 1
		}
	case "version":
		v, dirty, err := db.SchemaVersion(cfg.DatabaseURL, log)
		if err != nil {
			log.Error("read version failed", slog.Any("error", err))
			return 1
		}
		fmt.Printf("version=%d dirty=%t\n", v, dirty)
	default:
		fmt.Fprintf(os.Stderr, "usage: migrate [up|version]\n")
		return 2
	}
	return 0
}

// up applies migrations, managing roles when configured.
func up(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	if !cfg.MigrateManageRoles {
		v, err := db.MigrateUp(ctx, cfg.DatabaseURL, log)
		if err != nil {
			return err
		}
		log.Info("schema is current", slog.Uint64("schema_version", uint64(v)))
		return nil
	}
	v, err := db.MigrateWithRoles(ctx, cfg.DatabaseURL,
		db.Logins(cfg.DBAppLoginPassword, cfg.DBSystemLoginPassword, cfg.DBSchedulerLoginPassword), log)
	if err != nil {
		return err
	}
	log.Info("schema and logins are current", slog.Uint64("schema_version", uint64(v)))
	return nil
}
