package entstore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/store/tenantscope"
)

// Row-level security (ADR-019 §5). The ent interceptors scope every query by
// tenant in Go; RLS makes Postgres enforce the same scope, so a raw query
// that forgets its tenant filter can't read or write another tenant's rows.
//
// The tenant reaches Postgres as the transaction-local setting app.tenant_id,
// which the policies read through notifex_current_tenant() (it raises when
// the setting is missing). The driver routes each statement on its context:
//
//   - scoped (tenantscope.With): the app pool, in a transaction that sets
//     app.tenant_id first. A statement outside a caller's transaction gets a
//     short one of its own, committed when its rows are closed.
//   - bypassed (tenantscope.Bypass, a named reason): the system pool, whose
//     role sees every row. Only these named paths can cross tenants.
//   - neither: the app pool as is. Fine for tables without tenant_id; on a
//     tenant table Postgres raises.
//
// Without a system pool (New with one *sql.DB, as the table owner), there is
// one pool and nothing is set: the previous behaviour.

// errBypassInTenantTx is returned for a bypassed statement inside a
// transaction that began on the app pool: a transaction can't change pools.
var errBypassInTenantTx = errors.New("entstore: a tenant-scope bypass inside a transaction that began without one")

// setTenant sets app.tenant_id for the current transaction. ” clears it.
const setTenant = `SELECT set_config('app.tenant_id', $1, true)`

// rawRunner runs raw SQL through the scope-aware path.
type rawRunner interface {
	Exec(ctx context.Context, query string, args, v any) error
	Query(ctx context.Context, query string, args, v any) error
}

// rlsDriver is the dialect.Driver for a Store with RLS.
type rlsDriver struct {
	appDB  *sql.DB
	app    *entsql.Driver
	system *entsql.Driver
}

var _ dialect.Driver = (*rlsDriver)(nil)

func newRLSDriver(app, system *sql.DB) *rlsDriver {
	return &rlsDriver{appDB: app, app: entsql.OpenDB(dialect.Postgres, app), system: entsql.OpenDB(dialect.Postgres, system)}
}

// scopeOf returns the tenant to set ("" for none) and whether ctx bypasses.
func scopeOf(ctx context.Context) (tenant string, bypass bool) {
	if _, ok := tenantscope.Bypassed(ctx); ok {
		return "", true
	}
	if tid, ok := tenantscope.From(ctx); ok {
		return tid.String(), false
	}
	return "", false
}

func (d *rlsDriver) Dialect() string { return dialect.Postgres }

// Close does nothing: the caller owns the pools.
func (d *rlsDriver) Close() error { return nil }

func (d *rlsDriver) Exec(ctx context.Context, query string, args, v any) error {
	tenant, bypass := scopeOf(ctx)
	switch {
	case bypass:
		return d.system.Exec(ctx, query, args, v)
	case tenant == "":
		return d.app.Exec(ctx, query, args, v)
	}
	conn, err := d.begin(ctx, tenant)
	if err != nil {
		return err
	}
	if err := (entsql.Conn{ExecQuerier: conn}).Exec(ctx, query, args, v); err != nil {
		_ = finish(ctx, conn, false)
		return err
	}
	return finish(ctx, conn, true)
}

func (d *rlsDriver) Query(ctx context.Context, query string, args, v any) error {
	tenant, bypass := scopeOf(ctx)
	switch {
	case bypass:
		return d.system.Query(ctx, query, args, v)
	case tenant == "":
		return d.app.Query(ctx, query, args, v)
	}
	rows, ok := v.(*entsql.Rows)
	if !ok {
		return fmt.Errorf("entstore: query destination %T is not *sql.Rows", v)
	}
	conn, err := d.begin(ctx, tenant)
	if err != nil {
		return err
	}
	if err := (entsql.Conn{ExecQuerier: conn}).Query(ctx, query, args, rows); err != nil {
		_ = finish(ctx, conn, false)
		return err
	}
	// The rows outlive this call: the transaction ends when they are closed.
	rows.ColumnScanner = &txRows{ColumnScanner: rows.ColumnScanner, done: func(ok bool) error { return finish(ctx, conn, ok) }}
	return nil
}

// begin takes an app connection and opens a transaction scoped to tenant, in
// one round trip: BEGIN and set_config go as one simple-protocol batch. The
// tenant is inlined, so it is re-parsed here and only a canonical UUID is
// ever written into the SQL.
func (d *rlsDriver) begin(ctx context.Context, tenant string) (*sql.Conn, error) {
	id, err := uuid.Parse(tenant)
	if err != nil {
		return nil, fmt.Errorf("entstore: tenant scope %q: %w", tenant, err)
	}
	conn, err := d.appDB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	//nolint:gosec // G202: id is a re-parsed uuid.UUID, formatted by uuid; no caller text reaches the SQL.
	if _, err := conn.ExecContext(ctx, "BEGIN; SELECT set_config('app.tenant_id', '"+id.String()+"', true)"); err != nil {
		_ = finish(ctx, conn, false)
		return nil, err
	}
	return conn, nil
}

// finish commits (ok) or rolls back the statement's transaction and returns
// the connection to the pool. If neither succeeds the connection is still
// inside a transaction, so it is discarded rather than reused.
func finish(ctx context.Context, conn *sql.Conn, ok bool) error {
	stmt := "ROLLBACK"
	if ok {
		stmt = "COMMIT"
	}
	_, err := conn.ExecContext(context.WithoutCancel(ctx), stmt)
	if err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
	_ = conn.Close()
	if ok {
		return err
	}
	return nil
}

// txRows ends its statement's transaction when closed.
type txRows struct {
	entsql.ColumnScanner
	once sync.Once
	done func(ok bool) error
	err  error
}

func (r *txRows) Close() error {
	r.once.Do(func() {
		cerr := r.ColumnScanner.Close()
		ok := cerr == nil && r.Err() == nil
		r.err = errors.Join(cerr, r.done(ok))
	})
	return r.err
}

// Tx begins a transaction on the pool ctx selects. In an app transaction,
// app.tenant_id follows each statement's scope.
func (d *rlsDriver) Tx(ctx context.Context) (dialect.Tx, error) {
	return d.BeginTx(ctx, nil)
}

// BeginTx is Tx with options.
func (d *rlsDriver) BeginTx(ctx context.Context, opts *sql.TxOptions) (dialect.Tx, error) {
	_, bypass := scopeOf(ctx)
	if bypass {
		return d.system.BeginTx(ctx, opts)
	}
	tx, err := d.app.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &rlsTx{Tx: tx}, nil
}

// rlsTx is an app-pool transaction that keeps app.tenant_id equal to each
// statement's scope (cleared for unscoped statements, so a raw query can't
// inherit an earlier statement's tenant).
type rlsTx struct {
	dialect.Tx
	current string
}

func (t *rlsTx) scope(ctx context.Context) error {
	tenant, bypass := scopeOf(ctx)
	if bypass {
		return errBypassInTenantTx
	}
	if tenant == t.current {
		return nil
	}
	if err := t.Tx.Exec(ctx, setTenant, []any{tenant}, nil); err != nil {
		return fmt.Errorf("set tenant scope: %w", err)
	}
	t.current = tenant
	return nil
}

func (t *rlsTx) Exec(ctx context.Context, query string, args, v any) error {
	if err := t.scope(ctx); err != nil {
		return err
	}
	return t.Tx.Exec(ctx, query, args, v)
}

func (t *rlsTx) Query(ctx context.Context, query string, args, v any) error {
	if err := t.scope(ctx); err != nil {
		return err
	}
	return t.Tx.Query(ctx, query, args, v)
}

// txDriver presents a transaction as a driver, so a Store inside WithTx can
// be built with ent.NewClient. Nested transactions join it.
type txDriver struct{ tx dialect.Tx }

func (t txDriver) Exec(ctx context.Context, query string, args, v any) error {
	return t.tx.Exec(ctx, query, args, v)
}

func (t txDriver) Query(ctx context.Context, query string, args, v any) error {
	return t.tx.Query(ctx, query, args, v)
}

func (t txDriver) Dialect() string { return dialect.Postgres }

func (t txDriver) Close() error { return nil }

// Tx joins the transaction (a nested ent transaction commits nothing).
func (t txDriver) Tx(context.Context) (dialect.Tx, error) { return dialect.NopTx(t), nil }
