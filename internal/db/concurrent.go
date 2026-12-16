package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/golang-migrate/migrate/v4/source"
)

// NoTransactionMarker is the first line of a migration file that cmd/migrate
// runs outside a transaction (ADR-019 slice 7, threat model R18). Such a
// file holds exactly one statement: CREATE [UNIQUE] INDEX CONCURRENTLY IF NOT
// EXISTS, or DROP INDEX CONCURRENTLY IF EXISTS. Every other migration file is
// one implicit transaction, where CONCURRENTLY can't run.
const NoTransactionMarker = "-- notifex:no-transaction"

// ErrBadMigration is a migration file the runner refuses before applying
// anything.
var ErrBadMigration = errors.New("malformed migration")

var (
	concurrentCreate = regexp.MustCompile(`(?is)^CREATE\s+(?:UNIQUE\s+)?INDEX\s+CONCURRENTLY\s+IF\s+NOT\s+EXISTS\s+([a-z_][a-z0-9_]*)\s+ON\s+([a-z_][a-z0-9_]*(?:\.[a-z_][a-z0-9_]*)?)[\s(]`)
	concurrentDrop   = regexp.MustCompile(`(?is)^DROP\s+INDEX\s+CONCURRENTLY\s+IF\s+EXISTS\s+([a-z_][a-z0-9_]*)$`)
	mentionsOnly     = regexp.MustCompile(`(?is)\sON\s+ONLY\s`)
	mentionsConc     = regexp.MustCompile(`(?i)\bCONCURRENTLY\b`)
)

// concurrentStmt is a parsed no-transaction migration.
type concurrentStmt struct {
	create bool
	index  string
	table  string // create only
	sql    string
}

// parseNoTransaction reports whether body is a no-transaction migration and,
// if so, parses its single statement.
func parseNoTransaction(body string) (concurrentStmt, bool, error) {
	trimmed := strings.TrimLeft(body, " \t\r\n")
	first, _, _ := strings.Cut(trimmed, "\n")
	if strings.TrimSpace(first) != NoTransactionMarker {
		if mentionsConc.MatchString(stripLineComments(body)) {
			return concurrentStmt{}, false, fmt.Errorf("%w: CONCURRENTLY needs the %q marker (a transactional file can't run it)", ErrBadMigration, NoTransactionMarker)
		}
		return concurrentStmt{}, false, nil
	}
	code := stripLineComments(body)
	if strings.Contains(code, "/*") {
		return concurrentStmt{}, true, fmt.Errorf("%w: no block comments in a no-transaction file", ErrBadMigration)
	}
	stmt := strings.TrimSpace(code)
	stmt = strings.TrimSpace(strings.TrimSuffix(stmt, ";"))
	if strings.Contains(stmt, ";") {
		return concurrentStmt{}, true, fmt.Errorf("%w: a no-transaction file holds exactly one statement", ErrBadMigration)
	}
	if m := concurrentCreate.FindStringSubmatch(stmt); m != nil {
		if mentionsOnly.MatchString(stmt) {
			return concurrentStmt{}, true, fmt.Errorf("%w: ON ONLY builds a partitioned parent's index, which can't be concurrent", ErrBadMigration)
		}
		return concurrentStmt{create: true, index: strings.ToLower(m[1]), table: strings.ToLower(m[2]), sql: stmt}, true, nil
	}
	if m := concurrentDrop.FindStringSubmatch(stmt); m != nil {
		return concurrentStmt{index: strings.ToLower(m[1]), sql: stmt}, true, nil
	}
	return concurrentStmt{}, true, fmt.Errorf("%w: a no-transaction file may only CREATE INDEX CONCURRENTLY IF NOT EXISTS or DROP INDEX CONCURRENTLY IF EXISTS (unqualified, unquoted index name)", ErrBadMigration)
}

func stripLineComments(s string) string {
	var b strings.Builder
	for line := range strings.Lines(s) {
		code, _, _ := strings.Cut(line, "--")
		b.WriteString(code)
		if !strings.HasSuffix(code, "\n") && strings.HasSuffix(line, "\n") {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// plan lists src's up migrations in order, with the parsed statement of each
// no-transaction file. It checks every file, down files included, before
// anything is applied.
func plan(src fs.FS) ([]uint, map[uint]concurrentStmt, error) {
	names, err := fs.Glob(src, "*.sql")
	if err != nil {
		return nil, nil, fmt.Errorf("list migrations: %w", err)
	}
	var versions []uint
	noTx := map[uint]concurrentStmt{}
	for _, name := range names {
		mig, err := source.Parse(name)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %s: %w", ErrBadMigration, name, err)
		}
		body, err := fs.ReadFile(src, name)
		if err != nil {
			return nil, nil, fmt.Errorf("read %s: %w", name, err)
		}
		st, isNoTx, err := parseNoTransaction(string(body))
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		if mig.Direction != source.Up {
			continue
		}
		versions = append(versions, mig.Version)
		if isNoTx {
			noTx[mig.Version] = st
		}
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i] < versions[j] })
	return versions, noTx, nil
}

// CheckMigrations runs the runner's file checks on src without a database
// (tests and migrate-lint).
func CheckMigrations(src fs.FS) error {
	_, _, err := plan(src)
	return err
}

// lockKey is the advisory lock every notifex migrator for table holds for
// its whole run, so no-transaction steps (run outside golang-migrate's own
// lock) never race another migrator.
func lockKey(table string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("notifex-migrate:" + table))
	return int64(h.Sum64()) //nolint:gosec // a lock id: wrapping is fine
}

// takeMigrationLock waits for the migrators' lock by polling. A blocking
// pg_advisory_lock would sit in a statement holding a snapshot, and
// CREATE INDEX CONCURRENTLY run by the holder waits for every older snapshot
// to finish: the two would deadlock.
func takeMigrationLock(ctx context.Context, conn *sql.Conn, key int64) error {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		var got bool
		if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&got); err != nil {
			return fmt.Errorf("take migration lock: %w", err)
		}
		if got {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("take migration lock: %w", ctx.Err())
		case <-t.C:
		}
	}
}

// runConcurrent applies one no-transaction statement on conn, a session
// outside any transaction. It is safe to repeat: an INVALID index left by an
// earlier failed build is dropped first, and IF [NOT] EXISTS covers the rest.
func runConcurrent(ctx context.Context, conn *sql.Conn, st concurrentStmt, opts MigrateOptions, log *slog.Logger) error {
	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`SET lock_timeout = %d; SET statement_timeout = %d`,
		opts.ConcurrentLockTimeout.Milliseconds(), opts.ConcurrentStatementTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("set timeouts: %w", err)
	}
	if st.create {
		var kind string
		err := conn.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = to_regclass($1)`, st.table).Scan(&kind)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("index %s: table %s does not exist", st.index, st.table)
		case err != nil:
			return fmt.Errorf("index %s: inspect %s: %w", st.index, st.table, err)
		case kind == "p":
			return fmt.Errorf("%w: index %s: %s is partitioned; build the index on each partition concurrently, then create it ON ONLY the parent and attach them", ErrBadMigration, st.index, st.table)
		}
		var valid bool
		err = conn.QueryRowContext(ctx, `SELECT i.indisvalid FROM pg_index i WHERE i.indexrelid = to_regclass($1)`, st.index).Scan(&valid)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return fmt.Errorf("index %s: inspect: %w", st.index, err)
		case !valid:
			log.WarnContext(ctx, "dropping an invalid index left by an earlier failed build", slog.String("index", st.index))
			if _, err := conn.ExecContext(ctx, `DROP INDEX CONCURRENTLY IF EXISTS `+ident(st.index)); err != nil {
				return fmt.Errorf("index %s: drop invalid: %w", st.index, err)
			}
		}
	}
	start := time.Now()
	if _, err := conn.ExecContext(ctx, st.sql); err != nil {
		return fmt.Errorf("index %s: %w", st.index, err)
	}
	log.InfoContext(ctx, "concurrent index statement applied", slog.String("index", st.index), slog.Bool("create", st.create), slog.Duration("took", time.Since(start)))
	return nil
}
