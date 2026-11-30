package trigger_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/storetest"
	"github.com/ticatwolves/notifex/internal/trigger"
	"github.com/ticatwolves/notifex/internal/workflow"
)

func bp(b bool) *bool { return &b }

// Default deny for terraform keys (ADR-018 §2).
func TestTerraformKeysReachOnlyExposedWorkflows(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)
	tf := w.prod
	tf.KeyKind = store.KeyTerraform
	runs := func() int {
		var n int
		require.NoError(t, storetest.DB(t).QueryRowContext(ctx, `SELECT count(*) FROM runs WHERE tenant_id = $1`, w.prod.TenantID.UUID()).Scan(&n))
		return n
	}
	req := trigger.Request{Workflow: "order", Channels: []string{"email"}, Recipients: recipients(1), Payload: map[string]any{"id": "A-1"}}

	// Not exposed: refused before anything is written.
	_, err := e.svc.Accept(ctx, tf, req)
	require.ErrorIs(t, err, trigger.ErrWorkflowNotExposed)
	assert.Zero(t, runs())
	_, err = e.svc.DescribeWorkflow(ctx, tf, "order")
	require.ErrorIs(t, err, trigger.ErrWorkflowNotExposed)

	// A backend key is unaffected.
	_, err = e.svc.Accept(ctx, w.prod, req)
	require.NoError(t, err)
	assert.Equal(t, 1, runs())

	// An unexposed draft says "not exposed", not "not active".
	draft, err := e.wf.Create(ctx, w.owner, w.app.ID, workflow.CreateInput{Key: "draft", Name: "Draft"})
	require.NoError(t, err)
	_, err = e.svc.Accept(ctx, tf, trigger.Request{Workflow: draft.Key, Recipients: recipients(1)})
	require.ErrorIs(t, err, trigger.ErrWorkflowNotExposed)

	// Exposed: accepted, and the read works.
	_, err = e.wf.Update(ctx, w.owner, w.app.ID, w.wf.ID, workflow.Patch{ExposedToTerraform: bp(true)})
	require.NoError(t, err)
	res, err := e.svc.Accept(ctx, tf, req)
	require.NoError(t, err)
	assert.Equal(t, 2, runs())
	info, err := e.svc.DescribeWorkflow(ctx, tf, "order")
	require.NoError(t, err)
	assert.True(t, info.ExposedToTerraform)

	// Exposure taken back: refused again.
	_, err = e.wf.Update(ctx, w.owner, w.app.ID, w.wf.ID, workflow.Patch{ExposedToTerraform: bp(false)})
	require.NoError(t, err)
	_, err = e.svc.Accept(ctx, tf, trigger.Request{Workflow: "order", Recipients: recipients(1), Payload: map[string]any{"id": "A-2"}})
	require.ErrorIs(t, err, trigger.ErrWorkflowNotExposed)

	// Terraform keys can't cancel or replay, even their own runs.
	_, err = e.svc.CancelRun(ctx, tf, res.Run.ID)
	require.ErrorIs(t, err, trigger.ErrKeyKindForbidden)
	_, err = e.svc.Replay(ctx, tf, res.Notifications[0].ID)
	require.ErrorIs(t, err, trigger.ErrKeyKindForbidden)
	run, err := e.svc.GetRun(ctx, w.prod, res.Run.ID)
	require.NoError(t, err)
	assert.NotEqual(t, store.RunCanceled, run.Run.Status, "the refused cancel changed nothing")
}

func TestDescribeWorkflow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	w := e.world(t)

	info, err := e.svc.DescribeWorkflow(ctx, w.prod, "order")
	require.NoError(t, err)
	assert.Equal(t, "order", info.Key)
	assert.Equal(t, store.WorkflowActive, info.Status)
	assert.Equal(t, []string{"email", "sms"}, info.Channels)
	assert.NotNil(t, info.PayloadSchema)
	assert.False(t, info.ExposedToTerraform)

	// Disabled actions aren't offered.
	_, err = e.wf.SetActionEnabled(ctx, w.owner, w.app.ID, w.wf.ID, w.sms.ID, false)
	require.NoError(t, err)
	info, err = e.svc.DescribeWorkflow(ctx, w.prod, "order")
	require.NoError(t, err)
	assert.Equal(t, []string{"email"}, info.Channels)

	_, err = e.svc.DescribeWorkflow(ctx, w.prod, "missing")
	require.ErrorIs(t, err, trigger.ErrWorkflowNotFound)

	// Another tenant's key, same workflow key: not found.
	other := e.world(t)
	_, err = e.svc.DescribeWorkflow(ctx, other.prod, "order")
	require.NoError(t, err, "its own order workflow")
	foreign := other.prod
	foreign.ApplicationID = w.app.ID // a forged principal still reads only within its tenant
	_, err = e.svc.DescribeWorkflow(ctx, foreign, "order")
	require.ErrorIs(t, err, trigger.ErrWorkflowNotFound)
}
