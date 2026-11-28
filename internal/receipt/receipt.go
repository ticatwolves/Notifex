// Package receipt applies vendor delivery receipts to notifications
// (ADR-015 §1): dedupe, a monotonic state machine, billing on delivery in
// the same transaction, parking receipts that arrive before `sent`, and
// sender-reputation counters for platform email.
package receipt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/ticatwolves/notifex/internal/store"
)

// ParkFor is how long a parked receipt is retried before it is dropped.
const ParkFor = time.Hour

// Event is a normalized vendor receipt. The tenant is never part of it: it
// comes from the ingestion path (the callback's credential, or the platform
// SES tag the dispatcher set).
type Event struct {
	Provider       string // ses, sendgrid, twilio, whatsapp
	VendorEventID  string // the vendor's id for this event (dedupe key)
	NotificationID uuid.UUID
	Type           string // store.Receipt*
	Code           string // normalized failure code for bounces
	OccurredAt     time.Time
}

var validTypes = map[string]bool{
	store.ReceiptDelivered: true, store.ReceiptBounced: true, store.ReceiptComplained: true, store.ReceiptSoftBounced: true,
	store.ReceiptDeferred: true, store.ReceiptSent: true, store.ReceiptOpened: true, store.ReceiptRead: true,
}

var validProviders = map[string]bool{"ses": true, "sendgrid": true, "twilio": true, "whatsapp": true}

// ErrInvalid means the event is malformed (a caller bug, not vendor input to
// retry).
var ErrInvalid = errors.New("receipt: invalid event")

// Action is what a receipt does to a notification.
type Action int

// Actions.
const (
	// Park: the notification hasn't reached `sent` yet; retry later.
	Park Action = iota
	// Transition: change the status (Decision.To).
	Transition
	// EventOnly: record a timeline event; the status stays.
	EventOnly
	// Ignore: nothing to do (a duplicate or superseded signal).
	Ignore
)

// Decision is the outcome of Decide.
type Decision struct {
	Action Action
	To     string // for Transition
}

// Decide is the ADR-015 §1 state machine: pure, so every (status, receipt)
// pair is tested. Statuses never move backwards: `delivered` is final for
// receipts, and a bounce never overrides it.
func Decide(status, receipt string) Decision {
	switch status {
	case store.NotifQueued, store.NotifDeferred, store.NotifSending, store.NotifRetrying:
		// The vendor answered before the dispatcher recorded `sent` (or a retry
		// is pending after an attempt that actually went through).
		switch receipt {
		case store.ReceiptDelivered, store.ReceiptBounced:
			return Decision{Action: Park}
		}
		return Decision{Action: EventOnly}
	case store.NotifSent, store.NotifSentUnconfirmed:
		switch receipt {
		case store.ReceiptDelivered:
			return Decision{Action: Transition, To: store.NotifDelivered}
		case store.ReceiptBounced:
			return Decision{Action: Transition, To: store.NotifFailed}
		case store.ReceiptSent:
			return Decision{Action: Ignore}
		}
		return Decision{Action: EventOnly}
	case store.NotifDelivered:
		switch receipt {
		case store.ReceiptDelivered, store.ReceiptSent:
			return Decision{Action: Ignore}
		}
		// A late bounce, a complaint, an open or a read: timeline only.
		return Decision{Action: EventOnly}
	default: // failed, expired, canceled, suppressed: terminal before any receipt
		if receipt == store.ReceiptSent {
			return Decision{Action: Ignore}
		}
		return Decision{Action: EventOnly}
	}
}

// Billable reports whether reaching status bills a notification with basis
// (ADR-007).
func Billable(basis, status string) bool {
	switch basis {
	case "sent":
		return status == store.NotifSent || status == store.NotifDelivered
	case "delivered":
		return status == store.NotifDelivered
	}
	return false
}

// Service ingests receipts.
type Service struct {
	st  store.Store
	log *slog.Logger
	now func() time.Time

	mReceipts *prometheus.CounterVec
}

// New builds a receipt service.
func New(st store.Store, log *slog.Logger, reg prometheus.Registerer) *Service {
	s := &Service{st: st, log: log, now: time.Now,
		mReceipts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "notifex_receipts_total", Help: "Delivery receipts by provider, type and outcome.",
		}, []string{"provider", "type", "outcome"}),
	}
	if reg != nil {
		reg.MustRegister(s.mReceipts)
	}
	return s
}

// SetClock overrides the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// Ingest dedupes and applies one receipt for tenant tid. It returns the
// receipt's state: applied, parked, ignored, dropped, or "duplicate".
func (s *Service) Ingest(ctx context.Context, tid store.TenantID, e Event) (string, error) {
	if !validTypes[e.Type] || !validProviders[e.Provider] || e.VendorEventID == "" || len(e.VendorEventID) > 256 ||
		e.NotificationID == uuid.Nil || len(e.Code) > 64 {
		return "", ErrInvalid
	}
	now := s.now().UTC()
	if e.OccurredAt.IsZero() {
		e.OccurredAt = now
	}
	ve := store.VendorEvent{ID: uuid.Must(uuid.NewV7()), TenantID: tid, Provider: e.Provider, VendorEventID: e.VendorEventID,
		NotificationID: e.NotificationID, Type: e.Type, Code: e.Code, OccurredAt: e.OccurredAt,
		State: store.VendorEventParked, ReceivedAt: now}
	return s.apply(ctx, ve, true)
}

// ReplayParked re-applies parked receipts and drops those parked longer than
// ParkFor (the scheduler runs it every minute). It works across tenants.
func (s *Service) ReplayParked(ctx context.Context, limit int) (applied, dropped int, err error) {
	now := s.now().UTC()
	dropped, err = s.st.VendorEvents().DropParkedBefore(ctx, now.Add(-ParkFor), now, 10_000)
	if err != nil {
		return 0, 0, fmt.Errorf("receipt: drop parked: %w", err)
	}
	if dropped > 0 {
		s.mReceipts.WithLabelValues("any", "any", "dropped_parked").Add(float64(dropped))
		s.log.WarnContext(ctx, "parked receipts dropped after an hour", slog.Int("count", dropped))
	}
	parked, err := s.st.VendorEvents().Parked(ctx, now.Add(-ParkFor), limit)
	if err != nil {
		return 0, dropped, fmt.Errorf("receipt: list parked: %w", err)
	}
	for _, ve := range parked {
		state, err := s.apply(ctx, ve, false)
		if err != nil {
			return applied, dropped, err
		}
		if state == store.VendorEventApplied {
			applied++
		}
	}
	return applied, dropped, nil
}

// apply records (insert=true) or re-takes (insert=false) a receipt and
// applies it in one transaction. A new receipt is invisible to the replay
// job until this transaction commits with its final state, and a replay
// locks the parked row first, so a receipt is never applied twice.
func (s *Service) apply(ctx context.Context, ve store.VendorEvent, insert bool) (string, error) {
	tid := ve.TenantID
	state := ""
	err := s.st.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
		now := s.now().UTC()
		if insert {
			ok, err := tx.VendorEvents().Insert(ctx, tid, ve)
			if err != nil {
				return err
			}
			if !ok {
				state = "duplicate"
				return nil
			}
		} else {
			ok, err := tx.VendorEvents().LockParked(ctx, tid, ve.ID)
			if err != nil {
				return err
			}
			if !ok {
				state = "busy"
				return nil
			}
		}
		n, err := tx.Notifications().Get(ctx, tid, ve.NotificationID)
		if errors.Is(err, store.ErrNotFound) {
			// Unknown, or another tenant's notification: never applied.
			state = store.VendorEventDropped
			return tx.VendorEvents().SetState(ctx, tid, ve.ID, state, now)
		}
		if err != nil {
			return err
		}
		d := Decide(n.Status, ve.Type)
		switch d.Action {
		case Park:
			state = store.VendorEventParked
			return tx.VendorEvents().SetState(ctx, tid, ve.ID, state, now)
		case Ignore:
			state = store.VendorEventIgnored
			return tx.VendorEvents().SetState(ctx, tid, ve.ID, state, now)
		case Transition:
			change := store.NotificationChange{Status: &d.To, TerminalAt: &now}
			if d.To == store.NotifFailed {
				code := ve.Code
				if code == "" {
					code = "bounced"
				}
				msg := "the vendor reported the message as undeliverable"
				change.LastErrorCode, change.LastError = &code, &msg
			}
			ok, err := tx.Notifications().Update(ctx, tid, n.ID, []string{n.Status}, change, now)
			if err != nil {
				return err
			}
			if !ok { // the status moved under us: try again later
				state = store.VendorEventParked
				return tx.VendorEvents().SetState(ctx, tid, ve.ID, state, now)
			}
			if Billable(n.BillingBasis, d.To) {
				if _, err := tx.Usage().Record(ctx, tid, store.UsageRecord{NotificationID: n.ID, Channel: n.Channel,
					CredentialMode: n.CredentialMode, BillingBasis: n.BillingBasis, BillableAt: now}); err != nil {
					return err
				}
			}
		}
		// Transition and EventOnly: timeline event and reputation counters.
		if err := tx.Events().Append(ctx, tid, []store.NotificationEvent{{
			ID: uuid.Must(uuid.NewV7()), NotificationID: n.ID, Type: eventType(ve.Type, d),
			Detail: map[string]any{"source": "receipt", "provider": ve.Provider, "code": ve.Code,
				"occurred_at": ve.OccurredAt.UTC().Format(time.RFC3339)},
		}}); err != nil {
			return err
		}
		if n.Channel == "email" && n.CredentialMode == "platform" {
			var c store.ReputationCounts
			switch ve.Type {
			case store.ReceiptBounced:
				c.Bounces = 1
			case store.ReceiptComplained:
				c.Complaints = 1
			}
			if c != (store.ReputationCounts{}) {
				if err := tx.Reputation().Add(ctx, tid, "email", now, c); err != nil {
					return err
				}
			}
		}
		state = store.VendorEventApplied
		return tx.VendorEvents().SetState(ctx, tid, ve.ID, state, now)
	})
	if err != nil {
		return "", fmt.Errorf("receipt: apply: %w", err)
	}
	s.mReceipts.WithLabelValues(ve.Provider, ve.Type, state).Inc()
	return state, nil
}

func eventType(receipt string, d Decision) string {
	if d.Action == Transition {
		return d.To // delivered or failed
	}
	return receipt
}
