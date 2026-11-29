package runs_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/runs"
	"github.com/ticatwolves/notifex/internal/store"
)

type call struct {
	unsettled bool
	minID     uuid.UUID
	after     uuid.UUID
	since     time.Time
}

// pager is a run-job store with a fixed number of candidate runs per pass.
type pager struct {
	store.Store
	n     map[bool]int // candidates by pass
	calls []call
}

func (p *pager) RunJobs() store.RunJobStore { return p }

func (p *pager) Settle(_ context.Context, unsettled bool, minID, after uuid.UUID, since time.Time, limit int, _ time.Time) (store.SettleBatch, error) {
	p.calls = append(p.calls, call{unsettled, minID, after, since})
	// Candidates are ids 1..n; return those after the cursor, up to limit.
	start := 0
	if after != uuid.Nil {
		start = int(after[15]) + int(after[14])<<8
	}
	k := min(limit, max(p.n[unsettled]-start, 0))
	b := store.SettleBatch{Evaluated: k}
	if k > 0 {
		last := start + k
		b.Last[14], b.Last[15] = byte(last>>8), byte(last)
	}
	return b, nil
}

// TestSettleCursor: each pass takes batches until one comes back short
// (then starts over next time) or the per-run bound is hit (then resumes
// from where it stopped); the settled pass scans only recent ids and runs
// settled within the window.
func TestSettleCursor(t *testing.T) {
	ctx := context.Background()
	p := &pager{n: map[bool]int{true: 1200, false: 12000}}
	svc := runs.New(p, quiet, nil)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })

	res, err := svc.Settle(ctx)
	require.NoError(t, err)
	var unsettled, settled []call
	for _, c := range p.calls {
		if c.unsettled {
			unsettled = append(unsettled, c)
		} else {
			settled = append(settled, c)
		}
	}
	assert.Len(t, unsettled, 3, "1200 unsettled runs: two full batches and a short one")
	assert.Equal(t, uuid.Nil, unsettled[0].after)
	assert.Equal(t, uuid.Nil, unsettled[0].minID, "unsettled runs have no age bound")
	assert.Len(t, settled, 20, "bounded at 20 batches per run")
	assert.Equal(t, now.Add(-runs.SettledWindow), settled[0].since)
	assert.NotEqual(t, uuid.Nil, settled[0].minID, "the settled pass scans recent ids only")
	assert.Equal(t, 1200+10000, res.Evaluated)

	p.calls = nil
	_, err = svc.Settle(ctx)
	require.NoError(t, err)
	assert.Equal(t, uuid.Nil, p.calls[0].after, "the unsettled pass wrapped and starts over")
	var resumed *call
	for i := range p.calls {
		if !p.calls[i].unsettled {
			resumed = &p.calls[i]
			break
		}
	}
	require.NotNil(t, resumed)
	assert.Equal(t, 10000, int(resumed.after[15])+int(resumed.after[14])<<8, "the settled pass resumes after the last run it saw")
}
