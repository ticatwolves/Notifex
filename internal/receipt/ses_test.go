package receipt_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/dispatch/sqsqueue"
	"github.com/ticatwolves/notifex/internal/dispatch/sqsqueue/sqstest"
	"github.com/ticatwolves/notifex/internal/receipt"
	"github.com/ticatwolves/notifex/internal/store"
)

func sesEvent(eventType string, tid store.TenantID, nid uuid.UUID, extra string) string {
	tags := fmt.Sprintf(`{"notification_id":[%q],"tenant_id":[%q],"ses:configuration-set":["notifex-local-events"]}`, nid, tid)
	return fmt.Sprintf(`{"eventType":%q,"mail":{"messageId":"0109-%s","timestamp":"2026-11-28T10:00:00Z","source":"n@mail.notifex.test","destination":["user@example.com"],"tags":%s}%s}`,
		eventType, nid.String(), tags, extra)
}

func snsWrap(msg string) string {
	b, _ := json.Marshal(map[string]string{"Type": "Notification", "MessageId": uuid.NewString(), "Message": msg})
	return string(b)
}

func TestParseSES(t *testing.T) {
	t.Parallel()
	tid, nid := store.TenantID(uuid.Must(uuid.NewV7())), uuid.Must(uuid.NewV7())
	cases := []struct {
		name, body string
		typ, code  string
		ok         bool
		err        error
	}{
		{"delivery via SNS", snsWrap(sesEvent("Delivery", tid, nid, `,"delivery":{"timestamp":"2026-11-28T10:00:02Z"}`)), store.ReceiptDelivered, "", true, nil},
		{"delivery raw", sesEvent("Delivery", tid, nid, ""), store.ReceiptDelivered, "", true, nil},
		{"permanent bounce", sesEvent("Bounce", tid, nid, `,"bounce":{"bounceType":"Permanent","bounceSubType":"General","feedbackId":"f1","timestamp":"2026-11-28T10:00:03Z"}`), store.ReceiptBounced, "bounced", true, nil},
		{"suppressed", sesEvent("Bounce", tid, nid, `,"bounce":{"bounceType":"Permanent","bounceSubType":"Suppressed","feedbackId":"f2","timestamp":"2026-11-28T10:00:03Z"}`), store.ReceiptBounced, "suppressed_address", true, nil},
		{"transient bounce", sesEvent("Bounce", tid, nid, `,"bounce":{"bounceType":"Transient","bounceSubType":"MailboxFull","feedbackId":"f3","timestamp":"2026-11-28T10:00:03Z"}`), store.ReceiptSoftBounced, "", true, nil},
		{"complaint", sesEvent("Complaint", tid, nid, `,"complaint":{"feedbackId":"f4","timestamp":"2026-11-28T11:00:00Z"}`), store.ReceiptComplained, "", true, nil},
		{"reject", sesEvent("Reject", tid, nid, `,"reject":{"reason":"Bad content"}`), store.ReceiptBounced, "rejected", true, nil},
		{"open", sesEvent("Open", tid, nid, `,"open":{"timestamp":"2026-11-28T12:00:00Z"}`), store.ReceiptOpened, "", true, nil},
		{"click is untracked", sesEvent("Click", tid, nid, ""), "", "", false, nil},
		{"no tags: not ours", `{"eventType":"Delivery","mail":{"messageId":"m1","timestamp":"2026-11-28T10:00:00Z","tags":{}}}`, "", "", false, receipt.ErrNotOurs},
		{"bad tenant tag", `{"eventType":"Delivery","mail":{"messageId":"m1","tags":{"notification_id":["` + nid.String() + `"],"tenant_id":["nope"]}}}`, "", "", false, receipt.ErrNotOurs},
		{"not json", `nope`, "", "", false, receipt.ErrMalformed},
		{"no message id", `{"eventType":"Delivery","mail":{}}`, "", "", false, receipt.ErrMalformed},
	}
	for _, c := range cases {
		gotT, e, ok, err := receipt.ParseSES([]byte(c.body))
		if c.err != nil {
			require.ErrorIs(t, err, c.err, c.name)
			continue
		}
		require.NoError(t, err, c.name)
		assert.Equal(t, c.ok, ok, c.name)
		if !ok {
			continue
		}
		assert.Equal(t, tid, gotT, c.name)
		assert.Equal(t, nid, e.NotificationID, c.name)
		assert.Equal(t, c.typ, e.Type, c.name)
		assert.Equal(t, c.code, e.Code, c.name)
		assert.Equal(t, "ses", e.Provider)
		assert.NotEmpty(t, e.VendorEventID)
	}
	// Distinct events of one message get distinct dedupe keys.
	_, d, _, _ := receipt.ParseSES([]byte(sesEvent("Delivery", tid, nid, "")))
	_, o1, _, _ := receipt.ParseSES([]byte(sesEvent("Open", tid, nid, `,"open":{"timestamp":"2026-11-28T12:00:00Z"}`)))
	_, o2, _, _ := receipt.ParseSES([]byte(sesEvent("Open", tid, nid, `,"open":{"timestamp":"2026-11-28T12:05:00Z"}`)))
	assert.NotEqual(t, d.VendorEventID, o1.VendorEventID)
	assert.NotEqual(t, o1.VendorEventID, o2.VendorEventID, "each open is its own event")
}

// TestSESConsumerOverElasticMQ: platform SES events from the receipts queue
// mark notifications delivered once, even when SNS/SQS deliver an event
// twice; foreign tags never apply; malformed bodies are left for the DLQ.
func TestSESConsumerOverElasticMQ(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	tid := e.tenant(t)
	other := e.tenant(t)
	n := e.notif(t, tid, "email", "platform", "delivered", store.NotifSent)
	foreign := e.notif(t, other, "email", "platform", "delivered", store.NotifSent)

	c := sqstest.Client(t)
	name := sqstest.Prefix() + "receipts-ses"
	require.NoError(t, sqsqueue.EnsureRawQueue(ctx, c, name, 2*time.Second, 2))
	u, err := c.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String(name)})
	require.NoError(t, err)
	delivered := snsWrap(sesEvent("Delivery", tid, n.ID, `,"delivery":{"timestamp":"2026-11-28T10:00:02Z"}`))
	for _, body := range []string{
		delivered, delivered, // SNS at-least-once
		snsWrap(sesEvent("Delivery", tid, foreign.ID, "")), // tenant tag doesn't own it
		`not an ses event`,
	} {
		_, err := c.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: u.QueueUrl, MessageBody: aws.String(body)})
		require.NoError(t, err)
	}

	consumer := receipt.NewSESConsumer(sqsqueue.NewRawConsumer(c, name, sqsqueue.RawOptions{Wait: time.Second, Visibility: 2 * time.Second}), e.svc, quiet)
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- consumer.Start(cctx) }()
	defer func() { cancel(); require.NoError(t, <-done) }()

	require.Eventually(t, func() bool { return e.get(t, tid, n.ID).Status == store.NotifDelivered }, 20*time.Second, 100*time.Millisecond)
	assert.Equal(t, 1, e.usage(t, n.ID), "platform email bills on delivery, once")
	assert.Equal(t, store.NotifSent, e.get(t, other, foreign.ID).Status, "a tag naming another tenant's notification never applies")

	dlq, err := c.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String(name + "-dlq")})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		out, err := c.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: dlq.QueueUrl, WaitTimeSeconds: 1})
		return err == nil && len(out.Messages) == 1 && aws.ToString(out.Messages[0].Body) == "not an ses event"
	}, 25*time.Second, 200*time.Millisecond, "malformed bodies end in the DLQ")
}
