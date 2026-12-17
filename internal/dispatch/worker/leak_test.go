package worker_test

// Security sweep (ADR-019 slice 9): known canary values for every kind of
// sensitive input go through the real accept → queue → dispatch path, with
// a vendor that fails once and echoes its input back in the error, and must
// never appear in a log line or a queue message: not recipients (at most
// masked, observability.MaskEmail/MaskPhone), payloads, rendered content
// or credential secrets.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/channel"
	"github.com/ticatwolves/notifex/internal/config"
	"github.com/ticatwolves/notifex/internal/credential"
	"github.com/ticatwolves/notifex/internal/dispatch"
	"github.com/ticatwolves/notifex/internal/dispatch/sqsqueue"
	"github.com/ticatwolves/notifex/internal/dispatch/sqsqueue/sqstest"
	"github.com/ticatwolves/notifex/internal/observability"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/trigger"
	"github.com/ticatwolves/notifex/internal/workflow"
)

// syncBuffer is a log sink safe for concurrent writers.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// canaries are unique per test run, so a match can only come from this test.
type canaries struct {
	email, phone, whatsapp, slackUser, payload, nested, webhookSecret string
}

func newCanaries() canaries {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	return canaries{
		email:     "canary." + id + "@leak-check.example",
		phone:     "+9199" + fmt.Sprintf("%08d", int(b[0])<<16|int(b[1])<<8|int(b[2]))[:8],
		whatsapp:  "+9198" + fmt.Sprintf("%08d", int(b[3])<<16|int(b[4])<<8|int(b[5]))[:8],
		slackUser: "U" + strings.ToUpper(id),
		payload:   "PAYLOAD-CANARY-" + id,
		nested:    "NESTED-CANARY-" + id,
	}
}

// all returns the values that must never appear unmasked.
func (c canaries) all() map[string]string {
	m := map[string]string{
		"recipient email": c.email, "email local part": strings.SplitN(c.email, "@", 2)[0],
		"recipient phone": c.phone, "phone digits": strings.TrimPrefix(c.phone, "+"),
		"payload value": c.payload, "nested payload value": c.nested,
	}
	if c.webhookSecret != "" {
		m["webhook signing secret"] = c.webhookSecret
	}
	return m
}

func debugLogger(w *syncBuffer) *slog.Logger {
	return observability.NewLogger(config.Config{Service: "leak-check", Env: "test", LogLevel: slog.LevelDebug, LogFormat: "json"}, w)
}

// leakWorld: sms, email and webhook actions whose templates render the
// payload; the webhook credential's generated signing secret is a canary.
func leakWorld(t *testing.T, logs *syncBuffer) (*h, canaries) {
	t.Helper()
	x := newHLog(t, debugLogger(logs))
	c := newCanaries()
	x.action("sms", workflow.Content{Text: sp("Code {{payload.code}} {{payload.card.number}}")})
	x.action("email", workflow.Content{Subject: sp("Code {{payload.code}}"), Text: sp("Card {{payload.card.number}}")})
	x.action("webhook", workflow.Content{Body: map[string]any{"code": "{{payload.code}}", "card": "{{payload.card.number}}"}})
	_, secret, err := x.creds.Create(context.Background(), x.owner, credential.CreateInput{Channel: "webhook", Provider: "signing", Name: "hooks",
		Config: map[string]any{"url": "https://hooks.leak-check.test/notifex"}})
	require.NoError(t, err)
	require.NotEmpty(t, secret, "the signing secret is generated and returned once")
	c.webhookSecret = secret
	x.activate()
	return x, c
}

func (c canaries) request() trigger.Request {
	return trigger.Request{Workflow: "order", Source: "rest",
		Recipients: []trigger.Recipient{{ID: "r1", Email: c.email, Phone: c.phone}},
		Payload:    map[string]any{"code": c.payload, "card": map[string]any{"number": c.nested}}}
}

func assertNoCanary(t *testing.T, where, text string, c canaries) {
	t.Helper()
	for what, v := range c.all() {
		assert.NotContains(t, text, v, "%s leaked into %s", what, where)
	}
}

// TestNoSensitiveValuesInLogs runs accept, a failed first send whose vendor
// error echoes the rendered message and recipient, a retry, success, and a
// rejected trigger, all at debug level.
func TestNoSensitiveValuesInLogs(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	x, c := leakWorld(t, logs)
	ctx := context.Background()

	first := map[string]bool{}
	var mu sync.Mutex
	x.mock.Outcome = func(m channel.Message, _ int) (channel.Result, error) {
		mu.Lock()
		defer mu.Unlock()
		if !first[m.Channel] {
			first[m.Channel] = true
			// What real vendors do: echo the input in the error text.
			echo := fmt.Sprintf("rejected %s for %s %s: %s", m.Channel, c.email, c.phone, c.payload)
			return channel.Result{}, &channel.SendError{Code: "vendor_unavailable", Message: echo, Retryable: true}
		}
		return channel.Result{VendorMessageID: "pm-" + m.Channel}, nil
	}

	res, err := x.svc.Accept(ctx, x.prod, c.request())
	require.NoError(t, err)
	require.Len(t, res.Notifications, 3)
	for _, ch := range []string{"sms", "email", "webhook"} {
		require.Equal(t, 1, x.drain(x.w, ch))
		o := x.only(res.Notifications, ch)
		require.Equal(t, store.NotifRetrying, x.get(o.ID).Status, ch)
		x.redeliver(o.ID, ch, 2)
		x.drain(x.w, ch)
		require.Equal(t, store.NotifSent, x.get(o.ID).Status, ch)
	}

	// Invalid recipients: refused per recipient (the run is still accepted),
	// and the invalid values must not be logged on the way.
	bad := c.request()
	bad.Recipients = []trigger.Recipient{{Email: "not-an-address-" + c.payload, Phone: c.phone + "999999"}}
	_, _ = x.svc.Accept(ctx, x.prod, bad)

	out := logs.String()
	// The failure records were captured (else the check proves nothing): one
	// "retrying" line per channel, carrying the vendor's code, not its text.
	for _, o := range res.Notifications {
		assert.Contains(t, out, o.ID.String(), "the %s failure was logged", o.Channel)
	}
	assert.Equal(t, 3, strings.Count(out, `"code":"vendor_unavailable"`))
	assertNoCanary(t, "the logs", out, c)
}

// TestQueueMessagesCarryIDsOnly reads the raw SQS messages (ElasticMQ) a
// trigger publishes: the body has exactly the envelope's ID fields, and no
// sensitive value is in the body or any message attribute.
func TestQueueMessagesCarryIDsOnly(t *testing.T) {
	t.Parallel()
	logs := &syncBuffer{}
	x, c := leakWorld(t, logs)
	ctx := context.Background()
	cl := sqstest.Client(t)
	prefix := sqstest.Prefix()
	require.NoError(t, sqsqueue.EnsureQueues(ctx, cl, prefix, 30*time.Second, 5))
	q := sqsqueue.New(cl, sqsqueue.Options{Prefix: prefix, FairQueues: true, Wait: time.Second, Concurrency: 4})
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	svc := trigger.NewService(x.st, x.ten, x.creds, x.cipher, dispatch.OutboxPublisher{Q: q},
		trigger.Config{RecipientHashKey: key, PlatformSMSDailyCap: 1_000_000}, x.log, nil)
	res, err := svc.Accept(ctx, x.prod, c.request())
	require.NoError(t, err)
	require.Len(t, res.Notifications, 3)

	allowed := []string{"attempt", "channel", "enqueued_at", "notification_id", "run_id", "tenant_id", "traceparent", "v"}
	for _, ch := range []string{"sms", "email", "webhook"} {
		u, err := cl.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String(q.QueueName(ch))})
		require.NoError(t, err)
		out, err := cl.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: u.QueueUrl, MaxNumberOfMessages: 10, WaitTimeSeconds: 2,
			MessageAttributeNames: []string{"All"}, MessageSystemAttributeNames: nil})
		require.NoError(t, err)
		require.Len(t, out.Messages, 1, ch)
		m := out.Messages[0]
		body := aws.ToString(m.Body)
		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(body), &fields), ch)
		for k := range fields {
			assert.True(t, slices.Contains(allowed, k), "%s: unexpected envelope field %q", ch, k)
		}
		assertNoCanary(t, ch+" message body", body, c)
		for name, a := range m.MessageAttributes {
			assertNoCanary(t, ch+" message attribute "+name, name+"="+aws.ToString(a.StringValue)+string(a.BinaryValue), c)
		}
	}
	assertNoCanary(t, "the logs", logs.String(), c)
}
