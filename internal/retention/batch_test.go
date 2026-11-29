package retention_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/retention"
	"github.com/ticatwolves/notifex/internal/store"
)

// fullBatches is a retention store whose every call reports a full batch.
type fullBatches struct {
	store.Store
	calls map[bool]int // by dryRun
}

func (f *fullBatches) Retention() store.RetentionStore { return f }

func (f *fullBatches) n(dry bool) (int, error) { f.calls[dry]++; return 1000, nil }

func (f *fullBatches) PurgeNotifications(_ context.Context, _ time.Time, _ int, dry bool) (int, error) {
	return f.n(dry)
}
func (f *fullBatches) PurgeRunPayloads(_ context.Context, _ time.Time, _ int, dry bool) (int, error) {
	return f.n(dry)
}
func (f *fullBatches) DeleteRunsBefore(_ context.Context, _ time.Time, _ int, dry bool) (int, error) {
	return f.n(dry)
}
func (f *fullBatches) DeleteUnreferencedSnapshots(_ context.Context, _ time.Time, _ int, dry bool) (int, error) {
	return f.n(dry)
}

// TestBatching: an enforced run keeps taking batches while they come back
// full, up to a bound per run; a dry run changes nothing, so it counts once
// instead of re-counting the same rows.
func TestBatching(t *testing.T) {
	ctx := context.Background()
	f := &fullBatches{calls: map[bool]int{}}
	svc := retention.New(f, nil, quiet, nil)

	dry, err := svc.Purge(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, retention.PurgeResult{Notifications: 1000, Runs: 1000}, dry)
	assert.Equal(t, 2, f.calls[true], "one count per kind")

	res, err := svc.Purge(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, 50_000, res.Notifications, "bounded at 50 batches per run")
	assert.Equal(t, 100, f.calls[false])

	c, err := svc.Cleanup(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, retention.CleanupResult{Runs: 1000, Snapshots: 1000}, c)
}
