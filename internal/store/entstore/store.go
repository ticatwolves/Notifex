// Package entstore implements store.Store on ent + PostgreSQL.
package entstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ticatwolves/notifex/ent"
	_ "github.com/ticatwolves/notifex/ent/runtime" // registers schema hooks, interceptors and defaults
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/tenantscope"
)

// Store implements store.Store.
type Store struct {
	client *ent.Client
	raw    rawRunner
	drv    dialect.Driver
	inTx   bool
}

var _ store.Store = (*Store)(nil)

// New wraps open *sql.DB pools (pgx). The caller owns their lifecycle.
//
// With db alone (the table owner, as locally) there is one pool and no
// row-level security. With a system pool too, db must be a notifex_app login
// and RLS is on (ADR-019 §5): scoped statements set app.tenant_id, and only
// tenantscope.Bypass paths use system.
func New(db *sql.DB, system ...*sql.DB) *Store {
	var drv dialect.Driver = entsql.OpenDB(dialect.Postgres, db)
	if len(system) > 0 && system[0] != nil {
		drv = newRLSDriver(db, system[0])
	}
	return &Store{client: ent.NewClient(ent.Driver(drv)), raw: drv, drv: drv}
}

// cli is the client sub-stores use.
func (s *Store) cli() client { return client{Client: s.client, raw: s.raw} }

// client is the ent client whose raw-SQL methods go through the same
// scope-aware path as ent's own queries (ExecContext and QueryContext on
// *ent.Client would bypass it).
type client struct {
	*ent.Client
	raw rawRunner
}

// ExecContext runs a raw statement.
func (c client) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	var res sql.Result
	if err := c.raw.Exec(ctx, query, args, &res); err != nil {
		return nil, err
	}
	return res, nil
}

// QueryContext runs a raw query. Close the rows: with RLS, closing them ends
// the statement's transaction.
func (c client) QueryContext(ctx context.Context, query string, args ...any) (*entsql.Rows, error) {
	rows := &entsql.Rows{}
	if err := c.raw.Query(ctx, query, args, rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// Tenants implements store.Store.
func (s *Store) Tenants() store.TenantStore { return tenants{s.cli()} }

// Users implements store.Store.
func (s *Store) Users() store.UserStore { return users{s.cli()} }

// Memberships implements store.Store.
func (s *Store) Memberships() store.MembershipStore { return memberships{s.cli()} }

// Applications implements store.Store.
func (s *Store) Applications() store.ApplicationStore { return applications{s.cli()} }

// Environments implements store.Store.
func (s *Store) Environments() store.EnvironmentStore { return environments{s.cli()} }

// APIKeys implements store.Store.
func (s *Store) APIKeys() store.APIKeyStore { return apiKeys{s.cli()} }

// Audit implements store.Store.
func (s *Store) Audit() store.AuditStore { return audit{s.cli()} }

// Sessions implements store.Store.
func (s *Store) Sessions() store.SessionStore { return sessions{s.cli()} }

// EmailTokens implements store.Store.
func (s *Store) EmailTokens() store.EmailTokenStore { return emailTokens{s.cli()} }

// Throttle implements store.Store.
func (s *Store) Throttle() store.ThrottleStore { return throttle{s.cli()} }

// Identities implements store.Store.
func (s *Store) Identities() store.IdentityStore { return identities{s.cli()} }

// Operators implements store.Store.
func (s *Store) Operators() store.OperatorStore { return operators{s.cli()} }

// Brands implements store.Store.
func (s *Store) Brands() store.SettingsStore { return brands{s.cli()} }

// Policies implements store.Store.
func (s *Store) Policies() store.SettingsStore { return policies{s.cli()} }

// Workflows implements store.Store.
func (s *Store) Workflows() store.WorkflowStore { return workflows{s.cli()} }

// Actions implements store.Store.
func (s *Store) Actions() store.ActionStore { return actions{s.cli()} }

// Templates implements store.Store.
func (s *Store) Templates() store.TemplateStore { return templates{s.cli()} }

// Credentials implements store.Store.
func (s *Store) Credentials() store.CredentialStore { return credentials{s.cli()} }

// Snapshots implements store.Store.
func (s *Store) Snapshots() store.SnapshotStore { return snapshots{s.cli()} }

// Runs implements store.Store.
func (s *Store) Runs() store.RunStore { return runs{s.cli()} }

// Notifications implements store.Store.
func (s *Store) Notifications() store.NotificationStore { return notifications{s.cli()} }

// Events implements store.Store.
func (s *Store) Events() store.EventStore { return events{s.cli()} }

// Outbox implements store.Store.
func (s *Store) Outbox() store.OutboxStore { return outbox{s.cli()} }

// Scheduled implements store.Store.
func (s *Store) Scheduled() store.ScheduledStore { return scheduled{s.cli()} }

// Idempotency implements store.Store.
func (s *Store) Idempotency() store.IdempotencyStore { return idempotency{s.cli()} }

// SMSLimits implements store.Store.
func (s *Store) SMSLimits() store.SMSLimitStore { return smsLimits{s.cli()} }

// Usage implements store.Store.
func (s *Store) Usage() store.UsageStore { return usage{s.cli()} }

// VendorEvents implements store.Store.
func (s *Store) VendorEvents() store.VendorEventStore { return vendorEvents{s.cli()} }

// Reputation implements store.Store.
func (s *Store) Reputation() store.ReputationStore { return reputation{s.cli()} }

// Retention implements store.Store.
func (s *Store) Retention() store.RetentionStore { return retention{s.cli()} }

// RunJobs implements store.Store.
func (s *Store) RunJobs() store.RunJobStore { return runJobs{s.cli()} }

// Leases implements store.Store.
func (s *Store) Leases() store.LeaseStore { return leases{s.cli()} }

// OperatorSessions implements store.Store.
func (s *Store) OperatorSessions() store.OperatorSessionStore { return operatorSessions{s.cli()} }

// Invitations implements store.Store.
func (s *Store) Invitations() store.InvitationStore { return invitations{s.cli()} }

// OAuthStates implements store.Store.
func (s *Store) OAuthStates() store.OAuthStateStore { return oauthStates{s.cli()} }

// WithTx implements store.Store. Nested calls join the outer transaction.
// The transaction begins on the pool ctx selects (a bypassed ctx: the system
// pool).
func (s *Store) WithTx(ctx context.Context, fn func(ctx context.Context, tx store.Store) error) (err error) {
	if s.inTx {
		return fn(ctx, s)
	}
	tx, err := s.drv.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	td := txDriver{tx: tx}
	if err := fn(ctx, &Store{client: ent.NewClient(ent.Driver(td)), raw: tx, drv: td, inTx: true}); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return errors.Join(err, fmt.Errorf("rollback: %w", rbErr))
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", mapErr(err, opWrite))
	}
	return nil
}

// scoped returns ctx carrying the tenant scope enforced by the ent hooks.
func scoped(ctx context.Context, tid store.TenantID) context.Context {
	return tenantscope.With(ctx, tid.UUID())
}

type op int

const (
	opRead op = iota
	opCreate
	opWrite
	opDelete
)

// Postgres SQLSTATE codes we translate.
const (
	pgUniqueViolation     = "23505"
	pgForeignKeyViolation = "23503"
	pgRestrictViolation   = "23001" // ON DELETE RESTRICT
	pgCheckViolation      = "23514"
	pgNotNullViolation    = "23502"
)

// mapErr translates ent/pg errors into store sentinels, keeping the original
// for diagnostics. pgconn.PgError.Error() omits DETAIL, so key values (which
// may be PII such as emails) never end up in error strings.
func mapErr(err error, o op) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, tenantscope.ErrMissing) {
		return err
	}
	if ent.IsNotFound(err) {
		return fmt.Errorf("%w: %w", store.ErrNotFound, err)
	}
	if ent.IsValidationError(err) {
		return fmt.Errorf("%w: %w", store.ErrInvalid, err)
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case pgUniqueViolation:
			return fmt.Errorf("%w: %w", store.ErrConflict, err)
		case pgRestrictViolation:
			return fmt.Errorf("%w: still referenced: %w", store.ErrConflict, err)
		case pgForeignKeyViolation:
			if o == opDelete {
				return fmt.Errorf("%w: still referenced: %w", store.ErrConflict, err)
			}
			// Referenced parent is missing in this tenant: report not found so
			// another tenant's ids are indistinguishable from unknown ids.
			return fmt.Errorf("%w: %w", store.ErrNotFound, err)
		case pgCheckViolation, pgNotNullViolation:
			return fmt.Errorf("%w: %w", store.ErrInvalid, err)
		}
	}
	return err
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{store.ErrInvalid}, args...)...)
}

// slugRE matches DNS-label-style slugs used for tenant slugs and app keys.
var slugRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// Rollups implements store.Store.
func (s *Store) Rollups() store.RollupStore { return rollups{s.cli()} }
