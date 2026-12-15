// Package storetest provides a real PostgreSQL for integration tests: one
// container per test binary, migrated with the embedded production migrations
// (not ent auto-migrate), so tests exercise exactly what ships.
//
// Tests share the database and stay independent by creating their own
// tenants. Set NOTIFEX_TEST_DATABASE_URL to use an existing empty database
// instead of a container. `go test -short` skips these tests.
//
// DB is the owner connection (fixtures and assertions; it bypasses row-level
// security). Pools returns the notifex_app and notifex_system logins a Store
// uses with RLS on (ADR-019 §5), as deployed: build stores from Pools.
package storetest

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/ticatwolves/notifex/internal/db"
)

// Image matches docker-compose.yml and ent/migrate/main.go.
const Image = "postgres:18-alpine@sha256:0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71"

var (
	once      sync.Once
	shared    *sql.DB
	sharedURL string
	appDB     *sql.DB
	systemDB  *sql.DB
	initErr   error
)

// Login roles the tests connect as (members of the migration's NOLOGIN
// roles). The password is a fixed test value for a throwaway container.
const (
	appLogin    = "notifex_app_test"
	systemLogin = "notifex_system_test"
	testPass    = "test"
)

// DB returns a migrated *sql.DB shared by all tests in the binary.
func DB(t testing.TB) *sql.DB {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: needs Docker/Postgres (run without -short)")
	}
	once.Do(func() { initErr = start() })
	if initErr != nil {
		t.Fatalf("storetest: %v", initErr)
	}
	return shared
}

// LoginURLs returns DSNs for the app and system test logins.
func LoginURLs(t testing.TB) (app, system string) {
	t.Helper()
	DB(t)
	return withUser(sharedURL, appLogin), withUser(sharedURL, systemLogin)
}

// Pools returns the app and system pools for entstore.New(storetest.Pools(t)).
func Pools(t testing.TB) (app, system *sql.DB) {
	t.Helper()
	DB(t)
	return appDB, systemDB
}

// URL returns the shared database URL (after DB has been called).
func URL(t testing.TB) string {
	t.Helper()
	DB(t)
	return sharedURL
}

func start() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	u := os.Getenv("NOTIFEX_TEST_DATABASE_URL")
	if u == "" {
		// The container is reaped by testcontainers' Ryuk sidecar when the
		// test binary exits.
		pg, err := postgres.Run(ctx, Image,
			postgres.WithDatabase("notifex_test"), postgres.WithUsername("test"), postgres.WithPassword("test"),
			postgres.BasicWaitStrategies())
		if err != nil {
			return fmt.Errorf("start postgres container: %w", err)
		}
		if u, err = pg.ConnectionString(ctx, "sslmode=disable"); err != nil {
			return fmt.Errorf("postgres connection string: %w", err)
		}
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, err := db.MigrateUp(ctx, u, log); err != nil {
		return err
	}
	pool := db.PoolConfig{MaxOpen: 20, MaxIdle: 20, MaxLifetime: time.Hour, MaxIdleTime: time.Hour}
	owner, err := db.Open(ctx, u, pool)
	if err != nil {
		return err
	}
	for login, group := range map[string]string{appLogin: "notifex_app", systemLogin: "notifex_system"} {
		if _, err := owner.ExecContext(ctx, fmt.Sprintf(`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%[1]s') THEN
				CREATE ROLE %[1]s LOGIN PASSWORD '%[3]s' IN ROLE %[2]s;
			END IF;
		END $$`, login, group, testPass)); err != nil {
			return fmt.Errorf("create login %s: %w", login, err)
		}
	}
	app, err := db.Open(ctx, withUser(u, appLogin), pool)
	if err != nil {
		return err
	}
	system, err := db.Open(ctx, withUser(u, systemLogin), pool)
	if err != nil {
		return err
	}
	shared, sharedURL, appDB, systemDB = owner, u, app, system
	return nil
}

// withUser returns u connecting as user with the test password.
func withUser(u, user string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	p.User = url.UserPassword(user, testPass)
	return p.String()
}
