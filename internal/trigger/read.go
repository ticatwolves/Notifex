package trigger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/auth"
	"github.com/ticatwolves/notifex/internal/store"
)

// RunView is a run with its notifications' current state.
type RunView struct {
	Run           store.Run
	Counts        store.RunCounts
	Notifications []Outcome
}

// RunSummary is a run with its notification counts (run lists).
type RunSummary struct {
	Run    store.Run
	Counts store.RunCounts
}

// RunQuery filters a run list (ADR-016 §7).
type RunQuery struct {
	Workflow string
	Status   *store.RunStatus
	From, To *time.Time
	Page     store.Page
}

// GetRun returns a run of the caller's application environment.
func (s *Service) GetRun(ctx context.Context, p auth.Principal, id uuid.UUID) (RunView, error) {
	run, err := s.st.Runs().GetForEnv(ctx, p.TenantID, p.ApplicationID, p.EnvironmentID, id)
	if err != nil {
		return RunView{}, fmt.Errorf("get run: %w", err)
	}
	outs, err := s.outcomes(ctx, p.TenantID, run)
	if err != nil {
		return RunView{}, err
	}
	return RunView{Run: run, Counts: CountOutcomes(outs), Notifications: outs}, nil
}

// CountOutcomes groups a run's notifications by status.
func CountOutcomes(outs []Outcome) store.RunCounts {
	var c store.RunCounts
	for _, o := range outs {
		c.Add(o.Status, 1)
	}
	return c
}

// ListRuns returns runs of the caller's application environment, newest
// first, with their notification counts.
func (s *Service) ListRuns(ctx context.Context, p auth.Principal, q RunQuery) ([]RunSummary, error) {
	env := p.EnvironmentID
	return Summaries(ctx, s.st, p.TenantID, store.RunFilter{ApplicationID: p.ApplicationID, EnvironmentID: &env,
		WorkflowKey: q.Workflow, Status: q.Status, From: q.From, To: q.To, Page: q.Page})
}

// Summaries lists runs with their counts (one query each).
func Summaries(ctx context.Context, st store.Store, tid store.TenantID, f store.RunFilter) ([]RunSummary, error) {
	rs, err := st.Runs().List(ctx, tid, f)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	counts, err := st.Runs().Counts(ctx, tid, rs)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	out := make([]RunSummary, len(rs))
	for i, r := range rs {
		out[i] = RunSummary{Run: r, Counts: counts[r.ID]}
	}
	return out, nil
}

// NotificationView is a notification's metadata and timeline. It never
// includes the payload, raw recipient or rendered content.
type NotificationView struct {
	Notification store.Notification
	Events       []store.NotificationEvent
}

// GetNotification returns a notification of the caller's application
// environment with its timeline.
func (s *Service) GetNotification(ctx context.Context, p auth.Principal, id uuid.UUID) (NotificationView, error) {
	n, err := s.st.Notifications().Get(ctx, p.TenantID, id)
	if err != nil {
		return NotificationView{}, fmt.Errorf("get notification: %w", err)
	}
	if n.ApplicationID != p.ApplicationID || n.EnvironmentID != p.EnvironmentID {
		return NotificationView{}, fmt.Errorf("get notification: %w", store.ErrNotFound)
	}
	evs, err := s.st.Events().List(ctx, p.TenantID, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return NotificationView{}, fmt.Errorf("get notification: %w", err)
	}
	return NotificationViewOf(n, evs), nil
}

// NotificationViewOf builds the view; it never carries ciphertext either.
func NotificationViewOf(n store.Notification, evs []store.NotificationEvent) NotificationView {
	n.Recipient, n.RenderedContent, n.VendorResponse, n.RecipientHash = nil, nil, nil, nil
	return NotificationView{Notification: n, Events: evs}
}
