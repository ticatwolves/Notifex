package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ticatwolves/notifex/internal/config"
	"github.com/ticatwolves/notifex/internal/db"
	"github.com/ticatwolves/notifex/internal/store/entstore"
)

// Store opens the store for a service on the request or dispatch path, with
// its pools closed on shutdown and checked by /readyz.
func Store(ctx context.Context, rt *Runtime) (*entstore.Store, error) {
	st, pools, err := OpenStore(ctx, rt.Config)
	if err != nil {
		return nil, err
	}
	for name, p := range pools {
		rt.OnShutdown(p.Close)
		rt.Health.Register(name, p.PingContext)
	}
	return st, nil
}

// OpenStore opens the store's pools. With DATABASE_SYSTEM_URL set, row-level
// security is on (ADR-019 §5): DATABASE_URL must be a notifex_app login and
// DATABASE_SYSTEM_URL a notifex_system login, and both are checked before
// the store is returned. Outside local it is required, so a deployed service
// never runs with the Go-side tenant scope as its only guard.
func OpenStore(ctx context.Context, cfg config.Config) (*entstore.Store, map[string]*sql.DB, error) {
	if cfg.DatabaseURL == "" {
		return nil, nil, errors.New("DATABASE_URL is required")
	}
	if cfg.DatabaseSystemURL == "" && cfg.Deployed() {
		return nil, nil, errors.New("DATABASE_SYSTEM_URL is required outside local: row-level security is on in deployed environments")
	}
	app, err := db.Open(ctx, cfg.DatabaseURL, db.PoolConfig{})
	if err != nil {
		return nil, nil, err
	}
	if cfg.DatabaseSystemURL == "" {
		return entstore.New(app), map[string]*sql.DB{"postgres": app}, nil
	}
	system, err := db.Open(ctx, cfg.DatabaseSystemURL, db.PoolConfig{})
	if err != nil {
		_ = app.Close()
		return nil, nil, err
	}
	if err := errors.Join(
		checkRole(ctx, app, "DATABASE_URL", "notifex_app", "notifex_system"),
		checkRole(ctx, system, "DATABASE_SYSTEM_URL", "notifex_system", "notifex_app"),
	); err != nil {
		_ = app.Close()
		_ = system.Close()
		return nil, nil, err
	}
	return entstore.New(app, system), map[string]*sql.DB{"postgres": app, "postgres_system": system}, nil
}

// checkRole verifies that a pool's login is a member of want and not of
// other, and can't bypass row-level security: not a superuser, not
// BYPASSRLS, not a member of the role that owns the tables (owners bypass
// RLS, which is enabled without FORCE).
func checkRole(ctx context.Context, pool *sql.DB, env, want, other string) error {
	var user string
	var member, crosses, bypass, owner bool
	err := pool.QueryRowContext(ctx, `
		SELECT current_user,
		       pg_has_role(current_user, $1, 'MEMBER'),
		       pg_has_role(current_user, $2, 'MEMBER'),
		       r.rolsuper OR r.rolbypassrls,
		       pg_has_role(current_user, c.relowner, 'MEMBER')
		FROM pg_roles r, pg_class c
		WHERE r.rolname = current_user AND c.oid = 'public.runs'::regclass`, want, other).
		Scan(&user, &member, &crosses, &bypass, &owner)
	if err != nil {
		return fmt.Errorf("%s: check role: %w", env, err)
	}
	switch {
	case bypass || owner:
		return fmt.Errorf("%s: role %q bypasses row-level security (superuser, BYPASSRLS or table owner); use a %s login", env, user, want)
	case !member:
		return fmt.Errorf("%s: role %q is not a member of %s", env, user, want)
	case crosses:
		return fmt.Errorf("%s: role %q must not be a member of %s", env, user, other)
	}
	return nil
}
