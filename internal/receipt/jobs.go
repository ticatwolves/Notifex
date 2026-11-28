package receipt

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/audit"
	"github.com/ticatwolves/notifex/internal/store"
)

// Sweeper and reputation thresholds (ADR-007, ADR-015 §4, §6).
const (
	// UnconfirmedAfter is how long a delivery-billed notification may stay
	// `sent` without a receipt before it becomes `sent_unconfirmed`.
	UnconfirmedAfter = 72 * time.Hour
	// MaxSendAge bounds how long after creation a notification can be sent
	// (the dispatcher's 48 h expiry), which bounds the sweeper's partitions.
	MaxSendAge = 48 * time.Hour
	// ReputationWindow, ReputationMinSends, BounceRateLimit and
	// ComplaintRateLimit decide platform-email suspension.
	ReputationWindow   = 24 * time.Hour
	ReputationMinSends = 100
	BounceRateLimit    = 0.05
	ComplaintRateLimit = 0.001

	sweepBatch      = 500
	sweepMaxBatches = 20
)

// SweepResult is one sweeper run.
type SweepResult struct {
	Candidates int // notifications past the 72 h mark
	Changed    int // moved to sent_unconfirmed (0 in dry run)
}

// Sweep moves delivery-billed notifications that have been `sent` for 72 h
// without a receipt to `sent_unconfirmed` (never billed). Notifications
// billed on `sent` (platform SMS, push) are never candidates. With enforce
// false it only counts (dry run). It works across tenants.
func (s *Service) Sweep(ctx context.Context, enforce bool) (SweepResult, error) {
	var res SweepResult
	now := s.now().UTC()
	cutoff := now.Add(-UnconfirmedAfter)
	from := cutoff.Add(-MaxSendAge)
	seen := map[uuid.UUID]bool{}
	for range sweepMaxBatches {
		keys, err := s.st.Notifications().Unconfirmed(ctx, from, cutoff, cutoff, sweepBatch)
		if err != nil {
			return res, fmt.Errorf("receipt: sweep: %w", err)
		}
		fresh := 0
		for _, k := range keys {
			if seen[k.ID] {
				continue
			}
			seen[k.ID] = true
			fresh++
			res.Candidates++
			if !enforce {
				continue
			}
			changed, err := s.unconfirm(ctx, k, now)
			if err != nil {
				return res, err
			}
			if changed {
				res.Changed++
			}
		}
		// In a dry run nothing changes, so the same rows come back: stop
		// after the first page. Enforced runs page until the list is short.
		if !enforce || len(keys) < sweepBatch || fresh == 0 {
			break
		}
	}
	s.mReceipts.WithLabelValues("sweeper", "sent_unconfirmed", map[bool]string{true: "changed", false: "dry_run"}[enforce]).Add(float64(res.Candidates))
	return res, nil
}

func (s *Service) unconfirm(ctx context.Context, k store.NotificationKey, now time.Time) (bool, error) {
	changed := false
	err := s.st.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
		st := store.NotifSentUnconfirmed
		ok, err := tx.Notifications().Update(ctx, k.TenantID, k.ID, []string{store.NotifSent},
			store.NotificationChange{Status: &st, TerminalAt: &now}, now)
		if err != nil || !ok { // a receipt landed meanwhile: nothing to do
			return err
		}
		changed = true
		return tx.Events().Append(ctx, k.TenantID, []store.NotificationEvent{{ID: uuid.Must(uuid.NewV7()), NotificationID: k.ID,
			Type: store.NotifSentUnconfirmed, Detail: map[string]any{"after_hours": int(UnconfirmedAfter.Hours())}}})
	})
	if err != nil {
		return false, fmt.Errorf("receipt: unconfirm: %w", err)
	}
	return changed, nil
}

// Suspension is one tenant over a reputation threshold.
type Suspension struct {
	TenantID      store.TenantID
	Counts        store.ReputationCounts
	BounceRate    float64
	ComplaintRate float64
	Applied       bool // false in dry run or when already suspended
}

// CheckReputation finds tenants whose platform email exceeded the bounce or
// complaint threshold over the last 24 h (with at least 100 sends) and, with
// enforce, suspends their platform email (audited). It works across tenants.
func (s *Service) CheckReputation(ctx context.Context, enforce bool) ([]Suspension, error) {
	now := s.now().UTC()
	to := now.Truncate(time.Hour).Add(time.Hour)
	over, err := s.st.Reputation().Over(ctx, "email", to.Add(-ReputationWindow), to, ReputationMinSends)
	if err != nil {
		return nil, fmt.Errorf("receipt: reputation: %w", err)
	}
	var out []Suspension
	for _, r := range over {
		sp := Suspension{TenantID: r.TenantID, Counts: r.ReputationCounts,
			BounceRate:    float64(r.Bounces) / float64(r.Sends),
			ComplaintRate: float64(r.Complaints) / float64(r.Sends)}
		if sp.BounceRate <= BounceRateLimit && sp.ComplaintRate <= ComplaintRateLimit {
			continue
		}
		if enforce {
			if sp.Applied, err = s.suspend(ctx, sp, now); err != nil {
				return out, err
			}
		}
		s.log.WarnContext(ctx, "platform email over reputation threshold",
			slog.String("tenant_id", r.TenantID.String()), slog.Int("sends", r.Sends), slog.Int("bounces", r.Bounces),
			slog.Int("complaints", r.Complaints), slog.Bool("suspended", sp.Applied), slog.Bool("enforce", enforce))
		out = append(out, sp)
	}
	return out, nil
}

func (s *Service) suspend(ctx context.Context, sp Suspension, now time.Time) (bool, error) {
	applied := false
	err := s.st.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
		t, err := tx.Tenants().Get(ctx, sp.TenantID)
		if err != nil {
			return err
		}
		if t.PlatformEmailSuspendedAt != nil {
			return nil
		}
		if _, err := tx.Tenants().Update(ctx, sp.TenantID, store.TenantPatch{SuspendPlatformEmailAt: &now}); err != nil {
			return err
		}
		applied = true
		tid := sp.TenantID
		return audit.Record(ctx, tx, audit.System, audit.Event{
			TenantID: &tid, Action: "tenant.platform_email.suspend", EntityType: "tenant", EntityID: tid.String(),
			After: map[string]any{"sends": sp.Counts.Sends, "bounces": sp.Counts.Bounces, "complaints": sp.Counts.Complaints,
				"window_hours": int(ReputationWindow.Hours())},
		})
	})
	if err != nil {
		return false, fmt.Errorf("receipt: suspend: %w", err)
	}
	if applied {
		s.mReceipts.WithLabelValues("reputation", "email", "suspended").Inc()
	}
	return applied, nil
}
