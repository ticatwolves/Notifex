package receipt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/store"
)

// ErrNotOurs means a well-formed SES event without Notifex's tags (another
// sender on the configuration set, or a test message): acknowledged and
// counted, never applied.
var ErrNotOurs = errors.New("receipt: event without notifex tags")

// ErrMalformed means the body isn't an SES event; it's left for the DLQ.
var ErrMalformed = errors.New("receipt: malformed SES event")

type snsEnvelope struct {
	Type    string `json:"Type"`
	Message string `json:"Message"`
}

type sesEvent struct {
	EventType        string `json:"eventType"`
	NotificationType string `json:"notificationType"` // identity notifications use this name
	Mail             struct {
		MessageID string              `json:"messageId"`
		Timestamp time.Time           `json:"timestamp"`
		Tags      map[string][]string `json:"tags"`
	} `json:"mail"`
	Bounce *struct {
		BounceType    string    `json:"bounceType"`
		BounceSubType string    `json:"bounceSubType"`
		FeedbackID    string    `json:"feedbackId"`
		Timestamp     time.Time `json:"timestamp"`
	} `json:"bounce"`
	Complaint *struct {
		FeedbackID string    `json:"feedbackId"`
		Timestamp  time.Time `json:"timestamp"`
	} `json:"complaint"`
	Delivery *struct {
		Timestamp time.Time `json:"timestamp"`
	} `json:"delivery"`
	Open *struct {
		Timestamp time.Time `json:"timestamp"`
	} `json:"open"`
	DeliveryDelay *struct {
		Timestamp time.Time `json:"timestamp"`
	} `json:"deliveryDelay"`
}

// ParseSES turns an SES event (raw, or wrapped in an SNS notification) into
// a receipt and the tenant from the `tenant_id` tag the dispatcher set. It
// returns ErrNotOurs for events without our tags, and (zero, nil-tenant,
// nil) with ok=false for event types Notifex doesn't track (clicks,
// subscriptions).
func ParseSES(body []byte) (tid store.TenantID, e Event, ok bool, err error) {
	raw := body
	var env snsEnvelope
	if json.Unmarshal(body, &env) == nil && env.Type == "Notification" && env.Message != "" {
		raw = []byte(env.Message)
	}
	var ev sesEvent
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&ev); err != nil {
		return tid, e, false, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	typ := ev.EventType
	if typ == "" {
		typ = ev.NotificationType
	}
	if typ == "" || ev.Mail.MessageID == "" {
		return tid, e, false, ErrMalformed
	}
	nid, err1 := uuid.Parse(first(ev.Mail.Tags["notification_id"]))
	tenant, err2 := uuid.Parse(first(ev.Mail.Tags["tenant_id"]))
	if err1 != nil || err2 != nil || nid == uuid.Nil || tenant == uuid.Nil {
		return tid, e, false, ErrNotOurs
	}
	e = Event{Provider: "ses", NotificationID: nid, OccurredAt: ev.Mail.Timestamp}
	id := ev.Mail.MessageID + ":" + typ
	switch typ {
	case "Delivery":
		e.Type = store.ReceiptDelivered
		if ev.Delivery != nil {
			e.OccurredAt = ev.Delivery.Timestamp
		}
	case "Bounce":
		if ev.Bounce == nil {
			return tid, e, false, ErrMalformed
		}
		e.OccurredAt, id = ev.Bounce.Timestamp, id+":"+ev.Bounce.FeedbackID
		if ev.Bounce.BounceType == "Permanent" {
			e.Type, e.Code = store.ReceiptBounced, "bounced"
			if ev.Bounce.BounceSubType == "Suppressed" || ev.Bounce.BounceSubType == "OnAccountSuppressionList" {
				e.Code = "suppressed_address"
			}
		} else {
			e.Type = store.ReceiptSoftBounced
		}
	case "Complaint":
		e.Type = store.ReceiptComplained
		if ev.Complaint != nil {
			e.OccurredAt, id = ev.Complaint.Timestamp, id+":"+ev.Complaint.FeedbackID
		}
	case "Reject", "Rendering Failure":
		e.Type, e.Code = store.ReceiptBounced, "rejected"
	case "DeliveryDelay":
		e.Type = store.ReceiptDeferred
		if ev.DeliveryDelay != nil {
			e.OccurredAt, id = ev.DeliveryDelay.Timestamp, id+":"+ev.DeliveryDelay.Timestamp.Format(time.RFC3339Nano)
		}
	case "Send":
		e.Type = store.ReceiptSent
	case "Open":
		e.Type = store.ReceiptOpened
		if ev.Open != nil {
			e.OccurredAt, id = ev.Open.Timestamp, id+":"+ev.Open.Timestamp.Format(time.RFC3339Nano)
		}
	default: // Click, Subscription, …
		return tid, e, false, nil
	}
	if len(id) > 256 {
		id = id[:256]
	}
	e.VendorEventID = strings.TrimSuffix(id, ":")
	return store.TenantID(tenant), e, true, nil
}

func first(ss []string) string {
	if len(ss) == 0 {
		return ""
	}
	return ss[0]
}

// RawConsumer is the queue seam for non-dispatch queues (sqsqueue.RawConsumer).
type RawConsumer interface {
	Consume(ctx context.Context, h func(ctx context.Context, body []byte) error) error
}

// SESConsumer applies platform SES events from the receipts queue
// (ADR-015 §2). It is a lifecycle.Component.
type SESConsumer struct {
	q   RawConsumer
	svc *Service
	log *slog.Logger
}

// NewSESConsumer builds the consumer.
func NewSESConsumer(q RawConsumer, svc *Service, log *slog.Logger) *SESConsumer {
	return &SESConsumer{q: q, svc: svc, log: log}
}

// Name implements lifecycle.Component.
func (c *SESConsumer) Name() string { return "receipts-ses" }

// Start implements lifecycle.Component.
func (c *SESConsumer) Start(ctx context.Context) error {
	return c.q.Consume(ctx, c.Handle)
}

// Stop implements lifecycle.Component (the consumer stops with its context).
func (c *SESConsumer) Stop(context.Context) error { return nil }

// Handle applies one queue message. Malformed bodies are left for the DLQ;
// events that aren't ours, or that Notifex doesn't track, are acknowledged.
func (c *SESConsumer) Handle(ctx context.Context, body []byte) error {
	tid, e, ok, err := ParseSES(body)
	switch {
	case errors.Is(err, ErrNotOurs):
		c.svc.mReceipts.WithLabelValues("ses", "unknown", "not_ours").Inc()
		return nil
	case err != nil:
		c.svc.mReceipts.WithLabelValues("ses", "unknown", "malformed").Inc()
		return err
	case !ok:
		return nil
	}
	if _, err := c.svc.Ingest(ctx, tid, e); err != nil {
		if errors.Is(err, ErrInvalid) {
			c.log.WarnContext(ctx, "invalid SES receipt dropped", slog.Any("error", err))
			return nil
		}
		return err
	}
	return nil
}
