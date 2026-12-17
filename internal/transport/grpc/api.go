package grpctransport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/protoadapt"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	notifexv1 "github.com/ticatwolves/notifex/api/gen/notifex/v1"
	"github.com/ticatwolves/notifex/internal/auth"
	"github.com/ticatwolves/notifex/internal/clientip"
	"github.com/ticatwolves/notifex/internal/ids"
	"github.com/ticatwolves/notifex/internal/observability"
	"github.com/ticatwolves/notifex/internal/ratelimit"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/tenant"
	"github.com/ticatwolves/notifex/internal/trigger"
)

// ErrorDomain is google.rpc.ErrorInfo.domain on every Notifex error.
const ErrorDomain = "notifex"

// MaxBatch is the most triggers in one TriggerBatch (ADR-015 §8).
const MaxBatch = 100

// APIKeyAuthenticator authenticates API keys (auth.APIKeyAuthenticator).
type APIKeyAuthenticator interface {
	Authenticate(ctx context.Context, raw string) (auth.Principal, error)
}

// TriggerAPI is the data-plane service (trigger.Service), shared with REST.
type TriggerAPI interface {
	Accept(ctx context.Context, p auth.Principal, req trigger.Request) (trigger.Result, error)
	GetRun(ctx context.Context, p auth.Principal, id uuid.UUID) (trigger.RunView, error)
	GetNotification(ctx context.Context, p auth.Principal, id uuid.UUID) (trigger.NotificationView, error)
	StreamEvents(ctx context.Context, p auth.Principal, t trigger.StreamTarget, after uuid.UUID, send func(store.NotificationEvent) error) error
}

// Deps enable the NotifexService. A nil Triggers serves health only.
type Deps struct {
	APIKeys  APIKeyAuthenticator
	Triggers TriggerAPI
	// Trigger limits triggers per API key (shared with REST, ADR-014 §8);
	// AuthFail limits failed authentications per peer address.
	Trigger  *ratelimit.Limiter
	AuthFail *ratelimit.Limiter
	Log      *slog.Logger
	// TrustClientIPHeader keys per-address limits on clientip.MetadataKey
	// (set by CloudFront, ADR-019 slice 6) instead of the peer, which
	// behind the load balancer is the load balancer.
	TrustClientIPHeader bool
}

// API implements notifexv1.NotifexServiceServer: a thin transport over
// trigger.Service (ADR-015 §8).
type API struct {
	notifexv1.UnimplementedNotifexServiceServer
	d Deps
}

type principalKey struct{}

// exempt methods need no API key or deadline (health checks, reflection).
func exempt(method string) bool {
	return strings.HasPrefix(method, "/grpc.health.v1.") || strings.HasPrefix(method, "/grpc.reflection.")
}

// requireDeadline rejects calls without a deadline (ADR-015 §8): a client
// that waits forever ties up a handler forever.
func requireDeadline() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		if err := checkDeadline(ctx, info.FullMethod); err != nil {
			return nil, err
		}
		return h(ctx, req)
	}
}

// requireStreamDeadline is requireDeadline for streams (ADR-016 §8).
func requireStreamDeadline() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
		if err := checkDeadline(ss.Context(), info.FullMethod); err != nil {
			return err
		}
		return h(srv, ss)
	}
}

func checkDeadline(ctx context.Context, method string) error {
	if _, ok := ctx.Deadline(); !ok && !exempt(method) {
		return statusErr(codes.InvalidArgument, "validation_failed", "set a deadline on every call", 0)
	}
	return nil
}

// clientKey is the address per-client limits are keyed on.
func (a *API) clientKey(ctx context.Context) string {
	if a.d.TrustClientIPHeader {
		md, _ := metadata.FromIncomingContext(ctx)
		if v := md.Get(clientip.MetadataKey); len(v) == 1 {
			if ip, ok := clientip.Parse(v[0]); ok {
				return ip.String()
			}
		}
	}
	return peerKey(ctx)
}

func peerKey(ctx context.Context) string {
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		if host, _, err := net.SplitHostPort(p.Addr.String()); err == nil {
			return host
		}
		return p.Addr.String()
	}
	return "unknown"
}

// authenticate checks `authorization: Bearer <api key>` like REST: one
// Unauthenticated for every failure, Unavailable when undecidable, and a
// per-peer limit on failures.
func (a *API) authenticate() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		if exempt(info.FullMethod) {
			return h(ctx, req)
		}
		ctx, err := a.principalFor(ctx)
		if err != nil {
			return nil, err
		}
		return h(ctx, req)
	}
}

// authenticateStream is authenticate for streams.
func (a *API) authenticateStream() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
		if exempt(info.FullMethod) {
			return h(srv, ss)
		}
		ctx, err := a.principalFor(ss.Context())
		if err != nil {
			return err
		}
		return h(srv, &authedStream{ServerStream: ss, ctx: ctx})
	}
}

// authedStream carries the authenticated context to the handler.
type authedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *authedStream) Context() context.Context { return s.ctx }

func (a *API) principalFor(ctx context.Context) (context.Context, error) {
	ip := a.clientKey(ctx)
	if blocked, retry := a.d.AuthFail.Blocked(ip); blocked {
		return nil, statusErr(codes.ResourceExhausted, "rate_limited", "too many failed authentications", retry)
	}
	md, _ := metadata.FromIncomingContext(ctx)
	raw := ""
	if v := md.Get("authorization"); len(v) == 1 && len(v[0]) > 7 && strings.EqualFold(v[0][:7], "bearer ") {
		raw = strings.TrimSpace(v[0][7:])
	}
	if raw == "" {
		a.d.AuthFail.Allow(ip)
		return nil, statusErr(codes.Unauthenticated, "unauthenticated", "missing or invalid API key", 0)
	}
	p, err := a.d.APIKeys.Authenticate(ctx, raw)
	switch {
	case errors.Is(err, auth.ErrUnavailable):
		return nil, statusErr(codes.Unavailable, "unavailable", "authentication temporarily unavailable", time.Second)
	case err != nil:
		a.d.AuthFail.Allow(ip)
		return nil, statusErr(codes.Unauthenticated, "unauthenticated", "missing or invalid API key", 0)
	}
	ctx = observability.WithLogAttrs(ctx, slog.String(observability.KeyTenantID, p.TenantID.String()),
		slog.String("application_id", p.ApplicationID.String()), slog.String("api_key_id", p.APIKeyID.String()))
	trace.SpanFromContext(ctx).SetAttributes(attribute.String(observability.KeyTenantID, p.TenantID.String()),
		attribute.String("notifex.api_key_id", p.APIKeyID.String()))
	return context.WithValue(ctx, principalKey{}, p), nil
}

func principalOf(ctx context.Context) auth.Principal {
	p, _ := ctx.Value(principalKey{}).(auth.Principal)
	return p
}

func requireScope(p auth.Principal, scope string) error {
	if len(p.Scopes) == 0 {
		return nil
	}
	for _, s := range p.Scopes {
		if s == scope {
			return nil
		}
	}
	return statusErr(codes.PermissionDenied, "forbidden", "this API key lacks the "+scope+" scope", 0)
}

// statusErr builds a status with google.rpc.ErrorInfo (reason = the REST
// error code) and, when retry > 0, google.rpc.RetryInfo.
func statusErr(c codes.Code, reason, msg string, retry time.Duration) error {
	st := status.New(c, msg)
	details := []protoadapt.MessageV1{&errdetails.ErrorInfo{Reason: reason, Domain: ErrorDomain}}
	if retry > 0 {
		details = append(details, &errdetails.RetryInfo{RetryDelay: durationpb.New(retry)})
	}
	withDetails, err := st.WithDetails(details...)
	if err != nil {
		return st.Err() //nolint:wrapcheck // gRPC status errors are returned as-is so clients see the code
	}
	return withDetails.Err() //nolint:wrapcheck // gRPC status errors are returned as-is so clients see the code
}

// classify maps trigger and store errors to (gRPC code, REST code, message),
// matching REST's dataError (docs/03 error codes).
func classify(err error) (codes.Code, string, string) {
	var fe *tenant.FieldError
	switch {
	case errors.Is(err, trigger.ErrWorkflowNotFound):
		return codes.NotFound, "workflow_not_found", "no workflow with this key in the API key's application"
	case errors.Is(err, trigger.ErrWorkflowNotActive):
		return codes.FailedPrecondition, "workflow_not_active", "the workflow is not active"
	case errors.Is(err, trigger.ErrWorkflowNotExposed):
		return codes.PermissionDenied, "workflow_not_exposed", "this workflow is not exposed to Terraform; expose it in the console to use it with a terraform key"
	case errors.Is(err, trigger.ErrKeyKindForbidden):
		return codes.PermissionDenied, "forbidden", "terraform keys can't cancel runs or replay notifications"
	case errors.Is(err, trigger.ErrIdempotencyConflict):
		return codes.AlreadyExists, "idempotency_conflict", "this idempotency_key was used with a different request"
	case errors.Is(err, trigger.ErrScheduleHorizon):
		return codes.InvalidArgument, "schedule_horizon_exceeded", "schedule_at must be at most 7 days ahead"
	case errors.As(err, &fe):
		return codes.InvalidArgument, "validation_failed", strings.ReplaceAll(err.Error(), "\n", "; ")
	case errors.Is(err, store.ErrInvalid):
		return codes.InvalidArgument, "validation_failed", "invalid input"
	case errors.Is(err, trigger.ErrTooManyStreams):
		return codes.ResourceExhausted, "rate_limited", "too many open event streams for this API key"
	case errors.Is(err, store.ErrNotFound):
		return codes.NotFound, "not_found", "not found"
	case errors.Is(err, auth.ErrUnavailable):
		return codes.Unavailable, "unavailable", "temporarily unavailable"
	}
	return codes.Internal, "internal", "internal error"
}

func (a *API) fail(ctx context.Context, err error) error {
	c, reason, msg := classify(err)
	if c == codes.Internal {
		a.d.Log.ErrorContext(ctx, "grpc request failed", slog.Any("error", err))
	}
	var retry time.Duration
	if c == codes.Unavailable {
		retry = time.Second
	}
	return statusErr(c, reason, msg, retry)
}

// ---- requests and responses

var idempotencyKeyRE = regexp.MustCompile(`^[A-Za-z0-9_.:-]{8,128}$`)

var channelNames = map[notifexv1.Channel]string{
	notifexv1.Channel_CHANNEL_EMAIL: "email", notifexv1.Channel_CHANNEL_SMS: "sms", notifexv1.Channel_CHANNEL_PUSH: "push",
	notifexv1.Channel_CHANNEL_SLACK: "slack", notifexv1.Channel_CHANNEL_OUTLOOK: "outlook", notifexv1.Channel_CHANNEL_WHATSAPP: "whatsapp",
	notifexv1.Channel_CHANNEL_WEBHOOK: "webhook",
}

var channelEnums = func() map[string]notifexv1.Channel {
	m := map[string]notifexv1.Channel{}
	for k, v := range channelNames {
		m[v] = k
	}
	return m
}()

var runStatuses = map[store.RunStatus]notifexv1.RunStatus{
	store.RunAccepted: notifexv1.RunStatus_RUN_STATUS_ACCEPTED, store.RunProcessing: notifexv1.RunStatus_RUN_STATUS_PROCESSING,
	store.RunCompleted: notifexv1.RunStatus_RUN_STATUS_COMPLETED, store.RunPartiallyFailed: notifexv1.RunStatus_RUN_STATUS_PARTIALLY_FAILED,
	store.RunFailed: notifexv1.RunStatus_RUN_STATUS_FAILED, store.RunCanceled: notifexv1.RunStatus_RUN_STATUS_CANCELED,
}

var notifStatuses = map[string]notifexv1.NotificationStatus{
	store.NotifQueued: notifexv1.NotificationStatus_NOTIFICATION_STATUS_QUEUED, store.NotifDeferred: notifexv1.NotificationStatus_NOTIFICATION_STATUS_DEFERRED,
	store.NotifSending: notifexv1.NotificationStatus_NOTIFICATION_STATUS_SENDING, store.NotifRetrying: notifexv1.NotificationStatus_NOTIFICATION_STATUS_RETRYING,
	store.NotifSent: notifexv1.NotificationStatus_NOTIFICATION_STATUS_SENT, store.NotifDelivered: notifexv1.NotificationStatus_NOTIFICATION_STATUS_DELIVERED,
	store.NotifSentUnconfirmed: notifexv1.NotificationStatus_NOTIFICATION_STATUS_SENT_UNCONFIRMED, store.NotifFailed: notifexv1.NotificationStatus_NOTIFICATION_STATUS_FAILED,
	store.NotifSuppressed: notifexv1.NotificationStatus_NOTIFICATION_STATUS_SUPPRESSED, store.NotifCanceled: notifexv1.NotificationStatus_NOTIFICATION_STATUS_CANCELED,
	store.NotifExpired: notifexv1.NotificationStatus_NOTIFICATION_STATUS_EXPIRED,
}

func toRequest(in *notifexv1.TriggerRequest) (trigger.Request, error) {
	req := trigger.Request{Workflow: in.GetWorkflow(), Source: "grpc"}
	for _, r := range in.GetRecipients() {
		req.Recipients = append(req.Recipients, trigger.Recipient{
			ID: r.GetId(), Email: r.GetEmail(), Phone: r.GetPhone(), PushTokens: r.GetPushTokens(),
			SlackUser: r.GetSlackUser(), WhatsApp: r.GetWhatsapp(), Locale: r.GetLocale(), Timezone: r.GetTimezone(),
		})
	}
	if in.GetPayload() != nil {
		req.Payload = in.GetPayload().AsMap()
	}
	if in.GetContext() != nil {
		req.Context = in.GetContext().AsMap()
	}
	for _, c := range in.GetChannels() {
		name, ok := channelNames[c]
		if !ok {
			return req, statusErr(codes.InvalidArgument, "validation_failed", fmt.Sprintf("channels: unknown channel %v", c), 0)
		}
		req.Channels = append(req.Channels, name)
	}
	if in.GetScheduleAt() != nil {
		if err := in.GetScheduleAt().CheckValid(); err != nil {
			return req, statusErr(codes.InvalidArgument, "validation_failed", "schedule_at: invalid timestamp", 0)
		}
		t := in.GetScheduleAt().AsTime()
		req.ScheduleAt = &t
	}
	if k := in.GetIdempotencyKey(); k != "" {
		if !idempotencyKeyRE.MatchString(k) {
			return req, statusErr(codes.InvalidArgument, "validation_failed", "idempotency_key must be 8-128 characters of letters, digits and _ . : -", 0)
		}
		req.IdempotencyKey = k
	}
	return req, nil
}

func refs(os []trigger.Outcome) []*notifexv1.NotificationRef {
	out := make([]*notifexv1.NotificationRef, len(os))
	for i, o := range os {
		r := &notifexv1.NotificationRef{Id: ids.Format(ids.Notification, o.ID), Channel: channelEnums[o.Channel],
			RecipientRef: o.RecipientRef, Status: notifStatuses[o.Status]}
		if o.ErrorCode != "" {
			r.Error = &notifexv1.Error{Code: o.ErrorCode, Message: o.ErrorMessage}
			if o.RetryAfter != nil {
				r.Error.RetryAfter = timestamppb.New(*o.RetryAfter)
			}
		}
		out[i] = r
	}
	return out
}

func (a *API) accept(ctx context.Context, p auth.Principal, in *notifexv1.TriggerRequest) (*notifexv1.TriggerResponse, error) {
	if ok, retry := a.d.Trigger.Allow(p.APIKeyID.String()); !ok {
		return nil, statusErr(codes.ResourceExhausted, "rate_limited", "trigger rate limit exceeded for this API key", retry)
	}
	req, err := toRequest(in)
	if err != nil {
		return nil, err
	}
	res, err := a.d.Triggers.Accept(ctx, p, req)
	if err != nil {
		return nil, a.fail(ctx, err)
	}
	return &notifexv1.TriggerResponse{RunId: ids.Format(ids.Run, res.Run.ID), Status: runStatuses[res.Run.Status], Notifications: refs(res.Notifications)}, nil
}

// Trigger implements notifexv1.NotifexServiceServer.
func (a *API) Trigger(ctx context.Context, in *notifexv1.TriggerRequest) (*notifexv1.TriggerResponse, error) {
	p := principalOf(ctx)
	if err := requireScope(p, "trigger"); err != nil {
		return nil, err
	}
	return a.accept(ctx, p, in)
}

// TriggerBatch implements notifexv1.NotifexServiceServer: each trigger
// succeeds or fails alone.
func (a *API) TriggerBatch(ctx context.Context, in *notifexv1.TriggerBatchRequest) (*notifexv1.TriggerBatchResponse, error) {
	p := principalOf(ctx)
	if err := requireScope(p, "trigger"); err != nil {
		return nil, err
	}
	n := len(in.GetTriggers())
	if n == 0 || n > MaxBatch {
		return nil, statusErr(codes.InvalidArgument, "validation_failed", fmt.Sprintf("triggers: 1-%d per batch", MaxBatch), 0)
	}
	out := &notifexv1.TriggerBatchResponse{Results: make([]*notifexv1.TriggerBatchResult, n)}
	for i, t := range in.GetTriggers() {
		res, err := a.accept(ctx, p, t)
		if err == nil {
			out.Results[i] = &notifexv1.TriggerBatchResult{Outcome: &notifexv1.TriggerBatchResult_Accepted{Accepted: res}}
			continue
		}
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err() //nolint:wrapcheck // gRPC status errors are returned as-is
		}
		e := &notifexv1.Error{Code: "internal", Message: "internal error"}
		if st, ok := status.FromError(err); ok {
			e.Message = st.Message()
			for _, d := range st.Details() {
				switch x := d.(type) {
				case *errdetails.ErrorInfo:
					e.Code = x.GetReason()
				case *errdetails.RetryInfo:
					e.RetryAfter = timestamppb.New(time.Now().Add(x.GetRetryDelay().AsDuration()))
				}
			}
		}
		out.Results[i] = &notifexv1.TriggerBatchResult{Outcome: &notifexv1.TriggerBatchResult_Error{Error: e}}
	}
	return out, nil
}

// GetRun implements notifexv1.NotifexServiceServer.
func (a *API) GetRun(ctx context.Context, in *notifexv1.GetRunRequest) (*notifexv1.GetRunResponse, error) {
	p := principalOf(ctx)
	if err := requireScope(p, "read"); err != nil {
		return nil, err
	}
	id, err := ids.Parse(ids.Run, in.GetRunId())
	if err != nil {
		return nil, statusErr(codes.NotFound, "not_found", "not found", 0)
	}
	v, err := a.d.Triggers.GetRun(ctx, p, id)
	if err != nil {
		return nil, a.fail(ctx, err)
	}
	c := v.Counts
	run := &notifexv1.Run{Id: ids.Format(ids.Run, v.Run.ID), Workflow: v.Run.WorkflowKey, Status: runStatuses[v.Run.Status],
		Source: v.Run.Source, CreatedAt: timestamppb.New(v.Run.CreatedAt), Notifications: refs(v.Notifications),
		Counts: &notifexv1.RunCounts{Total: i32(c.Total), Pending: i32(c.Pending), Sent: i32(c.Sent), Delivered: i32(c.Delivered),
			Failed: i32(c.Failed), Canceled: i32(c.Canceled), Other: i32(c.Other)}}
	if v.Run.ScheduleAt != nil {
		run.ScheduleAt = timestamppb.New(*v.Run.ScheduleAt)
	}
	if v.Run.TerminalAt != nil {
		run.TerminalAt = timestamppb.New(*v.Run.TerminalAt)
	}
	return &notifexv1.GetRunResponse{Run: run}, nil
}

// i32 narrows a count (bounded by a run's notifications) for the wire.
func i32(n int) int32 { return int32(min(n, 1<<30)) } //nolint:gosec // G115: bounded above

// GetNotification implements notifexv1.NotifexServiceServer.
func (a *API) GetNotification(ctx context.Context, in *notifexv1.GetNotificationRequest) (*notifexv1.GetNotificationResponse, error) {
	p := principalOf(ctx)
	if err := requireScope(p, "read"); err != nil {
		return nil, err
	}
	id, err := ids.Parse(ids.Notification, in.GetNotificationId())
	if err != nil {
		return nil, statusErr(codes.NotFound, "not_found", "not found", 0)
	}
	v, err := a.d.Triggers.GetNotification(ctx, p, id)
	if err != nil {
		return nil, a.fail(ctx, err)
	}
	n := v.Notification
	out := &notifexv1.Notification{Id: ids.Format(ids.Notification, n.ID), RunId: ids.Format(ids.Run, n.RunID),
		Channel: channelEnums[n.Channel], Status: notifStatuses[n.Status], RecipientMasked: n.RecipientMasked,
		Attempt: int32(min(n.Attempt, 1<<30)), PayloadExpired: n.PurgedAt != nil} //nolint:gosec // G115: bounded above
	if n.LastErrorCode != "" {
		out.LastError = &notifexv1.Error{Code: n.LastErrorCode, Message: n.LastError}
	}
	for _, e := range v.Events {
		out.Events = append(out.Events, eventPB(e))
	}
	return &notifexv1.GetNotificationResponse{Notification: out}, nil
}

func eventPB(e store.NotificationEvent) *notifexv1.NotificationEvent {
	ev := &notifexv1.NotificationEvent{Id: ids.Format(ids.NotificationEvent, e.ID), NotificationId: ids.Format(ids.Notification, e.NotificationID),
		Type: e.Type, At: timestamppb.New(e.CreatedAt)}
	if e.Detail != nil {
		if s, err := structpb.NewStruct(e.Detail); err == nil {
			ev.Detail = s
		}
	}
	return ev
}

// StreamNotificationEvents implements notifexv1.NotifexServiceServer: a
// run's or a notification's timeline events as they happen (ADR-016 §8).
func (a *API) StreamNotificationEvents(in *notifexv1.StreamNotificationEventsRequest, ss grpc.ServerStreamingServer[notifexv1.StreamNotificationEventsResponse]) error {
	ctx := ss.Context()
	p := principalOf(ctx)
	if err := requireScope(p, "read"); err != nil {
		return err
	}
	var t trigger.StreamTarget
	var err error
	notFound := statusErr(codes.NotFound, "not_found", "not found", 0)
	switch x := in.GetTarget().(type) {
	case *notifexv1.StreamNotificationEventsRequest_RunId:
		if t.RunID, err = ids.Parse(ids.Run, x.RunId); err != nil {
			return notFound
		}
	case *notifexv1.StreamNotificationEventsRequest_NotificationId:
		if t.NotificationID, err = ids.Parse(ids.Notification, x.NotificationId); err != nil {
			return notFound
		}
	default:
		return statusErr(codes.InvalidArgument, "validation_failed", "set run_id or notification_id", 0)
	}
	var after uuid.UUID
	if v := in.GetAfterEventId(); v != "" {
		if after, err = ids.Parse(ids.NotificationEvent, v); err != nil {
			return statusErr(codes.InvalidArgument, "validation_failed", "after_event_id is not a valid event id", 0)
		}
	}
	err = a.d.Triggers.StreamEvents(ctx, p, t, after, func(e store.NotificationEvent) error {
		return ss.Send(&notifexv1.StreamNotificationEventsResponse{Event: eventPB(e)})
	})
	if err == nil || errors.Is(err, context.Canceled) || status.Code(err) != codes.Unknown {
		return err
	}
	return a.fail(ctx, err)
}
