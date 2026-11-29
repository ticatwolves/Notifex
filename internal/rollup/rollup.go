// Package rollup computes the delivery, error and usage rollups (ADR-016
// §1, §7) on the scheduler leader and serves the console's metrics,
// failure and usage reads over them.
package rollup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/ticatwolves/notifex/internal/rbac"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/tenant"
)

// Windows and retention (ADR-016 §1).
const (
	// TrailingHours are recomputed on every run; older hours are final.
	TrailingHours = 3
	HourlyKeep    = 35 * 24 * time.Hour
	DailyKeep     = 400 * 24 * time.Hour
)

// ErrInvalid is a bad query (the message says why).
var ErrInvalid = errors.New("rollup: invalid query")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Service is the rollup service.
type Service struct {
	st  store.Store
	log *slog.Logger
	now func() time.Time

	mRows     *prometheus.CounterVec
	mDuration prometheus.Histogram
}

// New builds the service.
func New(st store.Store, log *slog.Logger, reg prometheus.Registerer) *Service {
	s := &Service{st: st, log: log, now: time.Now,
		mRows: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "notifex_rollup_rows_total", Help: "Rollup rows written, by kind (hourly, daily, errors, usage).",
		}, []string{"kind"}),
		mDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "notifex_rollup_duration_seconds", Help: "Duration of one rollup run.", Buckets: prometheus.ExponentialBuckets(0.05, 2, 10),
		}),
	}
	if reg != nil {
		reg.MustRegister(s.mRows, s.mDuration)
	}
	return s
}

// SetClock overrides the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

func day(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }

// Run recomputes the trailing hours from events, rebuilds today's and
// yesterday's daily rows from them, and recomputes today's and yesterday's
// error counts and usage. Every step replaces absolute values.
func (s *Service) Run(ctx context.Context) error {
	start := time.Now()
	now := s.now().UTC()
	hour := now.Truncate(time.Hour)
	from, to := hour.Add(-(TrailingHours-1)*time.Hour), hour.Add(time.Hour)
	dFrom, dTo := day(now).Add(-24*time.Hour), day(now).Add(24*time.Hour)
	steps := []struct {
		kind     string
		fn       func(ctx context.Context, from, to, now time.Time) (int, error)
		from, to time.Time
	}{
		{"hourly", s.st.Rollups().RollupHourly, from, to},
		{"daily", s.st.Rollups().RollupDaily, dFrom, dTo},
		{"errors", s.st.Rollups().RollupErrors, dFrom, dTo},
		{"usage", s.st.Rollups().RollupUsage, dFrom, dTo},
	}
	for _, st := range steps {
		n, err := st.fn(ctx, st.from, st.to, now)
		if err != nil {
			return fmt.Errorf("rollup: %s: %w", st.kind, err)
		}
		s.mRows.WithLabelValues(st.kind).Add(float64(n))
	}
	s.mDuration.Observe(time.Since(start).Seconds())
	return nil
}

// Prune deletes rollups past their retention (daily).
func (s *Service) Prune(ctx context.Context) error {
	now := s.now().UTC()
	n, err := s.st.Rollups().Prune(ctx, now.Add(-HourlyKeep), day(now.Add(-DailyKeep)))
	if err != nil {
		return fmt.Errorf("rollup: prune: %w", err)
	}
	if n > 0 {
		s.log.InfoContext(ctx, "rollups pruned", slog.Int("rows", n))
	}
	return nil
}

// ---- console reads

func require(a tenant.Actor, c rbac.Capability) error {
	if !rbac.Allow(a.Role, c) {
		return fmt.Errorf("%w: %s requires %s", tenant.ErrForbidden, a.Role, c)
	}
	return nil
}

// Filter narrows metrics and failures to one environment, workflow or channel.
type Filter struct {
	Environment *store.EnvironmentName
	Workflow    string
	Channel     string
}

// resolve checks the application and maps the environment filter; ok is
// false when the application has no such environment (an empty report).
func (s *Service) resolve(ctx context.Context, tid store.TenantID, appID uuid.UUID, f Filter) (map[uuid.UUID]store.EnvironmentName, *uuid.UUID, bool, error) {
	if _, err := s.st.Applications().Get(ctx, tid, appID); err != nil {
		return nil, nil, false, err
	}
	envs, err := s.st.Environments().List(ctx, tid, appID)
	if err != nil {
		return nil, nil, false, err
	}
	names := make(map[uuid.UUID]store.EnvironmentName, len(envs))
	var envID *uuid.UUID
	for _, e := range envs {
		names[e.ID] = e.Name
		if f.Environment != nil && e.Name == *f.Environment {
			id := e.ID
			envID = &id
		}
	}
	if f.Environment != nil && envID == nil {
		return names, nil, false, nil
	}
	return names, envID, true, nil
}

// Percentiles are latency estimates in ms (bucket upper bounds).
type Percentiles struct{ P50, P95, P99 int64 }

// Point is one bucket of a series.
type Point struct {
	At                                                                    time.Time
	Accepted, Sent, Delivered, Failed, SentUnconfirmed, Expired, Canceled int64
	Dispatch, Delivery                                                    *Percentiles
}

// Series is the points of one group.
type Series struct {
	Group  string
	Points []Point
}

// MetricsQuery is a metrics request.
type MetricsQuery struct {
	From, To time.Time
	Daily    bool
	GroupBy  string // "", workflow, channel, environment
	Filter
}

// Metrics returns one series per group from the hourly or daily rollups.
func (s *Service) Metrics(ctx context.Context, a tenant.Actor, appID uuid.UUID, q MetricsQuery) ([]Series, error) {
	if err := require(a, rbac.ViewTenant); err != nil {
		return nil, err
	}
	keep := HourlyKeep
	if q.Daily {
		keep = DailyKeep
	}
	now := s.now().UTC()
	switch {
	case !q.From.Before(q.To):
		return nil, invalid("from must be before to")
	case q.From.Before(now.Add(-keep - 24*time.Hour)):
		return nil, invalid("from is older than the %s rollups keep (%d days)", map[bool]string{false: "hourly", true: "daily"}[q.Daily], int(keep.Hours()/24))
	}
	// Buckets start on the hour (or day): include the one holding from.
	if q.Daily {
		q.From = day(q.From)
	} else {
		q.From = q.From.UTC().Truncate(time.Hour)
	}
	names, envID, ok, err := s.resolve(ctx, a.TenantID, appID, q.Filter)
	if err != nil {
		return nil, fmt.Errorf("metrics: %w", err)
	}
	if !ok {
		return []Series{}, nil
	}
	rows, err := s.st.Rollups().Metrics(ctx, a.TenantID, store.MetricsQuery{ApplicationID: appID, Daily: q.Daily, From: q.From, To: q.To,
		EnvironmentID: envID, WorkflowKey: q.Workflow, Channel: q.Channel, GroupBy: q.GroupBy})
	if err != nil {
		return nil, fmt.Errorf("metrics: %w", err)
	}
	out := []Series{}
	for _, r := range rows {
		g := r.Group
		if q.GroupBy == "environment" {
			if id, err := uuid.Parse(g); err == nil {
				g = string(names[id])
			}
		}
		if len(out) == 0 || out[len(out)-1].Group != g {
			out = append(out, Series{Group: g})
		}
		ser := &out[len(out)-1]
		ser.Points = append(ser.Points, Point{At: r.At, Accepted: r.Accepted, Sent: r.Sent, Delivered: r.Delivered, Failed: r.Failed,
			SentUnconfirmed: r.SentUnconfirmed, Expired: r.Expired, Canceled: r.Canceled,
			Dispatch: Estimate(r.Dispatch), Delivery: Estimate(r.Delivery)})
	}
	return out, nil
}

// Estimate returns p50/p95/p99 from a histogram over store.LatencyBounds:
// the upper bound of the bucket holding each rank (the last bound for the
// overflow bucket). Nil with no samples.
func Estimate(h []int64) *Percentiles {
	var total int64
	for _, c := range h {
		total += c
	}
	if total == 0 {
		return nil
	}
	at := func(p float64) int64 {
		rank := int64(float64(total)*p + 0.999999) // ceil
		var cum int64
		for i, c := range h {
			cum += c
			if cum >= rank {
				return store.LatencyBounds[min(i, len(store.LatencyBounds)-1)]
			}
		}
		return store.LatencyBounds[len(store.LatencyBounds)-1]
	}
	return &Percentiles{P50: at(0.50), P95: at(0.95), P99: at(0.99)}
}

// FailureQuery is a failures request.
type FailureQuery struct {
	From, To time.Time
	Code     string
	Page     store.Page
	Filter
}

// FailureReport is the top codes and, for a code, its failed notifications.
type FailureReport struct {
	Codes         []store.CodeCount
	Notifications []store.Notification // nil unless a code was given
}

// Failures returns the top error codes for the window and, when a code is
// given, the failed notifications with it, newest first.
func (s *Service) Failures(ctx context.Context, a tenant.Actor, appID uuid.UUID, q FailureQuery) (FailureReport, error) {
	if err := require(a, rbac.ViewTenant); err != nil {
		return FailureReport{}, err
	}
	if !q.From.Before(q.To) {
		return FailureReport{}, invalid("from must be before to")
	}
	_, envID, ok, err := s.resolve(ctx, a.TenantID, appID, q.Filter)
	if err != nil {
		return FailureReport{}, fmt.Errorf("failures: %w", err)
	}
	r := FailureReport{Codes: []store.CodeCount{}}
	if !ok {
		if q.Code != "" {
			r.Notifications = []store.Notification{}
		}
		return r, nil
	}
	fq := store.FailureQuery{ApplicationID: appID, From: q.From, To: q.To, EnvironmentID: envID, WorkflowKey: q.Workflow, Channel: q.Channel}
	if r.Codes, err = s.st.Rollups().ErrorCodes(ctx, a.TenantID, fq); err != nil {
		return FailureReport{}, fmt.Errorf("failures: %w", err)
	}
	if q.Code != "" {
		if r.Notifications, err = s.st.Rollups().Failed(ctx, a.TenantID, fq, q.Code, q.Page); err != nil {
			return FailureReport{}, fmt.Errorf("failures: %w", err)
		}
	}
	return r, nil
}

// PlatformSMS is today's (UTC) platform SMS against the tenant's limit.
type PlatformSMS struct {
	Limit, UsedToday, Remaining int
}

// UsageReport is billable usage by day plus today's platform SMS.
type UsageReport struct {
	Days        []store.UsageDay
	PlatformSMS PlatformSMS
}

// Usage returns the tenant's billable usage by day (admin, owner), at most
// 400 days per request, and today's platform SMS (ADR-017 §8).
func (s *Service) Usage(ctx context.Context, a tenant.Actor, from, to time.Time) (UsageReport, error) {
	if err := require(a, rbac.ViewUsage); err != nil {
		return UsageReport{}, err
	}
	switch {
	case to.Before(from):
		return UsageReport{}, invalid("to must not be before from")
	case to.Sub(from) > DailyKeep:
		return UsageReport{}, invalid("at most 400 days per request")
	}
	u, err := s.st.Rollups().Usage(ctx, a.TenantID, from, to)
	if err != nil {
		return UsageReport{}, fmt.Errorf("usage: %w", err)
	}
	ten, err := s.st.Tenants().Get(ctx, a.TenantID)
	if err != nil {
		return UsageReport{}, fmt.Errorf("usage: %w", err)
	}
	used, err := s.st.SMSLimits().Count(ctx, a.TenantID, s.now().UTC())
	if err != nil {
		return UsageReport{}, fmt.Errorf("usage: %w", err)
	}
	return UsageReport{Days: u, PlatformSMS: PlatformSMS{Limit: ten.PlatformSMSDailyLimit, UsedToday: used,
		Remaining: max(ten.PlatformSMSDailyLimit-used, 0)}}, nil
}
