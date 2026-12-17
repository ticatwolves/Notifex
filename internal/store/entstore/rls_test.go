package entstore

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/storetest"
	"github.com/ticatwolves/notifex/internal/store/tenantscope"
)

// TestEveryTenantTableHasRLS: a table with tenant_id that the RLS migration
// doesn't cover would be guarded by the Go layer alone. New tables must add
// their policies (ADR-019 §5).
func TestEveryTenantTableHasRLS(t *testing.T) {
	t.Parallel()
	db := storetest.DB(t)
	rows, err := db.QueryContext(context.Background(), `
		SELECT c.relname, c.relrowsecurity,
		       EXISTS (SELECT 1 FROM pg_policy p WHERE p.polrelid = c.oid AND 'notifex_app'::regrole = ANY (p.polroles)),
		       EXISTS (SELECT 1 FROM pg_policy p WHERE p.polrelid = c.oid AND 'notifex_system'::regrole = ANY (p.polroles))
		FROM pg_attribute a
		JOIN pg_class c ON c.oid = a.attrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE a.attname = 'tenant_id' AND NOT a.attisdropped AND n.nspname = 'public'
		  AND c.relkind IN ('r', 'p') AND NOT c.relispartition`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		var name string
		var rls, app, system bool
		require.NoError(t, rows.Scan(&name, &rls, &app, &system))
		assert.True(t, rls && app && system, "%s: rls=%v app policy=%v system policy=%v", name, rls, app, system)
		n++
	}
	require.NoError(t, rows.Err())
	assert.GreaterOrEqual(t, n, 28)
}

// TestRLSEnforcedByPostgres goes around every Go-side guard (raw SQL, no
// interceptor) to show Postgres itself keeps tenants apart.
func TestRLSEnforcedByPostgres(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.graph(t), f.graph(t)
	c := f.s.cli()
	count := func(ctx context.Context, query string, args ...any) (int, error) {
		rows, err := c.QueryContext(ctx, query, args...)
		if err != nil {
			return 0, err
		}
		defer func() { _ = rows.Close() }()
		var n int
		for rows.Next() {
			if err := rows.Scan(&n); err != nil {
				return 0, err
			}
		}
		return n, rows.Err()
	}

	t.Run("an unscoped raw query on a tenant table errors, not empty", func(t *testing.T) {
		_, err := count(ctx, `SELECT count(*) FROM applications`)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no tenant scope")
		_, err = c.ExecContext(ctx, `UPDATE applications SET name = 'x'`)
		require.Error(t, err)
	})

	t.Run("a raw query scoped to A sees only A, even without a WHERE", func(t *testing.T) {
		n, err := count(scoped(ctx, a.tenant.ID), `SELECT count(*) FROM applications`)
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		n, err = count(scoped(ctx, a.tenant.ID), `SELECT count(*) FROM applications WHERE tenant_id = $1`, b.tenant.ID.UUID())
		require.NoError(t, err)
		assert.Zero(t, n, "B's rows are invisible to a query scoped to A")
	})

	t.Run("writes for another tenant are refused", func(t *testing.T) {
		res, err := c.ExecContext(scoped(ctx, a.tenant.ID), `UPDATE applications SET name = 'pwned' WHERE id = $1`, b.app.ID)
		require.NoError(t, err)
		n, _ := res.RowsAffected()
		assert.Zero(t, n)
		_, err = c.ExecContext(scoped(ctx, a.tenant.ID),
			`INSERT INTO applications (id, tenant_id, key, name, created_at, updated_at) VALUES ($1, $2, 'x', 'x', now(), now())`,
			uuid.Must(uuid.NewV7()), b.tenant.ID.UUID())
		require.Error(t, err, "WITH CHECK refuses a row for another tenant")
	})

	t.Run("a transaction follows each statement's scope", func(t *testing.T) {
		err := f.s.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
			tc := tx.(*Store).cli()
			for _, g := range []graph{a, b, a} {
				rows, err := tc.QueryContext(scoped(ctx, g.tenant.ID), `SELECT id FROM applications`)
				if err != nil {
					return err
				}
				var ids []uuid.UUID
				for rows.Next() {
					var id uuid.UUID
					if err := rows.Scan(&id); err != nil {
						return err
					}
					ids = append(ids, id)
				}
				_ = rows.Close()
				if len(ids) != 1 || ids[0] != g.app.ID {
					t.Errorf("tenant %s saw %v", g.tenant.ID, ids)
				}
			}
			// An unscoped statement after scoped ones doesn't inherit the scope.
			rows, err := tc.QueryContext(ctx, `SELECT count(*) FROM applications`)
			if err == nil {
				_ = rows.Close()
			}
			require.Error(t, err, "the scope is cleared for an unscoped statement")
			return nil
		})
		// The failed statement aborts the transaction.
		require.Error(t, err)
	})

	t.Run("bypass uses the system role and sees every tenant", func(t *testing.T) {
		n, err := count(tenantscope.Bypass(ctx, tenantscope.ReasonPlatform),
			`SELECT count(*) FROM applications WHERE tenant_id = ANY($1)`, []uuid.UUID{a.tenant.ID.UUID(), b.tenant.ID.UUID()})
		require.NoError(t, err)
		assert.Equal(t, 2, n)
		var role string
		rows, err := c.QueryContext(tenantscope.Bypass(ctx, tenantscope.ReasonPlatform), `SELECT current_user`)
		require.NoError(t, err)
		for rows.Next() {
			require.NoError(t, rows.Scan(&role))
		}
		require.NoError(t, rows.Close())
		assert.Equal(t, "notifex_system_test", role)
	})

	t.Run("a bypass can't join a transaction begun without one", func(t *testing.T) {
		err := f.s.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
			_, err := tx.(*Store).cli().ExecContext(tenantscope.Bypass(ctx, tenantscope.ReasonPlatform), `SELECT 1`)
			return err
		})
		require.ErrorIs(t, err, errBypassInTenantTx)
	})

	t.Run("the scope never leaks to the next user of a connection", func(t *testing.T) {
		for range 30 { // more than the pool, so connections are reused
			_, err := count(scoped(ctx, a.tenant.ID), `SELECT count(*) FROM applications`)
			require.NoError(t, err)
			_, err = count(ctx, `SELECT count(*) FROM applications`)
			require.Error(t, err, "a reused connection must not carry the last scope")
		}
		var setting string
		rows, err := c.QueryContext(ctx, `SELECT coalesce(current_setting('app.tenant_id', true), '')`)
		require.NoError(t, err)
		for rows.Next() {
			require.NoError(t, rows.Scan(&setting))
		}
		require.NoError(t, rows.Close())
		assert.Empty(t, setting)
	})
}
