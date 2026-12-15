package trigger

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/audit"
	"github.com/ticatwolves/notifex/internal/auth"
	"github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/ids"
	"github.com/ticatwolves/notifex/internal/store"
)

// cancelable statuses: not yet claimed by a worker (ADR-016 §4).
var cancelable = []string{store.NotifQueued, store.NotifDeferred, store.NotifRetrying}

// replayable statuses (ADR-016 §5).
var replayable = []string{store.NotifFailed, store.NotifExpired, store.NotifSentUnconfirmed}

func settled(st store.RunStatus) bool {
	return st == store.RunCompleted || st == store.RunPartiallyFailed || st == store.RunFailed || st == store.RunCanceled
}

// CancelRun cancels a run's queued, deferred and retrying notifications.
// One a worker has claimed (sending) finishes normally. Platform-SMS
// reservations are released and scheduled rows deleted; outbox rows left
// behind find a canceled notification and are acked. The run becomes
// canceled once nothing is pending (otherwise the finalizer settles it).
// Idempotent: a settled run is returned unchanged.
func (s *Service) CancelRun(ctx context.Context, p auth.Principal, id uuid.UUID) (RunView, error) {
	return s.cancelRun(ctx, p, id, nil)
}

// CancelRunAs is CancelRun by a console user (ADR-017 §8): the same rules,
// plus an audit event in the same transaction. p is built by the caller
// for the run's own environment.
func (s *Service) CancelRunAs(ctx context.Context, p auth.Principal, id uuid.UUID, actor audit.Actor) (RunView, error) {
	return s.cancelRun(ctx, p, id, &actor)
}

func (s *Service) cancelRun(ctx context.Context, p auth.Principal, id uuid.UUID, actor *audit.Actor) (RunView, error) {
	if p.Terraform() {
		return RunView{}, ErrKeyKindForbidden
	}
	if _, err := s.st.Runs().GetForEnv(ctx, p.TenantID, p.ApplicationID, p.EnvironmentID, id); err != nil {
		return RunView{}, fmt.Errorf("cancel run: %w", err)
	}
	now := s.now().UTC()
	canceled := 0
	err := s.st.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
		run, err := tx.Runs().Lock(ctx, p.TenantID, id)
		if err != nil {
			return err
		}
		if settled(run.Status) {
			return nil
		}
		ns, err := tx.Notifications().ListForRun(ctx, p.TenantID, run)
		if err != nil {
			return err
		}
		pending := false
		var gone []uuid.UUID
		var evs []store.NotificationEvent
		for _, n := range ns {
			if !slices.Contains(cancelable, n.Status) {
				pending = pending || n.Status == store.NotifSending
				continue
			}
			st := store.NotifCanceled
			change := store.NotificationChange{Status: &st, TerminalAt: &now, ClearLease: true}
			if n.SMSReserved {
				f := false
				change.SMSReserved = &f
			}
			ok, err := tx.Notifications().Update(ctx, p.TenantID, n.ID, cancelable, change, now)
			if err != nil {
				return err
			}
			if !ok { // claimed meanwhile: it finishes normally
				pending = true
				continue
			}
			if n.SMSReserved {
				if err := tx.SMSLimits().Release(ctx, p.TenantID, n.CreatedAt, 1); err != nil {
					return err
				}
				if err := tx.SMSLimits().ReleasePlatform(ctx, n.CreatedAt, 1); err != nil {
					return err
				}
			}
			gone = append(gone, n.ID)
			evs = append(evs, store.EventFor(n, "canceled", map[string]any{"status": store.NotifCanceled, "previous": n.Status}))
		}
		if err := tx.Scheduled().Delete(ctx, p.TenantID, gone); err != nil {
			return err
		}
		if err := tx.Events().Append(ctx, p.TenantID, evs); err != nil {
			return err
		}
		canceled = len(gone)
		if actor != nil {
			if err := audit.Record(ctx, tx, *actor, audit.Event{TenantID: &p.TenantID, Action: "run.cancel", EntityType: "run",
				EntityID: id.String(), After: map[string]any{"canceled": len(gone)}}); err != nil {
				return err
			}
		}
		if !pending {
			return tx.Runs().SetStatus(ctx, p.TenantID, id, store.RunCanceled, &now)
		}
		return nil
	})
	if err != nil {
		return RunView{}, fmt.Errorf("cancel run: %w", err)
	}
	s.mNotifs.WithLabelValues("any", "canceled").Add(float64(canceled))
	s.log.InfoContext(ctx, "run canceled", slog.String("run_id", id.String()), slog.Int("canceled", canceled))
	return s.GetRun(ctx, p, id)
}

// Replay creates a new notification in the original's run from the run's
// snapshot (same action, locale, credential and billing basis; replay_of =
// the original) and dispatches it through the outbox. It is billed on its
// own. Platform SMS reserves the daily limit again; when that is used up
// the replay is created failed, as at accept.
func (s *Service) Replay(ctx context.Context, p auth.Principal, id uuid.UUID) (NotificationView, error) {
	return s.replayNotification(ctx, p, id, nil)
}

// ReplayAs is Replay by a console user (ADR-017 §8), audited in the same
// transaction. p is built by the caller for the notification's environment.
func (s *Service) ReplayAs(ctx context.Context, p auth.Principal, id uuid.UUID, actor audit.Actor) (NotificationView, error) {
	return s.replayNotification(ctx, p, id, &actor)
}

func (s *Service) replayNotification(ctx context.Context, p auth.Principal, id uuid.UUID, actor *audit.Actor) (NotificationView, error) {
	if p.Terraform() {
		return NotificationView{}, ErrKeyKindForbidden
	}
	orig, err := s.st.Notifications().Get(ctx, p.TenantID, id)
	if err != nil {
		return NotificationView{}, fmt.Errorf("replay: %w", err)
	}
	if orig.ApplicationID != p.ApplicationID || orig.EnvironmentID != p.EnvironmentID {
		return NotificationView{}, fmt.Errorf("replay: %w", store.ErrNotFound)
	}
	now := s.now().UTC()
	ten, err := s.st.Tenants().Get(ctx, p.TenantID)
	if err != nil {
		return NotificationView{}, fmt.Errorf("replay: %w", err)
	}
	var created store.Notification
	var queued []store.OutboxMessage
	err = s.st.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
		run, err := tx.Runs().Lock(ctx, p.TenantID, orig.RunID)
		if err != nil {
			return err
		}
		// Re-read under the run lock: cancel and replay serialize on it.
		if orig, err = tx.Notifications().Get(ctx, p.TenantID, id); err != nil {
			return err
		}
		switch {
		case run.Payload == nil || run.PurgedAt != nil || orig.Recipient == nil || orig.PurgedAt != nil ||
			now.Sub(run.CreatedAt) > store.ReplayHorizon:
			return ErrPayloadExpired
		case !slices.Contains(replayable, orig.Status):
			return fmt.Errorf("%w: status %s", ErrReplayConflict, orig.Status)
		case run.Status == store.RunCanceled:
			return fmt.Errorf("%w: the run was canceled", ErrReplayConflict)
		}
		open, err := tx.Notifications().OpenReplay(ctx, p.TenantID, run, orig.ID)
		if err != nil {
			return err
		}
		if open {
			return fmt.Errorf("%w: a replay of it is still pending", ErrReplayConflict)
		}
		n, err := s.replayOf(ctx, p.TenantID, orig)
		if err != nil {
			return err
		}
		outs := []Outcome{{ID: n.ID, Channel: n.Channel, Status: n.Status}}
		ns := []store.Notification{n}
		if err := s.reserveSMS(ctx, tx, p.TenantID, ten.PlatformSMSDailyLimit, ns, outs, now); err != nil {
			return err
		}
		if err := tx.Notifications().CreateBatch(ctx, p.TenantID, ns); err != nil {
			return err
		}
		ev := acceptEvents(ns)
		ev[0].Detail["replay_of"] = ids.Format(ids.Notification, orig.ID)
		ev = append(ev, store.EventFor(orig, "replayed", map[string]any{"replay": ids.Format(ids.Notification, n.ID)}))
		if err := tx.Events().Append(ctx, p.TenantID, ev); err != nil {
			return err
		}
		if queued, err = s.enqueue(ctx, tx, p.TenantID, ns, now, now); err != nil {
			return err
		}
		// A settled run is open again until the finalizer settles it (its
		// unsettled pass has no age limit).
		if settled(run.Status) && ns[0].Status == store.NotifQueued {
			if err := tx.Runs().SetStatus(ctx, p.TenantID, run.ID, store.RunProcessing, nil); err != nil {
				return err
			}
		}
		created = ns[0]
		if actor != nil {
			return audit.Record(ctx, tx, *actor, audit.Event{TenantID: &p.TenantID, Action: "notification.replay", EntityType: "notification",
				EntityID: orig.ID.String(), After: map[string]any{"replay_id": created.ID.String(), "status": created.Status}})
		}
		return nil
	})
	if err != nil {
		return NotificationView{}, fmt.Errorf("replay: %w", err)
	}
	s.mNotifs.WithLabelValues(created.Channel, "replayed").Inc()
	s.fastPublish(ctx, queued)
	s.log.InfoContext(ctx, "notification replayed", slog.String("notification_id", created.ID.String()),
		slog.String("replay_of", orig.ID.String()), slog.String("status", created.Status))
	return s.GetNotification(ctx, p, created.ID)
}

// replayOf builds the replay: the original's routing, a fresh id and the
// recipient re-encrypted under it (the AAD binds the row id).
func (s *Service) replayOf(ctx context.Context, tid store.TenantID, o store.Notification) (store.Notification, error) {
	id := uuid.Must(uuid.NewV7())
	rec, err := s.cipher.Decrypt(ctx, crypto.AAD{TenantID: tid.UUID(), RowID: o.ID, Column: "recipient"}, o.Recipient)
	if err != nil {
		return store.Notification{}, fmt.Errorf("decrypt recipient: %w", err)
	}
	defer clear(rec)
	ct, err := s.cipher.Encrypt(ctx, crypto.AAD{TenantID: tid.UUID(), RowID: id, Column: "recipient"}, rec)
	if err != nil {
		return store.Notification{}, fmt.Errorf("encrypt recipient: %w", err)
	}
	orig := o.ID
	return store.Notification{
		ID: id, RunID: o.RunID, ApplicationID: o.ApplicationID, EnvironmentID: o.EnvironmentID, ActionID: o.ActionID,
		Channel: o.Channel, Locale: o.Locale, Status: store.NotifQueued, Recipient: ct, RecipientMasked: o.RecipientMasked,
		RecipientHash: o.RecipientHash, RecipientRef: o.RecipientRef, CredentialID: o.CredentialID, CredentialMode: o.CredentialMode,
		Provider: o.Provider, BillingBasis: o.BillingBasis, WorkflowKey: o.WorkflowKey, ReplayOf: &orig,
	}, nil
}
