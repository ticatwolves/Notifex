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
	inTx   bool
}

var _ store.Store = (*Store)(nil)

// New wraps an open *sql.DB (pgx). The caller owns db's lifecycle.
func New(db *sql.DB) *Store {
	return &Store{client: ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))}
}

// Tenants implements store.Store.
func (s *Store) Tenants() store.TenantStore { return tenants{s.client} }

// Users implements store.Store.
func (s *Store) Users() store.UserStore { return users{s.client} }

// Memberships implements store.Store.
func (s *Store) Memberships() store.MembershipStore { return memberships{s.client} }

// Applications implements store.Store.
func (s *Store) Applications() store.ApplicationStore { return applications{s.client} }

// Environments implements store.Store.
func (s *Store) Environments() store.EnvironmentStore { return environments{s.client} }

// APIKeys implements store.Store.
func (s *Store) APIKeys() store.APIKeyStore { return apiKeys{s.client} }

// Audit implements store.Store.
func (s *Store) Audit() store.AuditStore { return audit{s.client} }

// Sessions implements store.Store.
func (s *Store) Sessions() store.SessionStore { return sessions{s.client} }

// EmailTokens implements store.Store.
func (s *Store) EmailTokens() store.EmailTokenStore { return emailTokens{s.client} }

// Throttle implements store.Store.
func (s *Store) Throttle() store.ThrottleStore { return throttle{s.client} }

// Identities implements store.Store.
func (s *Store) Identities() store.IdentityStore { return identities{s.client} }

// Operators implements store.Store.
func (s *Store) Operators() store.OperatorStore { return operators{s.client} }

// Brands implements store.Store.
func (s *Store) Brands() store.SettingsStore { return brands{s.client} }

// Policies implements store.Store.
func (s *Store) Policies() store.SettingsStore { return policies{s.client} }

// Workflows implements store.Store.
func (s *Store) Workflows() store.WorkflowStore { return workflows{s.client} }

// Actions implements store.Store.
func (s *Store) Actions() store.ActionStore { return actions{s.client} }

// Templates implements store.Store.
func (s *Store) Templates() store.TemplateStore { return templates{s.client} }

// Credentials implements store.Store.
func (s *Store) Credentials() store.CredentialStore { return credentials{s.client} }

// Snapshots implements store.Store.
func (s *Store) Snapshots() store.SnapshotStore { return snapshots{s.client} }

// Runs implements store.Store.
func (s *Store) Runs() store.RunStore { return runs{s.client} }

// Notifications implements store.Store.
func (s *Store) Notifications() store.NotificationStore { return notifications{s.client} }

// Events implements store.Store.
func (s *Store) Events() store.EventStore { return events{s.client} }

// Outbox implements store.Store.
func (s *Store) Outbox() store.OutboxStore { return outbox{s.client} }

// Scheduled implements store.Store.
func (s *Store) Scheduled() store.ScheduledStore { return scheduled{s.client} }

// Idempotency implements store.Store.
func (s *Store) Idempotency() store.IdempotencyStore { return idempotency{s.client} }

// SMSLimits implements store.Store.
func (s *Store) SMSLimits() store.SMSLimitStore { return smsLimits{s.client} }

// Usage implements store.Store.
func (s *Store) Usage() store.UsageStore { return usage{s.client} }

// VendorEvents implements store.Store.
func (s *Store) VendorEvents() store.VendorEventStore { return vendorEvents{s.client} }

// Reputation implements store.Store.
func (s *Store) Reputation() store.ReputationStore { return reputation{s.client} }

// Retention implements store.Store.
func (s *Store) Retention() store.RetentionStore { return retention{s.client} }

// RunJobs implements store.Store.
func (s *Store) RunJobs() store.RunJobStore { return runJobs{s.client} }

// Leases implements store.Store.
func (s *Store) Leases() store.LeaseStore { return leases{s.client} }

// OperatorSessions implements store.Store.
func (s *Store) OperatorSessions() store.OperatorSessionStore { return operatorSessions{s.client} }

// Invitations implements store.Store.
func (s *Store) Invitations() store.InvitationStore { return invitations{s.client} }

// OAuthStates implements store.Store.
func (s *Store) OAuthStates() store.OAuthStateStore { return oauthStates{s.client} }

// WithTx implements store.Store. Nested calls join the outer transaction.
func (s *Store) WithTx(ctx context.Context, fn func(ctx context.Context, tx store.Store) error) (err error) {
	if s.inTx {
		return fn(ctx, s)
	}
	tx, err := s.client.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err := fn(ctx, &Store{client: tx.Client(), inTx: true}); err != nil {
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
func (s *Store) Rollups() store.RollupStore { return rollups{s.client} }
