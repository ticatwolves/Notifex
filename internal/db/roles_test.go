package db_test

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/ticatwolves/notifex/internal/app"
	"github.com/ticatwolves/notifex/internal/config"
	"github.com/ticatwolves/notifex/internal/db"
	"github.com/ticatwolves/notifex/internal/db/partition"
	"github.com/ticatwolves/notifex/internal/store/storetest"
)

// pw builds a test password of the minimum length without a key-shaped
// literal.
func pw(c string) string { return strings.Repeat(c, 40) }

// TestMigrateWithRolesLikeRDS runs the deployed migrate path on its own
// cluster (roles are cluster-wide) as an RDS-like master: CREATEROLE and
// CREATEDB, owner of its database, not a superuser.
func TestMigrateWithRolesLikeRDS(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	pg, err := postgres.Run(ctx, storetest.Image,
		postgres.WithDatabase("postgres"), postgres.WithUsername("super"), postgres.WithPassword("super"),
		postgres.BasicWaitStrategies(),
		// Log every statement, to prove no password ever reaches the server.
		testcontainers.WithCmdArgs("-c", "log_statement=all"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	superURL, err := pg.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	super, err := db.Open(ctx, superURL, db.PoolConfig{MaxOpen: 2})
	require.NoError(t, err)
	t.Cleanup(func() { _ = super.Close() })
	for _, s := range []string{
		`CREATE ROLE rdsmaster LOGIN PASSWORD 'master' CREATEROLE CREATEDB`,
		`CREATE DATABASE notifex OWNER rdsmaster`,
	} {
		_, err := super.ExecContext(ctx, s)
		require.NoError(t, err)
	}
	as := func(user, pass string) string {
		u, err := url.Parse(superURL)
		require.NoError(t, err)
		u.User = url.UserPassword(user, pass)
		u.Path = "/notifex"
		return u.String()
	}
	masterURL := as("rdsmaster", "master")
	logins := db.Logins(pw("a"), pw("s"), pw("o"))

	v, err := db.MigrateWithRoles(ctx, masterURL, logins, log)
	require.NoError(t, err)
	require.NotZero(t, v)

	check, err := db.Open(ctx, as("super", "super"), db.PoolConfig{MaxOpen: 2})
	require.NoError(t, err)
	t.Cleanup(func() { _ = check.Close() })

	t.Run("every object is owned by notifex_owner, none by the master", func(t *testing.T) {
		var owners []string
		rows, err := check.QueryContext(ctx, `
			SELECT DISTINCT pg_get_userbyid(c.relowner) FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'public' AND c.relkind IN ('r','p','S','v','m','i','I')`)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var o string
			require.NoError(t, rows.Scan(&o))
			owners = append(owners, o)
		}
		require.NoError(t, rows.Err())
		assert.Equal(t, []string{db.OwnerRole}, owners)
	})

	t.Run("each login is in exactly its group and can't bypass RLS", func(t *testing.T) {
		for _, l := range logins {
			var super, bypass, createrole bool
			var groups string
			require.NoError(t, check.QueryRowContext(ctx, `
				SELECT r.rolsuper, r.rolbypassrls, r.rolcreaterole,
				       coalesce(string_agg(g.rolname, ',' ORDER BY g.rolname), '')
				FROM pg_roles r
				LEFT JOIN pg_auth_members m ON m.member = r.oid
				LEFT JOIN pg_roles g ON g.oid = m.roleid
				WHERE r.rolname = $1 GROUP BY 1, 2, 3`, l.Name).Scan(&super, &bypass, &createrole, &groups))
			assert.False(t, super || bypass || createrole, l.Name)
			assert.Equal(t, l.Group, groups, l.Name)
		}
	})

	t.Run("the api, dispatcher and operator logins pass the startup checks", func(t *testing.T) {
		_, pools, err := app.OpenStore(ctx, config.Config{
			Env:               config.EnvStaging,
			DatabaseURL:       as("notifex_app_login", pw("a")),
			DatabaseSystemURL: as("notifex_system_login", pw("s")),
		})
		require.NoError(t, err)
		for _, p := range pools {
			_ = p.Close()
		}
	})

	t.Run("the scheduler login can create and drop partitions", func(t *testing.T) {
		sched, err := db.Open(ctx, as("notifex_scheduler_login", pw("o")), db.PoolConfig{MaxOpen: 2})
		require.NoError(t, err)
		defer func() { _ = sched.Close() }()
		m := partition.New(sched)
		old := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC) // past the retention floor, so Drop may take it
		created, err := m.Ensure(ctx, "notifications", old, 2)
		require.NoError(t, err)
		require.Len(t, created, 2)
		var owner string
		require.NoError(t, check.QueryRowContext(ctx, `SELECT pg_get_userbyid(relowner) FROM pg_class WHERE relname = $1`, created[1]).Scan(&owner))
		assert.Equal(t, db.OwnerRole, owner, "partitions are owned like the rest of the schema")
		dropped, err := m.Drop(ctx, "notifications", old.AddDate(0, 0, 1))
		require.NoError(t, err)
		assert.Contains(t, dropped, created[0])
		// The scheduler's cross-tenant jobs read every tenant's rows as owner.
		var n int
		require.NoError(t, sched.QueryRowContext(ctx, `SELECT count(*) FROM runs`).Scan(&n))
	})

	t.Run("the master can't read tenant data without switching role", func(t *testing.T) {
		master, err := db.Open(ctx, masterURL, db.PoolConfig{MaxOpen: 1})
		require.NoError(t, err)
		defer func() { _ = master.Close() }()
		_, err = master.ExecContext(ctx, `SELECT 1 FROM runs LIMIT 1`)
		require.Error(t, err, "membership in notifex_owner is SET-only, not inherited")
	})

	t.Run("rerunning is a no-op for the schema and rotates passwords", func(t *testing.T) {
		rotated := db.Logins(pw("b"), pw("t"), pw("p"))
		v2, err := db.MigrateWithRoles(ctx, masterURL, rotated, log)
		require.NoError(t, err)
		assert.Equal(t, v, v2)
		for i, l := range rotated {
			assert.NoError(t, ping(ctx, as(l.Name, l.Password)), "new password for %s", l.Name)
			assert.Error(t, ping(ctx, as(l.Name, logins[i].Password)), "old password for %s", l.Name)
		}
	})

	t.Run("a second group granted by the master is revoked on the next run", func(t *testing.T) {
		master, err := db.Open(ctx, masterURL, db.PoolConfig{MaxOpen: 1})
		require.NoError(t, err)
		defer func() { _ = master.Close() }()
		_, err = master.ExecContext(ctx, `GRANT notifex_system TO notifex_app_login`)
		require.NoError(t, err)
		_, err = db.MigrateWithRoles(ctx, masterURL, db.Logins(pw("b"), pw("t"), pw("p")), log)
		require.NoError(t, err)
		assert.Zero(t, memberships(t, check, "notifex_app_login", "notifex_system"))
	})

	t.Run("a second group the master can't revoke fails the run", func(t *testing.T) {
		_, err := check.ExecContext(ctx, `GRANT notifex_system TO notifex_app_login`) // granted by the superuser
		require.NoError(t, err)
		_, err = db.MigrateWithRoles(ctx, masterURL, db.Logins(pw("b"), pw("t"), pw("p")), log)
		require.ErrorContains(t, err, "also a member of notifex_system")
		_, err = check.ExecContext(ctx, `REVOKE notifex_system FROM notifex_app_login`)
		require.NoError(t, err)
	})

	t.Run("a short password is refused before any login changes", func(t *testing.T) {
		// The short one is second: the first login must keep its password.
		err := db.EnsureLogins(ctx, check, db.Logins(pw("c"), "short", pw("q")), log)
		require.ErrorContains(t, err, "at least 32 characters")
		_, err = db.MigrateWithRoles(ctx, masterURL, db.Logins(pw("c"), "short", pw("q")), log)
		require.ErrorContains(t, err, "at least 32 characters")
		assert.NoError(t, ping(ctx, as("notifex_app_login", pw("b"))), "the first login's password is unchanged")
	})

	t.Run("no password ever reaches the server, even with every statement logged", func(t *testing.T) {
		r, err := pg.Logs(ctx)
		require.NoError(t, err)
		raw, err := io.ReadAll(r)
		require.NoError(t, err)
		logs := string(raw)
		require.Contains(t, logs, "SCRAM-SHA-256$4096:", "statements were logged, with verifiers")
		for _, c := range []string{"a", "s", "o", "b", "t", "p"} {
			assert.NotContains(t, logs, pw(c), "a plaintext password reached the server log")
		}
	})

	t.Run("the server stores a verifier, never the password", func(t *testing.T) {
		var stored string
		require.NoError(t, check.QueryRowContext(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname = 'notifex_app_login'`).Scan(&stored))
		assert.True(t, strings.HasPrefix(stored, "SCRAM-SHA-256$4096:"))
		assert.NotContains(t, stored, pw("b"))
	})
}

func memberships(t *testing.T, c *sql.DB, member, group string) int {
	t.Helper()
	var n int
	require.NoError(t, c.QueryRowContext(context.Background(), `
		SELECT count(*) FROM pg_auth_members m
		WHERE m.member = $1::regrole AND m.roleid = $2::regrole`, member, group).Scan(&n))
	return n
}

func ping(ctx context.Context, dsn string) error {
	c, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = c.Close() }()
	return c.PingContext(ctx)
}
