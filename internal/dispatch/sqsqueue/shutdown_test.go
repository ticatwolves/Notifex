package sqsqueue_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/dispatch"
	"github.com/ticatwolves/notifex/internal/dispatch/sqsqueue"
	"github.com/ticatwolves/notifex/internal/dispatch/sqsqueue/sqstest"
)

// newDrainQueue is a queue with a 60 s visibility (as deployed), so a message
// that isn't released can't reappear within any of these tests.
func newDrainQueue(t *testing.T, wait, drain time.Duration) (*sqsqueue.Queue, *sqs.Client, string, *prometheus.Registry) {
	t.Helper()
	c := sqstest.Client(t)
	prefix := sqstest.Prefix()
	require.NoError(t, sqsqueue.EnsureQueues(context.Background(), c, prefix, time.Minute, 5))
	reg := prometheus.NewRegistry()
	q := sqsqueue.New(c, sqsqueue.Options{Prefix: prefix, FairQueues: true, Visibility: time.Minute,
		Wait: wait, Concurrency: 4, Drain: drain, Metrics: reg})
	return q, c, prefix, reg
}

func queueURL(t *testing.T, c *sqs.Client, name string) string {
	t.Helper()
	out, err := c.GetQueueUrl(context.Background(), &sqs.GetQueueUrlInput{QueueName: aws.String(name)})
	require.NoError(t, err)
	return aws.ToString(out.QueueUrl)
}

// receiveNow is another consumer's short poll: what it gets is visible now.
func receiveNow(t *testing.T, c *sqs.Client, url string, within time.Duration) []types.Message {
	t.Helper()
	var got []types.Message
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		out, err := c.ReceiveMessage(context.Background(), &sqs.ReceiveMessageInput{
			QueueUrl: aws.String(url), MaxNumberOfMessages: 10, WaitTimeSeconds: 1,
			MessageSystemAttributeNames: []types.MessageSystemAttributeName{types.MessageSystemAttributeNameApproximateReceiveCount},
		})
		require.NoError(t, err)
		got = append(got, out.Messages...)
		if len(got) > 0 {
			return got
		}
	}
	return got
}

// TestShutdownReleasesMessagesFromTheInFlightPoll is the ADR-018 finding:
// a long poll that is in flight when SIGTERM arrives may still be handed
// messages. They must be released at once, not hidden for the visibility
// timeout, and must not be started.
func TestShutdownReleasesMessagesFromTheInFlightPoll(t *testing.T) {
	t.Parallel()
	q, c, prefix, reg := newDrainQueue(t, 5*time.Second, 5*time.Second)
	ctx := context.Background()
	msgs := []dispatch.OutboundMessage{{Envelope: env("email"), Delay: 2 * time.Second}, {Envelope: env("email"), Delay: 2 * time.Second}}
	require.NoError(t, q.Publish(ctx, msgs))

	var started atomic.Int32
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = q.Consume(cctx, "email", func(context.Context, dispatch.Delivery) { started.Add(1) })
	}()
	time.Sleep(500 * time.Millisecond) // the long poll is now waiting; the messages become visible at ~2 s
	cancel()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("Consume did not return after shutdown")
	}
	assert.Zero(t, started.Load(), "nothing received after the signal may be started")
	assert.InDelta(t, 2, counter(t, reg, "notifex_queue_released_total", "email"), 0)

	// Another consumer gets them now, not after the 60 s visibility timeout.
	got := receiveNow(t, c, queueURL(t, c, prefix+"email"), 5*time.Second)
	require.Len(t, got, 2)
	ids := map[string]bool{}
	for _, m := range got {
		var e dispatch.Envelope
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(m.Body)), &e))
		ids[e.NotificationID.String()] = true
		assert.Equal(t, "2", m.Attributes[string(types.MessageSystemAttributeNameApproximateReceiveCount)])
	}
	assert.True(t, ids[msgs[0].Envelope.NotificationID.String()] && ids[msgs[1].Envelope.NotificationID.String()])
}

// TestShutdownLetsRunningHandlersFinish: the signal stops receiving but does
// not cancel a handler that is mid-send; it finishes and acks.
func TestShutdownLetsRunningHandlersFinish(t *testing.T) {
	t.Parallel()
	q, c, prefix, _ := newDrainQueue(t, time.Second, 10*time.Second)
	ctx := context.Background()
	require.NoError(t, q.Publish(ctx, []dispatch.OutboundMessage{{Envelope: env("sms")}}))

	inHandler := make(chan struct{})
	var handlerErr, ackErr atomic.Value
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = q.Consume(cctx, "sms", func(hctx context.Context, d dispatch.Delivery) {
			close(inHandler)
			<-cctx.Done() // the signal arrives mid-send
			time.Sleep(time.Second)
			handlerErr.Store(errString(hctx.Err()))
			ackErr.Store(errString(d.Ack(hctx)))
		})
	}()
	select {
	case <-inHandler:
	case <-time.After(10 * time.Second):
		t.Fatal("message never delivered")
	}
	cancel()
	<-done
	assert.Equal(t, "", handlerErr.Load(), "handler context must outlive the signal until the drain deadline")
	assert.Equal(t, "", ackErr.Load())
	assert.Empty(t, receiveNow(t, c, queueURL(t, c, prefix+"sms"), 2*time.Second), "acked message must be gone")
}

// TestDrainDeadlineCancelsHandlers: a handler that outlives the drain
// deadline sees its context cancelled, counted from the signal.
func TestDrainDeadlineCancelsHandlers(t *testing.T) {
	t.Parallel()
	q, _, _, _ := newDrainQueue(t, time.Second, time.Second)
	ctx := context.Background()
	require.NoError(t, q.Publish(ctx, []dispatch.OutboundMessage{{Envelope: env("webhook")}}))

	inHandler := make(chan struct{})
	var cancelledAfter atomic.Int64
	cctx, cancel := context.WithCancel(ctx)
	var signalled time.Time
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = q.Consume(cctx, "webhook", func(hctx context.Context, _ dispatch.Delivery) {
			close(inHandler)
			select {
			case <-hctx.Done():
				cancelledAfter.Store(int64(time.Since(signalled)))
			case <-time.After(20 * time.Second):
			}
		})
	}()
	select {
	case <-inHandler:
	case <-time.After(10 * time.Second):
		t.Fatal("message never delivered")
	}
	signalled = time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Consume did not return after the drain deadline")
	}
	got := time.Duration(cancelledAfter.Load())
	assert.GreaterOrEqual(t, got, 900*time.Millisecond)
	assert.Less(t, got, 3*time.Second)
}

// TestDeferRepublishesUnchanged: a deferred delivery comes back with the
// same attempt and EnqueuedAt, as a fresh message (receive count 1), so
// deferring never walks a message towards the DLQ (ADR-019 §3).
func TestDeferRepublishesUnchanged(t *testing.T) {
	t.Parallel()
	q, c, prefix, reg := newDrainQueue(t, time.Second, time.Second)
	ctx := context.Background()
	e := env("push")
	e.Attempt = 3
	require.NoError(t, q.Publish(ctx, []dispatch.OutboundMessage{{Envelope: e}}))

	deferred := make(chan struct{})
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var once atomic.Bool
		_ = q.Consume(cctx, "push", func(hctx context.Context, d dispatch.Delivery) {
			if once.CompareAndSwap(false, true) {
				require.NoError(t, d.Defer(hctx, time.Second))
				close(deferred)
				<-cctx.Done()
			}
		})
	}()
	<-deferred
	cancel()
	<-done
	assert.InDelta(t, 1, counter(t, reg, "notifex_queue_deferred_total", "push"), 0)

	got := receiveNow(t, c, queueURL(t, c, prefix+"push"), 5*time.Second)
	require.Len(t, got, 1)
	var back dispatch.Envelope
	require.NoError(t, json.Unmarshal([]byte(aws.ToString(got[0].Body)), &back))
	assert.Equal(t, e.NotificationID, back.NotificationID)
	assert.Equal(t, 3, back.Attempt)
	assert.True(t, e.EnqueuedAt.Equal(back.EnqueuedAt))
	assert.Equal(t, "1", got[0].Attributes[string(types.MessageSystemAttributeNameApproximateReceiveCount)])
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// counter reads a channel-labelled counter from reg.
func counter(t *testing.T, reg *prometheus.Registry, name, channel string) float64 {
	t.Helper()
	mfs, err := reg.Gather()
	require.NoError(t, err)
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "channel" && l.GetValue() == channel {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	return 0
}
