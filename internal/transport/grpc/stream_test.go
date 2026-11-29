package grpctransport_test

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"

	notifexv1 "github.com/ticatwolves/notifex/api/gen/notifex/v1"
	"github.com/ticatwolves/notifex/internal/ids"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/storetest"
)

func (s stack) streamCtx(t *testing.T, key string, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+key)
}

// recv reads n events (or fails after the stream's deadline).
func recv(t *testing.T, st grpc.ServerStreamingClient[notifexv1.StreamNotificationEventsResponse], n int) []*notifexv1.NotificationEvent {
	t.Helper()
	var out []*notifexv1.NotificationEvent
	for len(out) < n {
		r, err := st.Recv()
		require.NoError(t, err)
		out = append(out, r.GetEvent())
	}
	return out
}

// TestStreamEvents: a run's events stream in id order, new ones arrive as
// they're written, a stream resumes after the last event id, a
// notification target sees only its own events, and a stream ends cleanly
// at its maximum duration.
func TestStreamEvents(t *testing.T) {
	t.Parallel()
	s := newStack(t, nil)
	res, err := s.client.Trigger(s.ctx(t), grpcTrigger(t, "E1", ""))
	require.NoError(t, err)
	ns := res.GetNotifications()
	require.NotEmpty(t, ns)

	st, err := s.client.StreamNotificationEvents(s.streamCtx(t, s.key, 10*time.Second),
		&notifexv1.StreamNotificationEventsRequest{Target: &notifexv1.StreamNotificationEventsRequest_RunId{RunId: res.GetRunId()}})
	require.NoError(t, err)
	evs := recv(t, st, len(ns)) // one accept-time event per notification
	seen := map[string]bool{}
	for i, e := range evs {
		assert.Contains(t, []string{"accepted", "rejected"}, e.GetType())
		seen[e.GetNotificationId()] = true
		if i > 0 {
			assert.Less(t, evs[i-1].GetId(), e.GetId(), "id order")
		}
	}
	assert.Len(t, seen, len(ns))

	// A new event arrives on the open stream.
	nid, err := ids.Parse(ids.Notification, ns[0].GetId())
	require.NoError(t, err)
	n, err := s.st.Notifications().Get(context.Background(), tenantOf(t, nid), nid)
	require.NoError(t, err)
	require.NoError(t, s.st.Events().Append(context.Background(), n.TenantID, []store.NotificationEvent{store.EventFor(n, "sent", map[string]any{"attempt": 1})}))
	got := recv(t, st, 1)[0]
	assert.Equal(t, "sent", got.GetType())
	assert.Equal(t, ns[0].GetId(), got.GetNotificationId())

	// Resume after the first events: only the later ones come back.
	st2, err := s.client.StreamNotificationEvents(s.streamCtx(t, s.key, 10*time.Second), &notifexv1.StreamNotificationEventsRequest{
		Target: &notifexv1.StreamNotificationEventsRequest_RunId{RunId: res.GetRunId()}, AfterEventId: evs[len(evs)-1].GetId()})
	require.NoError(t, err)
	assert.Equal(t, got.GetId(), recv(t, st2, 1)[0].GetId())

	// A notification target: only its events.
	st3, err := s.client.StreamNotificationEvents(s.streamCtx(t, s.key, 10*time.Second), &notifexv1.StreamNotificationEventsRequest{
		Target: &notifexv1.StreamNotificationEventsRequest_NotificationId{NotificationId: ns[0].GetId()}})
	require.NoError(t, err)
	mine := recv(t, st3, 2)
	for _, e := range mine {
		assert.Equal(t, ns[0].GetId(), e.GetNotificationId())
	}

	// The stream ends cleanly at its maximum (3 s in this stack).
	start := time.Now()
	for {
		_, err := st3.Recv()
		if err != nil {
			assert.ErrorIs(t, err, io.EOF, "a clean end, not an error")
			break
		}
	}
	assert.Less(t, time.Since(start), 5*time.Second)

	// GetNotification's events carry the same ids.
	gn, err := s.client.GetNotification(s.ctx(t), &notifexv1.GetNotificationRequest{NotificationId: ns[0].GetId()})
	require.NoError(t, err)
	assert.Equal(t, mine[0].GetId(), gn.GetNotification().GetEvents()[0].GetId())
}

// tenantOf looks up a notification's tenant (the test writes events directly).
func tenantOf(t *testing.T, nid uuid.UUID) store.TenantID {
	t.Helper()
	var tid uuid.UUID
	require.NoError(t, storetest.DB(t).QueryRowContext(context.Background(), `SELECT tenant_id FROM notifications WHERE id = $1`, nid).Scan(&tid))
	return store.TenantID(tid)
}

// TestStreamGuards: deadlines and API keys are enforced on streams like on
// unary calls; scope, target and cursor are checked; other environments'
// runs are not found; an API key has at most 20 open streams.
func TestStreamGuards(t *testing.T) {
	t.Parallel()
	s := newStack(t, nil)
	res, err := s.client.Trigger(s.ctx(t), grpcTrigger(t, "E2", ""))
	require.NoError(t, err)
	runReq := &notifexv1.StreamNotificationEventsRequest{Target: &notifexv1.StreamNotificationEventsRequest_RunId{RunId: res.GetRunId()}}
	open := func(ctx context.Context, req *notifexv1.StreamNotificationEventsRequest) error {
		st, err := s.client.StreamNotificationEvents(ctx, req)
		if err != nil {
			return err
		}
		_, err = st.Recv()
		return err
	}
	expect := func(err error, c codes.Code, r, name string) {
		t.Helper()
		code, reasonCode, _ := reason(t, err)
		assert.Equal(t, c, code, name)
		assert.Equal(t, r, reasonCode, name)
	}

	noDeadline := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+s.key)
	expect(open(noDeadline, runReq), codes.InvalidArgument, "validation_failed", "no deadline")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	expect(open(ctx, runReq), codes.Unauthenticated, "unauthenticated", "no API key")
	expect(open(s.streamCtx(t, "nfx_bogus", 5*time.Second), runReq), codes.Unauthenticated, "unauthenticated", "bad API key")
	expect(open(s.streamCtx(t, s.issue("trigger"), 5*time.Second), runReq), codes.PermissionDenied, "forbidden", "no read scope")
	expect(open(s.streamCtx(t, s.key, 5*time.Second), &notifexv1.StreamNotificationEventsRequest{}), codes.InvalidArgument, "validation_failed", "no target")
	expect(open(s.streamCtx(t, s.key, 5*time.Second), &notifexv1.StreamNotificationEventsRequest{
		Target: &notifexv1.StreamNotificationEventsRequest_RunId{RunId: res.GetRunId()}, AfterEventId: "evt_1"}), codes.InvalidArgument, "validation_failed", "bad cursor")
	expect(open(s.streamCtx(t, s.key, 5*time.Second), &notifexv1.StreamNotificationEventsRequest{
		Target: &notifexv1.StreamNotificationEventsRequest_RunId{RunId: "run_nope"}}), codes.NotFound, "not_found", "malformed id")
	other := newStack(t, nil)
	ost, err := other.client.StreamNotificationEvents(other.streamCtx(t, other.key, 5*time.Second), runReq)
	require.NoError(t, err)
	_, err = ost.Recv()
	expect(err, codes.NotFound, "not_found", "another tenant's run")

	// 20 open streams per key; the 21st is refused.
	key := s.issue("read")
	streams := make([]grpc.ServerStreamingClient[notifexv1.StreamNotificationEventsResponse], 20)
	for i := range streams {
		st, err := s.client.StreamNotificationEvents(s.streamCtx(t, key, 10*time.Second), runReq)
		require.NoError(t, err)
		_, err = st.Recv() // the first event: the stream is open server-side
		require.NoError(t, err)
		streams[i] = st
	}
	expect(open(s.streamCtx(t, key, 5*time.Second), runReq), codes.ResourceExhausted, "rate_limited", "21st stream")
	for _, st := range streams {
		require.NoError(t, st.CloseSend())
	}
}
