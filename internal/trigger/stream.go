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

// Event stream defaults (ADR-016 §8).
const (
	DefaultStreamPoll = time.Second
	DefaultStreamMax  = 15 * time.Minute
	// DefaultStreamGrace holds back events younger than this: event ids are
	// generated before their transaction commits, so a newer id can become
	// visible before an older one. Waiting out the commit window keeps
	// resuming by id gap-free.
	DefaultStreamGrace = 2 * time.Second
	// MaxStreamsPerKey bounds concurrent streams per API key (per process).
	MaxStreamsPerKey = 20
	streamBatch      = 500
)

// ErrTooManyStreams means the API key already has MaxStreamsPerKey open streams.
var ErrTooManyStreams = errors.New("trigger: too many open event streams for this API key")

// StreamTarget is a run or one notification (exactly one is set).
type StreamTarget struct {
	RunID          uuid.UUID
	NotificationID uuid.UUID
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// StreamEvents sends the target's timeline events after `after`, in id
// order, polling for new ones, until ctx ends or the stream has run for
// StreamMax (then it returns nil and the client reconnects with the last
// event id). The target must belong to the caller's application
// environment.
func (s *Service) StreamEvents(ctx context.Context, p auth.Principal, t StreamTarget, after uuid.UUID, send func(store.NotificationEvent) error) error {
	q := store.EventQuery{After: after, Limit: streamBatch}
	if t.RunID != uuid.Nil {
		run, err := s.st.Runs().GetForEnv(ctx, p.TenantID, p.ApplicationID, p.EnvironmentID, t.RunID)
		if err != nil {
			return fmt.Errorf("stream: %w", err)
		}
		q.Run = &run
	} else {
		if _, err := s.GetNotification(ctx, p, t.NotificationID); err != nil {
			return fmt.Errorf("stream: %w", err)
		}
		q.NotificationID = t.NotificationID
	}
	if !s.openStream(p.APIKeyID) {
		return ErrTooManyStreams
	}
	defer s.closeStream(p.APIKeyID)

	poll := orDefault(s.cfg.StreamPoll, DefaultStreamPoll)
	grace := orDefault(s.cfg.StreamGrace, DefaultStreamGrace)
	ctx, cancel := context.WithTimeout(ctx, orDefault(s.cfg.StreamMax, DefaultStreamMax))
	defer cancel()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		q.Before = s.now().UTC().Add(-grace)
		evs, err := s.st.Events().After(ctx, p.TenantID, q)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil // StreamMax reached (or the client's deadline)
		}
		if err != nil {
			return fmt.Errorf("stream: %w", err)
		}
		for _, e := range evs {
			if err := send(e); err != nil {
				return err
			}
			q.After = e.ID
		}
		if len(evs) == streamBatch {
			continue // more are ready
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil
			}
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func (s *Service) openStream(key uuid.UUID) bool {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	if s.streams[key] >= MaxStreamsPerKey {
		return false
	}
	s.streams[key]++
	return true
}

func (s *Service) closeStream(key uuid.UUID) {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	if s.streams[key]--; s.streams[key] <= 0 {
		delete(s.streams, key)
	}
}
