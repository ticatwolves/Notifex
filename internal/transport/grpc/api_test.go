package grpctransport_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	notifexv1 "github.com/ticatwolves/notifex/api/gen/notifex/v1"
	"github.com/ticatwolves/notifex/internal/audit"
	"github.com/ticatwolves/notifex/internal/auth"
	"github.com/ticatwolves/notifex/internal/credential"
	"github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/devseed"
	"github.com/ticatwolves/notifex/internal/health"
	"github.com/ticatwolves/notifex/internal/mail"
	"github.com/ticatwolves/notifex/internal/ratelimit"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/entstore"
	"github.com/ticatwolves/notifex/internal/store/storetest"
	"github.com/ticatwolves/notifex/internal/tenant"
	grpctransport "github.com/ticatwolves/notifex/internal/transport/grpc"
	httptransport "github.com/ticatwolves/notifex/internal/transport/http"
	"github.com/ticatwolves/notifex/internal/trigger"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type stack struct {
	key    string
	issue  func(scopes ...string) string
	client notifexv1.NotifexServiceClient
	conn   *grpc.ClientConn
	rest   http.Handler
	st     *entstore.Store
	tid    store.TenantID
	appID  uuid.UUID
	// issueTerraform issues a terraform key (ADR-018).
	issueTerraform func() string
}

func newStack(t *testing.T, triggerLimit *ratelimit.Limiter) stack {
	t.Helper()
	ctx := context.Background()
	mk := make([]byte, 32)
	_, _ = rand.Read(mk)
	kp, err := crypto.NewLocal(mk)
	require.NoError(t, err)
	pepper := make([]byte, 32)
	_, _ = rand.Read(pepper)
	hasher, err := auth.NewHasher(base64.StdEncoding.EncodeToString(pepper))
	require.NoError(t, err)
	st := entstore.New(storetest.Pools(t))
	suffix := hex.EncodeToString(mk[:6])
	seed, err := devseed.Run(ctx, st, kp, hasher, devseed.Options{TenantSlug: "g-" + suffix,
		OwnerEmail: "o" + suffix + "@example.com", AppKey: "shop", Env: store.EnvDev})
	require.NoError(t, err)
	cipher := crypto.NewCipher(kp, st.Tenants(), crypto.CipherOptions{})
	ts := tenant.NewService(st, kp, &mail.Recorder{}, quiet, "https://console.test", tenant.DefaultPolicy)
	rk := make([]byte, 32)
	_, _ = rand.Read(rk)
	svc := trigger.NewService(st, ts, credential.NewService(st, cipher), cipher, nil,
		trigger.Config{RecipientHashKey: rk, PlatformSMSDailyCap: 1_000_000,
			StreamPoll: 50 * time.Millisecond, StreamGrace: 10 * time.Millisecond, StreamMax: 3 * time.Second}, quiet, nil)
	keys := auth.NewAPIKeyAuthenticator(st, hasher, quiet, nil)
	if triggerLimit == nil {
		triggerLimit = ratelimit.New(6000, 1000, 1000)
	}
	srv := grpctransport.NewDataServer(quiet, grpctransport.Deps{APIKeys: keys, Triggers: svc, Trigger: triggerLimit,
		AuthFail: ratelimit.New(1000, 1000, 1000)}, false)
	comp := grpctransport.NewComponent(srv, "127.0.0.1:0")
	require.NoError(t, comp.Listen(ctx))
	go func() { _ = comp.Start(ctx) }()
	t.Cleanup(func() { _ = comp.Stop(context.Background()) })
	conn, err := grpc.NewClient(comp.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	rest := httptransport.NewRouter(httptransport.Deps{Service: "api", Logger: quiet, Metrics: prometheus.NewRegistry(),
		Health: health.NewRegistry(time.Second), APIKeys: keys, Triggers: svc})
	issue := func(scopes ...string) string {
		k, err := auth.IssueAPIKey(ctx, st, hasher, audit.System, seed.Tenant.ID, auth.IssueInput{
			ApplicationID: seed.Application.ID, EnvironmentID: seed.Environment.ID, Name: "scoped", Scopes: scopes})
		require.NoError(t, err)
		return k.Plaintext
	}
	issueTerraform := func() string {
		k, err := auth.IssueAPIKey(ctx, st, hasher, audit.System, seed.Tenant.ID, auth.IssueInput{
			ApplicationID: seed.Application.ID, EnvironmentID: seed.Environment.ID, Name: "tf", Kind: store.KeyTerraform})
		require.NoError(t, err)
		return k.Plaintext
	}
	return stack{key: seed.APIKey.Plaintext, issue: issue, client: notifexv1.NewNotifexServiceClient(conn), conn: conn, rest: rest, st: st,
		tid: seed.Tenant.ID, appID: seed.Application.ID, issueTerraform: issueTerraform}
}

func (s stack) ctx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+s.key)
}

func (s stack) restCall(t *testing.T, method, path string, body any, headers map[string]string) (int, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Authorization", "Bearer "+s.key)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.rest.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func reason(t *testing.T, err error) (codes.Code, string, time.Duration) {
	t.Helper()
	st, ok := status.FromError(err)
	require.True(t, ok, "a gRPC status")
	r, retry := "", time.Duration(0)
	for _, d := range st.Details() {
		switch x := d.(type) {
		case *errdetails.ErrorInfo:
			assert.Equal(t, grpctransport.ErrorDomain, x.GetDomain())
			r = x.GetReason()
		case *errdetails.RetryInfo:
			retry = x.GetRetryDelay().AsDuration()
		}
	}
	return st.Code(), r, retry
}

func grpcTrigger(t *testing.T, payloadID, key string) *notifexv1.TriggerRequest {
	t.Helper()
	p, err := structpb.NewStruct(map[string]any{"order_id": payloadID, "tracking_url": "https://example.test/t"})
	require.NoError(t, err)
	return &notifexv1.TriggerRequest{Workflow: devseed.WorkflowKey, Payload: p, IdempotencyKey: key,
		Recipients: []*notifexv1.Recipient{{Id: "r1", Email: "a@example.test", Phone: "+919876543210"}, {Id: "r2", Email: "b@example.test"}}}
}

// TestParityWithREST: the same trigger through REST and gRPC gives
// equivalent runs and notifications, and the same errors map to the same
// codes (ADR-015 §8).
func TestParityWithREST(t *testing.T) {
	t.Parallel()
	s := newStack(t, nil)

	g, err := s.client.Trigger(s.ctx(t), grpcTrigger(t, "G1", "grpc-key-0001"))
	require.NoError(t, err)
	code, r := s.restCall(t, http.MethodPost, "/v1/trigger", map[string]any{
		"workflow": devseed.WorkflowKey, "payload": map[string]any{"order_id": "R1", "tracking_url": "https://example.test/t"},
		"recipients": []any{map[string]any{"id": "r1", "email": "a@example.test", "phone": "+919876543210"}, map[string]any{"id": "r2", "email": "b@example.test"}},
	}, map[string]string{"Idempotency-Key": "rest-key-0001"})
	require.Equal(t, http.StatusAccepted, code)

	assert.Equal(t, notifexv1.RunStatus_RUN_STATUS_ACCEPTED, g.GetStatus())
	assert.Equal(t, r["status"], "accepted")
	restNotifs := r["notifications"].([]any)
	require.Len(t, g.GetNotifications(), len(restNotifs))
	shape := func(ch, ref, st, errCode string) string { return ch + "/" + ref + "/" + st + "/" + errCode }
	var gs, rs []string
	for _, n := range g.GetNotifications() {
		gs = append(gs, shape(n.GetChannel().String(), n.GetRecipientRef(), n.GetStatus().String(), n.GetError().GetCode()))
	}
	for _, x := range restNotifs {
		n := x.(map[string]any)
		ch := map[string]string{"email": "CHANNEL_EMAIL", "sms": "CHANNEL_SMS"}[n["channel"].(string)]
		st := map[string]string{"queued": "NOTIFICATION_STATUS_QUEUED", "failed": "NOTIFICATION_STATUS_FAILED"}[n["status"].(string)]
		ec := ""
		if e, ok := n["error"].(map[string]any); ok {
			ec = e["code"].(string)
		}
		rs = append(rs, shape(ch, n["recipient_ref"].(string), st, ec))
	}
	assert.ElementsMatch(t, rs, gs, "same outcomes, including r2's missing phone")

	// Reads across transports agree; sources are recorded.
	run, err := s.client.GetRun(s.ctx(t), &notifexv1.GetRunRequest{RunId: r["run_id"].(string)})
	require.NoError(t, err)
	assert.Equal(t, "rest", run.GetRun().GetSource())
	assert.Len(t, run.GetRun().GetNotifications(), len(restNotifs))
	code, gr := s.restCall(t, http.MethodGet, "/v1/runs/"+g.GetRunId(), nil, nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "grpc", gr["source"])
	// Counts agree (ADR-016 §3).
	code, restRun := s.restCall(t, http.MethodGet, "/v1/runs/"+r["run_id"].(string), nil, nil)
	require.Equal(t, http.StatusOK, code)
	restCounts, grpcCounts := restRun["counts"].(map[string]any), run.GetRun().GetCounts()
	assert.EqualValues(t, restCounts["total"], grpcCounts.GetTotal())
	assert.EqualValues(t, restCounts["pending"], grpcCounts.GetPending())
	assert.EqualValues(t, restCounts["failed"], grpcCounts.GetFailed())
	assert.Positive(t, grpcCounts.GetTotal())
	nid := g.GetNotifications()[0].GetId()
	n, err := s.client.GetNotification(s.ctx(t), &notifexv1.GetNotificationRequest{NotificationId: nid})
	require.NoError(t, err)
	code, rn := s.restCall(t, http.MethodGet, "/v1/notifications/"+nid, nil, nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, rn["recipient_masked"], n.GetNotification().GetRecipientMasked())
	assert.Equal(t, len(rn["events"].([]any)), len(n.GetNotification().GetEvents()))

	// Replays with the same idempotency key return the same run.
	again, err := s.client.Trigger(s.ctx(t), grpcTrigger(t, "G1", "grpc-key-0001"))
	require.NoError(t, err)
	assert.Equal(t, g.GetRunId(), again.GetRunId())

	// Error parity.
	for name, c := range map[string]struct {
		grpcReq  *notifexv1.TriggerRequest
		restBody map[string]any
		restHdr  map[string]string
		grpc     codes.Code
		httpCode int
		reason   string
	}{
		"unknown workflow": {&notifexv1.TriggerRequest{Workflow: "nope", Recipients: []*notifexv1.Recipient{{Email: "a@example.test"}}},
			map[string]any{"workflow": "nope", "recipients": []any{map[string]any{"email": "a@example.test"}}}, nil,
			codes.NotFound, http.StatusNotFound, "workflow_not_found"},
		"no recipients": {&notifexv1.TriggerRequest{Workflow: devseed.WorkflowKey},
			map[string]any{"workflow": devseed.WorkflowKey, "recipients": []any{}}, nil,
			codes.InvalidArgument, http.StatusBadRequest, "validation_failed"},
		"idempotency conflict": {grpcTrigger(t, "DIFFERENT", "grpc-key-0001"),
			map[string]any{"workflow": devseed.WorkflowKey, "recipients": []any{map[string]any{"email": "z@example.test"}}},
			map[string]string{"Idempotency-Key": "rest-key-0001"}, codes.AlreadyExists, http.StatusConflict, "idempotency_conflict"},
	} {
		_, err := s.client.Trigger(s.ctx(t), c.grpcReq)
		gc, gr, _ := reason(t, err)
		assert.Equal(t, c.grpc, gc, name)
		assert.Equal(t, c.reason, gr, name)
		code, body := s.restCall(t, http.MethodPost, "/v1/trigger", c.restBody, c.restHdr)
		assert.Equal(t, c.httpCode, code, name)
		assert.Equal(t, c.reason, body["error"].(map[string]any)["code"], name)
	}
	_, err = s.client.GetRun(s.ctx(t), &notifexv1.GetRunRequest{RunId: "run_nope"})
	gc, rr, _ := reason(t, err)
	assert.Equal(t, codes.NotFound, gc)
	assert.Equal(t, "not_found", rr)
}

func TestAuthDeadlinesAndHealth(t *testing.T) {
	t.Parallel()
	s := newStack(t, nil)
	req := grpcTrigger(t, "A1", "")

	// No deadline.
	noDeadline := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+s.key)
	_, err := s.client.Trigger(noDeadline, req)
	c, r, _ := reason(t, err)
	assert.Equal(t, codes.InvalidArgument, c)
	assert.Equal(t, "validation_failed", r)

	// No key, wrong key.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, md := range []metadata.MD{nil, metadata.Pairs("authorization", "Bearer nfx_dev_nope"), metadata.Pairs("authorization", s.key)} {
		cctx := ctx
		if md != nil {
			cctx = metadata.NewOutgoingContext(ctx, md)
		}
		_, err := s.client.Trigger(cctx, req)
		c, r, _ := reason(t, err)
		assert.Equal(t, codes.Unauthenticated, c)
		assert.Equal(t, "unauthenticated", r)
	}

	// Health needs neither a key nor a deadline.
	h, err := healthpb.NewHealthClient(s.conn).Check(context.Background(), &healthpb.HealthCheckRequest{})
	require.NoError(t, err)
	assert.Equal(t, healthpb.HealthCheckResponse_SERVING, h.GetStatus())
}

func TestTriggerBatchAndRateLimit(t *testing.T) {
	t.Parallel()
	s := newStack(t, ratelimit.New(3, 3, 100))
	res, err := s.client.TriggerBatch(s.ctx(t), &notifexv1.TriggerBatchRequest{Triggers: []*notifexv1.TriggerRequest{
		grpcTrigger(t, "B1", ""), {Workflow: "nope", Recipients: []*notifexv1.Recipient{{Email: "a@example.test"}}}, grpcTrigger(t, "B2", ""),
	}})
	require.NoError(t, err)
	require.Len(t, res.GetResults(), 3)
	assert.NotEmpty(t, res.GetResults()[0].GetAccepted().GetRunId(), "each trigger stands alone")
	assert.Equal(t, "workflow_not_found", res.GetResults()[1].GetError().GetCode())
	assert.NotEmpty(t, res.GetResults()[2].GetAccepted().GetRunId())

	// The per-key limit (3 here) is shared across batch items and calls.
	_, err = s.client.Trigger(s.ctx(t), grpcTrigger(t, "B3", ""))
	c, r, retry := reason(t, err)
	assert.Equal(t, codes.ResourceExhausted, c)
	assert.Equal(t, "rate_limited", r)
	assert.Positive(t, retry, "RetryInfo tells clients when to retry")

	tooMany := make([]*notifexv1.TriggerRequest, grpctransport.MaxBatch+1)
	for i := range tooMany {
		tooMany[i] = grpcTrigger(t, "X", "")
	}
	_, err = s.client.TriggerBatch(s.ctx(t), &notifexv1.TriggerBatchRequest{Triggers: tooMany})
	c, _, _ = reason(t, err)
	assert.Equal(t, codes.InvalidArgument, c)
	_, err = s.client.TriggerBatch(s.ctx(t), &notifexv1.TriggerBatchRequest{})
	c, _, _ = reason(t, err)
	assert.Equal(t, codes.InvalidArgument, c)
}

// TestScopes: a scoped key needs `trigger` to trigger and `read` to read,
// like REST.
func TestScopes(t *testing.T) {
	t.Parallel()
	s := newStack(t, nil)
	withKey := func(key string) context.Context {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		t.Cleanup(cancel)
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+key)
	}
	readOnly, triggerOnly := s.issue("read"), s.issue("trigger")
	_, err := s.client.Trigger(withKey(readOnly), grpcTrigger(t, "S1", ""))
	c, r, _ := reason(t, err)
	assert.Equal(t, codes.PermissionDenied, c)
	assert.Equal(t, "forbidden", r)
	_, err = s.client.TriggerBatch(withKey(readOnly), &notifexv1.TriggerBatchRequest{Triggers: []*notifexv1.TriggerRequest{grpcTrigger(t, "S2", "")}})
	c, _, _ = reason(t, err)
	assert.Equal(t, codes.PermissionDenied, c)

	res, err := s.client.Trigger(withKey(triggerOnly), grpcTrigger(t, "S3", ""))
	require.NoError(t, err)
	_, err = s.client.GetRun(withKey(triggerOnly), &notifexv1.GetRunRequest{RunId: res.GetRunId()})
	c, _, _ = reason(t, err)
	assert.Equal(t, codes.PermissionDenied, c)
	_, err = s.client.GetRun(withKey(readOnly), &notifexv1.GetRunRequest{RunId: res.GetRunId()})
	require.NoError(t, err)
}

// Default deny for terraform keys holds over gRPC too (ADR-018 §2), with
// the same reason as REST.
func TestTerraformKeysOverGRPC(t *testing.T) {
	t.Parallel()
	s := newStack(t, nil)
	tf := s.issueTerraform()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+tf)

	_, err := s.client.Trigger(ctx, grpcTrigger(t, "TF1", ""))
	c, r, _ := reason(t, err)
	assert.Equal(t, codes.PermissionDenied, c)
	assert.Equal(t, "workflow_not_exposed", r)
	code, body := s.restCall(t, "POST", "/v1/trigger", map[string]any{"workflow": devseed.WorkflowKey,
		"payload": map[string]any{"order_id": "TF1", "tracking_url": "https://example.test/t"}, "recipients": []map[string]any{{"email": "a@example.test"}}},
		map[string]string{"Authorization": "Bearer " + tf})
	assert.Equal(t, 403, code)
	assert.Equal(t, "workflow_not_exposed", body["error"].(map[string]any)["code"], "same reason over REST")

	wf, err := s.st.Workflows().GetByKey(context.Background(), s.tid, s.appID, devseed.WorkflowKey)
	require.NoError(t, err)
	yes := true
	_, err = s.st.Workflows().Update(context.Background(), s.tid, s.appID, wf.ID, store.WorkflowPatch{ExposedToTerraform: &yes})
	require.NoError(t, err)
	res, err := s.client.Trigger(ctx, grpcTrigger(t, "TF2", ""))
	require.NoError(t, err)
	run, err := s.client.GetRun(ctx, &notifexv1.GetRunRequest{RunId: res.GetRunId()})
	require.NoError(t, err)
	assert.Equal(t, "grpc", run.GetRun().GetSource(), "gRPC runs keep their source")
}
