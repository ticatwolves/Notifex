package db_test

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/db"
	"github.com/ticatwolves/notifex/internal/store/storetest"
	"github.com/ticatwolves/notifex/migrations"
)

// TestShippedMigrationsAreWellFormed: every file in migrations/ passes the
// runner's checks (a CONCURRENTLY statement only in a well-formed
// no-transaction file), so a bad one fails CI, not a deploy.
func TestShippedMigrationsAreWellFormed(t *testing.T) {
	t.Parallel()
	require.NoError(t, db.CheckMigrations(migrations.FS))
}

type concFixture struct {
	sqlDB *sql.DB
	url   string
	sfx   string
}

func newConcFixture(t *testing.T) concFixture {
	t.Helper()
	f := concFixture{sqlDB: storetest.DB(t), url: storetest.URL(t), sfx: strings.ReplaceAll(uuid.NewString()[:8], "-", "")}
	t.Cleanup(func() {
		_, _ = f.sqlDB.Exec(`DROP TABLE IF EXISTS ` + f.n("t") + `, ` + f.n("p") + `, ` + f.n("mig") + ` CASCADE`)
	})
	return f
}

func (f concFixture) n(s string) string { return s + "_" + f.sfx }

func (f concFixture) migrate(ctx context.Context, src fstest.MapFS, opts db.MigrateOptions) (uint, error) {
	return db.MigrateUpWith(ctx, f.url, src, f.n("mig"), opts, quiet)
}

func (f concFixture) version(t *testing.T) (uint, bool) {
	t.Helper()
	var v int64
	var dirty bool
	require.NoError(t, f.sqlDB.QueryRow(`SELECT version, dirty FROM `+f.n("mig")).Scan(&v, &dirty))
	return uint(v), dirty
}

// indexState: exists, valid.
func (f concFixture) indexState(t *testing.T, name string) (bool, bool) {
	t.Helper()
	var valid sql.NullBool
	err := f.sqlDB.QueryRow(`SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass($1)`, f.n(name)).Scan(&valid)
	if err == sql.ErrNoRows {
		return false, false
	}
	require.NoError(t, err)
	return true, valid.Bool
}

func noTxFile(stmt string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(db.NoTransactionMarker + "\n-- test\n" + stmt + "\n")}
}

func TestConcurrentIndexMigrations(t *testing.T) {
	ctx := context.Background()

	t.Run("mixed files apply in order; the concurrent one outside a transaction", func(t *testing.T) {
		f := newConcFixture(t)
		src := fstest.MapFS{
			"1_t.up.sql":   {Data: []byte(`CREATE TABLE ` + f.n("t") + ` (id int, x int);`)},
			"2_idx.up.sql": noTxFile(`CREATE INDEX CONCURRENTLY IF NOT EXISTS ` + f.n("idx") + ` ON ` + f.n("t") + ` (x);`),
			"3_col.up.sql": {Data: []byte(`ALTER TABLE ` + f.n("t") + ` ADD COLUMN y int;`)},
		}
		v, err := f.migrate(ctx, src, db.DefaultMigrateOptions)
		require.NoError(t, err, "inside a transaction this fails: CREATE INDEX CONCURRENTLY cannot run inside a transaction block")
		assert.Equal(t, uint(3), v)
		exists, valid := f.indexState(t, "idx")
		assert.True(t, exists && valid)
		got, dirty := f.version(t)
		assert.Equal(t, uint(3), got)
		assert.False(t, dirty)

		// A rerun is a no-op; a later DROP file applies.
		src["4_drop.up.sql"] = noTxFile(`DROP INDEX CONCURRENTLY IF EXISTS ` + f.n("idx") + `;`)
		v, err = f.migrate(ctx, src, db.DefaultMigrateOptions)
		require.NoError(t, err)
		assert.Equal(t, uint(4), v)
		exists, _ = f.indexState(t, "idx")
		assert.False(t, exists)
	})

	t.Run("a failed build is retried cleanly: version unchanged, not dirty, the invalid index replaced", func(t *testing.T) {
		f := newConcFixture(t)
		src := fstest.MapFS{
			"1_t.up.sql":   {Data: []byte(`CREATE TABLE ` + f.n("t") + ` (id int); INSERT INTO ` + f.n("t") + ` VALUES (1), (1);`)},
			"2_idx.up.sql": noTxFile(`CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ` + f.n("uq") + ` ON ` + f.n("t") + ` (id);`),
		}
		_, err := f.migrate(ctx, src, db.DefaultMigrateOptions)
		require.ErrorContains(t, err, "could not create unique index")
		exists, valid := f.indexState(t, "uq")
		require.True(t, exists, "a failed concurrent build leaves its index behind")
		require.False(t, valid, "...marked invalid")
		got, dirty := f.version(t)
		assert.Equal(t, uint(1), got, "the failed file isn't recorded")
		assert.False(t, dirty, "and the database isn't dirty: the statement is safe to repeat")

		// IF NOT EXISTS alone would now skip and record an invalid index.
		_, err = f.sqlDB.Exec(`DELETE FROM ` + f.n("t") + ` WHERE ctid <> (SELECT min(ctid) FROM ` + f.n("t") + `)`)
		require.NoError(t, err)
		v, err := f.migrate(ctx, src, db.DefaultMigrateOptions)
		require.NoError(t, err)
		assert.Equal(t, uint(2), v)
		exists, valid = f.indexState(t, "uq")
		assert.True(t, exists && valid, "the rerun dropped the invalid index and built a valid one")
	})

	t.Run("a partitioned table is refused", func(t *testing.T) {
		f := newConcFixture(t)
		src := fstest.MapFS{
			"1_p.up.sql":   {Data: []byte(`CREATE TABLE ` + f.n("p") + ` (id int, at date) PARTITION BY RANGE (at);`)},
			"2_idx.up.sql": noTxFile(`CREATE INDEX CONCURRENTLY IF NOT EXISTS ` + f.n("pidx") + ` ON ` + f.n("p") + ` (id);`),
		}
		_, err := f.migrate(ctx, src, db.DefaultMigrateOptions)
		require.ErrorIs(t, err, db.ErrBadMigration)
		require.ErrorContains(t, err, "partitioned")
		got, dirty := f.version(t)
		assert.Equal(t, uint(1), got)
		assert.False(t, dirty)
	})

	t.Run("a malformed file stops the run before anything is applied", func(t *testing.T) {
		f := newConcFixture(t)
		src := fstest.MapFS{
			"1_t.up.sql":   {Data: []byte(`CREATE TABLE ` + f.n("t") + ` (id int);`)},
			"2_idx.up.sql": noTxFile(`CREATE INDEX CONCURRENTLY IF NOT EXISTS ` + f.n("idx") + ` ON ` + f.n("t") + ` (id); DROP TABLE ` + f.n("t") + `;`),
		}
		_, err := f.migrate(ctx, src, db.DefaultMigrateOptions)
		require.ErrorIs(t, err, db.ErrBadMigration)
		var exists bool
		require.NoError(t, f.sqlDB.QueryRow(`SELECT to_regclass($1) IS NOT NULL`, f.n("t")).Scan(&exists))
		assert.False(t, exists, "not even the valid first file ran")
	})

	t.Run("concurrent files get their own, longer lock timeout", func(t *testing.T) {
		f := newConcFixture(t)
		_, err := f.sqlDB.Exec(`CREATE TABLE ` + f.n("t") + ` (id int)`)
		require.NoError(t, err)
		src := fstest.MapFS{"1_idx.up.sql": noTxFile(`CREATE INDEX CONCURRENTLY IF NOT EXISTS ` + f.n("idx") + ` ON ` + f.n("t") + ` (id);`)}

		hold := func() *sql.Tx {
			tx, err := f.sqlDB.BeginTx(ctx, nil)
			require.NoError(t, err)
			_, err = tx.Exec(`LOCK TABLE ` + f.n("t") + ` IN SHARE MODE`) // conflicts with the build's SHARE UPDATE EXCLUSIVE
			require.NoError(t, err)
			return tx
		}

		tx := hold()
		short := db.MigrateOptions{LockTimeout: time.Minute, StatementTimeout: time.Minute, ConcurrentLockTimeout: 200 * time.Millisecond, ConcurrentStatementTimeout: time.Minute}
		start := time.Now()
		_, err = f.migrate(ctx, src, short)
		require.ErrorContains(t, err, "lock timeout", "ConcurrentLockTimeout applies to the build")
		assert.Less(t, time.Since(start), 10*time.Second, "the build's timeout, not LockTimeout")
		_ = tx.Rollback()

		tx = hold()
		time.AfterFunc(time.Second, func() { _ = tx.Rollback() })
		long := db.MigrateOptions{LockTimeout: 100 * time.Millisecond, StatementTimeout: time.Minute, ConcurrentLockTimeout: 30 * time.Second, ConcurrentStatementTimeout: time.Minute}
		_, err = f.migrate(ctx, src, long)
		require.NoError(t, err, "the build waited past LockTimeout for the holder to finish")
		exists, valid := f.indexState(t, "idx")
		assert.True(t, exists && valid)
	})

	t.Run("racing migrators apply each file once", func(t *testing.T) {
		f := newConcFixture(t)
		src := fstest.MapFS{
			"1_t.up.sql":   {Data: []byte(`CREATE TABLE ` + f.n("t") + ` (id int); INSERT INTO ` + f.n("t") + ` SELECT generate_series(1, 20000);`)},
			"2_idx.up.sql": noTxFile(`CREATE INDEX CONCURRENTLY IF NOT EXISTS ` + f.n("idx") + ` ON ` + f.n("t") + ` (id);`),
			"3_col.up.sql": {Data: []byte(`ALTER TABLE ` + f.n("t") + ` ADD COLUMN y int;`)},
		}
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for range 4 {
			wg.Go(func() {
				_, err := f.migrate(ctx, src, db.DefaultMigrateOptions)
				errs <- err
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}
		exists, valid := f.indexState(t, "idx")
		assert.True(t, exists && valid)
		got, dirty := f.version(t)
		assert.Equal(t, uint(3), got)
		assert.False(t, dirty)
	})
}
