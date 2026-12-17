package db

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseNoTransaction(t *testing.T) {
	t.Parallel()
	const m = NoTransactionMarker + "\n"
	tests := []struct {
		name    string
		body    string
		noTx    bool
		wantErr bool
		want    concurrentStmt
	}{
		{name: "ordinary file", body: "CREATE TABLE a (id int);"},
		{name: "ordinary file mentioning it in a comment", body: "-- not CONCURRENTLY: the table is new\nCREATE INDEX a_idx ON a (id);"},
		{name: "create", body: m + "-- why\nCREATE INDEX CONCURRENTLY IF NOT EXISTS a_idx ON a (id);\n", noTx: true,
			want: concurrentStmt{create: true, index: "a_idx", table: "a", sql: "CREATE INDEX CONCURRENTLY IF NOT EXISTS a_idx ON a (id)"}},
		{name: "unique, qualified table, partial, no semicolon", body: m + "create unique index concurrently if not exists B_Idx on public.b using btree (x) where y is null", noTx: true,
			want: concurrentStmt{create: true, index: "b_idx", table: "public.b", sql: "create unique index concurrently if not exists B_Idx on public.b using btree (x) where y is null"}},
		{name: "marker after blank lines", body: "\n\n" + m + "DROP INDEX CONCURRENTLY IF EXISTS a_idx;", noTx: true,
			want: concurrentStmt{index: "a_idx", sql: "DROP INDEX CONCURRENTLY IF EXISTS a_idx"}},
		{name: "CONCURRENTLY without the marker", body: "CREATE INDEX CONCURRENTLY IF NOT EXISTS a_idx ON a (id);", wantErr: true},
		{name: "two statements", body: m + "CREATE INDEX CONCURRENTLY IF NOT EXISTS a_idx ON a (id);\nCREATE INDEX CONCURRENTLY IF NOT EXISTS b_idx ON a (x);", noTx: true, wantErr: true},
		{name: "smuggled statement", body: m + "CREATE INDEX CONCURRENTLY IF NOT EXISTS a_idx ON a (id); DELETE FROM a", noTx: true, wantErr: true},
		{name: "not an index statement", body: m + "ALTER TABLE a ADD COLUMN x int;", noTx: true, wantErr: true},
		{name: "without IF NOT EXISTS (not repeatable)", body: m + "CREATE INDEX CONCURRENTLY a_idx ON a (id);", noTx: true, wantErr: true},
		{name: "drop without IF EXISTS", body: m + "DROP INDEX CONCURRENTLY a_idx;", noTx: true, wantErr: true},
		{name: "non-concurrent index", body: m + "CREATE INDEX IF NOT EXISTS a_idx ON a (id);", noTx: true, wantErr: true},
		{name: "quoted name", body: m + `CREATE INDEX CONCURRENTLY IF NOT EXISTS "a idx" ON a (id);`, noTx: true, wantErr: true},
		{name: "ON ONLY", body: m + "CREATE INDEX CONCURRENTLY IF NOT EXISTS a_idx ON ONLY a (id);", noTx: true, wantErr: true},
		{name: "block comment", body: m + "/* x */ CREATE INDEX CONCURRENTLY IF NOT EXISTS a_idx ON a (id);", noTx: true, wantErr: true},
		{name: "unnamed index", body: m + "CREATE INDEX CONCURRENTLY IF NOT EXISTS ON a (id);", noTx: true, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, noTx, err := parseNoTransaction(tc.body)
			assert.Equal(t, tc.noTx, noTx)
			if tc.wantErr {
				require.ErrorIs(t, err, ErrBadMigration)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestPlanChecksEveryFileFirst(t *testing.T) {
	t.Parallel()
	const m = NoTransactionMarker + "\n"
	src := fstest.MapFS{
		"2_b.up.sql":   {Data: []byte(m + "CREATE INDEX CONCURRENTLY IF NOT EXISTS a_idx ON a (id);")},
		"2_b.down.sql": {Data: []byte(m + "DROP INDEX CONCURRENTLY IF EXISTS a_idx;")},
		"1_a.up.sql":   {Data: []byte("CREATE TABLE a (id int);")},
		"1_a.down.sql": {Data: []byte("DROP TABLE a;")},
		"3_c.up.sql":   {Data: []byte("SELECT 1;")},
	}
	versions, noTx, err := plan(src)
	require.NoError(t, err)
	assert.Equal(t, []uint{1, 2, 3}, versions)
	assert.Equal(t, map[uint]concurrentStmt{2: {create: true, index: "a_idx", table: "a", sql: "CREATE INDEX CONCURRENTLY IF NOT EXISTS a_idx ON a (id)"}}, noTx)

	src["4_d.down.sql"] = &fstest.MapFile{Data: []byte("DROP INDEX CONCURRENTLY a_idx;")}
	_, _, err = plan(src)
	require.ErrorIs(t, err, ErrBadMigration, "a bad down file is refused too")
}
