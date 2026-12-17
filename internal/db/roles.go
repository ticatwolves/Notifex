package db

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
)

// Database roles for deployed environments (ADR-019 slice 5). The migrate
// task connects as the RDS master user and:
//
//  1. ensures the NOLOGIN groups: notifex_owner (owns the schema),
//     notifex_app and notifex_system (row-level security, slice 4), with
//     itself able to SET ROLE notifex_owner;
//  2. applies migrations as notifex_owner, so every object it creates is
//     owned by that role, not by the master user;
//  3. ensures the service logins and their passwords (from Secrets Manager,
//     injected into the task), each a member of exactly one group.
//
// Locally none of this runs: compose and tests use the database owner.

// Group roles.
const (
	OwnerRole  = "notifex_owner"
	AppRole    = "notifex_app"
	SystemRole = "notifex_system"
)

// Login is a service login and the group it belongs to.
type Login struct {
	Name     string
	Group    string
	Password string
}

// Logins returns the service logins for the given passwords, in a fixed
// order: the api/dispatcher/operator app and system logins, and the
// scheduler's owner login (partition DDL).
func Logins(app, system, scheduler string) []Login {
	return []Login{
		{Name: "notifex_app_login", Group: AppRole, Password: app},
		{Name: "notifex_system_login", Group: SystemRole, Password: system},
		{Name: "notifex_scheduler_login", Group: OwnerRole, Password: scheduler},
	}
}

// minPasswordLen rejects a mis-wired secret (empty, a placeholder) before it
// becomes a login password.
const minPasswordLen = 32

// EnsureGroups creates the group roles if missing and lets the connected
// role (the RDS master) act as the owner. The master needs CREATEROLE, as
// RDS grants it; it gets ADMIN on the roles it creates, which later grants
// need. The schema's CREATE privilege goes to the owner.
func EnsureGroups(ctx context.Context, conn *sql.DB) error {
	for _, r := range []string{OwnerRole, AppRole, SystemRole} {
		if err := createRoleIfMissing(ctx, conn, r, "NOLOGIN"); err != nil {
			return err
		}
	}
	stmts := []string{
		// SET lets the master run migrations as the owner; INHERIT is not
		// needed for that and is left off, so the master's own queries don't
		// silently gain the owner's privileges.
		fmt.Sprintf(`GRANT %s TO CURRENT_USER WITH INHERIT FALSE, SET TRUE`, ident(OwnerRole)),
		fmt.Sprintf(`GRANT USAGE, CREATE ON SCHEMA public TO %s`, ident(OwnerRole)),
	}
	for _, s := range stmts {
		if _, err := conn.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("ensure groups: %w", err)
		}
	}
	return nil
}

// EnsureLogins creates each login or resets its password, and makes it a
// member of its group only. Passwords are sent as SCRAM-SHA-256 verifiers
// computed here, so the plaintext never reaches the server, its logs or
// pg_stat_statements (DDL can't take bind parameters).
func EnsureLogins(ctx context.Context, conn *sql.DB, logins []Login, log *slog.Logger) error {
	// Every password is checked before any login changes, so a mis-wired
	// secret can't leave some logins rotated and others not.
	if err := checkPasswords(logins); err != nil {
		return err
	}
	groups := []string{OwnerRole, AppRole, SystemRole}
	for _, l := range logins {
		verifier, err := scramVerifier(l.Password)
		if err != nil {
			return fmt.Errorf("login %s: %w", l.Name, err)
		}
		if err := createRoleIfMissing(ctx, conn, l.Name, "LOGIN"); err != nil {
			return err
		}
		stmts := []string{
			// INHERIT: the logins act through their group's grants and
			// policies. SUPERUSER, REPLICATION and BYPASSRLS can't be changed
			// by a CREATEROLE master (PG16+), even to off; a created role
			// starts without them and the services refuse BYPASSRLS logins
			// at startup (app.OpenStore).
			fmt.Sprintf(`ALTER ROLE %s LOGIN INHERIT NOCREATEDB NOCREATEROLE PASSWORD %s`, ident(l.Name), literal(verifier)),
			fmt.Sprintf(`GRANT %s TO %s WITH INHERIT TRUE`, ident(l.Group), ident(l.Name)),
		}
		if l.Group == OwnerRole {
			// Objects it creates (daily partitions) are owned by the owner
			// role, like everything migrate creates.
			stmts = append(stmts, fmt.Sprintf(`ALTER ROLE %s SET role = %s`, ident(l.Name), literal(OwnerRole)))
		}
		for _, g := range groups {
			if g != l.Group {
				stmts = append(stmts, fmt.Sprintf(`REVOKE %s FROM %s`, ident(g), ident(l.Name)))
			}
		}
		for _, s := range stmts {
			if _, err := conn.ExecContext(ctx, s); err != nil {
				return fmt.Errorf("login %s: %w", l.Name, err)
			}
		}
		// A REVOKE only removes grants this role made; one made by anyone
		// else stays. Check the result rather than trust the statements.
		var others string
		if err := conn.QueryRowContext(ctx, `
			SELECT coalesce(string_agg(g.rolname, ',' ORDER BY g.rolname), '')
			FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid
			WHERE m.member = (SELECT oid FROM pg_roles WHERE rolname = $1) AND g.rolname <> $2`,
			l.Name, l.Group).Scan(&others); err != nil {
			return fmt.Errorf("login %s: check memberships: %w", l.Name, err)
		}
		if others != "" {
			return fmt.Errorf("login %s: also a member of %s, granted by another role; revoke it by hand", l.Name, others)
		}
		log.InfoContext(ctx, "database login ensured", slog.String("login", l.Name), slog.String("group", l.Group))
	}
	return nil
}

// MigrateWithRoles is `migrate up` for deployed environments: groups,
// migrations as the owner, then logins. Every step is idempotent, so a
// failed run is retried by running it again.
func MigrateWithRoles(ctx context.Context, databaseURL string, logins []Login, log *slog.Logger) (uint, error) {
	if err := checkPasswords(logins); err != nil {
		return 0, err
	}
	conn, err := Open(ctx, databaseURL, PoolConfig{MaxOpen: 1})
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	if err := EnsureGroups(ctx, conn); err != nil {
		return 0, err
	}
	ownerURL, err := OwnerURL(databaseURL)
	if err != nil {
		return 0, err
	}
	v, err := MigrateUp(ctx, ownerURL, log)
	if err != nil {
		return 0, err
	}
	if err := EnsureLogins(ctx, conn, logins, log); err != nil {
		return 0, err
	}
	return v, nil
}

func checkPasswords(logins []Login) error {
	for _, l := range logins {
		if len(l.Password) < minPasswordLen {
			return fmt.Errorf("login %s: password must be at least %d characters", l.Name, minPasswordLen)
		}
	}
	return nil
}

// OwnerURL returns databaseURL with the session running as the owner role,
// so migrations create objects owned by it.
func OwnerURL(databaseURL string) (string, error) {
	return withParam(databaseURL, "role", OwnerRole)
}

func createRoleIfMissing(ctx context.Context, conn *sql.DB, name, attrs string) error {
	var exists bool
	if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, name).Scan(&exists); err != nil {
		return fmt.Errorf("role %s: %w", name, err)
	}
	if exists {
		return nil
	}
	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`CREATE ROLE %s %s`, ident(name), attrs)); err != nil {
		return fmt.Errorf("create role %s: %w", name, err)
	}
	return nil
}

// ident quotes a Postgres identifier. Role names here are constants.
func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// literal quotes a Postgres string literal (standard_conforming_strings).
func literal(s string) string { return `'` + strings.ReplaceAll(s, `'`, `''`) + `'` }

// scramIterations matches Postgres's default scram_iterations.
const scramIterations = 4096

// scramVerifier returns the SCRAM-SHA-256 verifier Postgres stores for a
// password (RFC 5802/7677, as pg's scram_build_secret).
func scramVerifier(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("salt: %w", err)
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, scramIterations, sha256.Size)
	if err != nil {
		return "", fmt.Errorf("pbkdf2: %w", err)
	}
	clientKey := hmacSHA256(salted, "Client Key")
	stored := sha256.Sum256(clientKey)
	serverKey := hmacSHA256(salted, "Server Key")
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", scramIterations, b64(salt), b64(stored[:]), b64(serverKey)), nil
}

func hmacSHA256(key []byte, msg string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(msg))
	return m.Sum(nil)
}

// withParam sets a query parameter on a postgres:// URL; pgx sends unknown
// parameters to the server as session settings at startup.
func withParam(databaseURL, key, value string) (string, error) {
	u, err := url.Parse(databaseURL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", errors.New("DATABASE_URL must be a postgres:// URL")
	}
	q := u.Query()
	q.Set(key, value)
	u.RawQuery = q.Encode()
	return u.String(), nil
}
