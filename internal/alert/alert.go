// Package alert is tenant alerting (ADR-016 §9): alert rules on a tenant's
// own delivery metrics, evaluated on the scheduler leader. A rule that
// fires or resolves triggers the tenant's chosen workflow, so delivery,
// channels and billing are ordinary Notifex behaviour.
package alert

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/ticatwolves/notifex/internal/audit"
	"github.com/ticatwolves/notifex/internal/auth"
	"github.com/ticatwolves/notifex/internal/ids"
	"github.com/ticatwolves/notifex/internal/rbac"
	"github.com/ticatwolves/notifex/internal/rollup"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/tenant"
	"github.com/ticatwolves/notifex/internal/trigger"
)

// Limits.
const (
	MaxRulesPerApp = 50
	evalBatch      = 200
)

// ErrInvalid is a bad rule (the message says why; never input values).
var ErrInvalid = errors.New("alert: invalid rule")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Triggerer starts the rule's workflow (trigger.Service).
type Triggerer interface {
	Accept(ctx context.Context, p auth.Principal, req trigger.Request) (trigger.Result, error)
}

// Service is the alert service.
type Service struct {
	st   store.Store
	trig Triggerer
	log  *slog.Logger
	now  func() time.Time

	mEvaluated  prometheus.Counter
	mTransition *prometheus.CounterVec
	mNotifyFail *prometheus.CounterVec
}

// New builds the service. trig may be nil (console CRUD only).
func New(st store.Store, trig Triggerer, log *slog.Logger, reg prometheus.Registerer) *Service {
	s := &Service{st: st, trig: trig, log: log, now: time.Now,
		mEvaluated: prometheus.NewCounter(prometheus.CounterOpts{Name: "notifex_alert_rules_evaluated_total", Help: "Alert rule evaluations."}),
		mTransition: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "notifex_alert_transitions_total", Help: "Alert rule transitions, by new state.",
		}, []string{"state"}),
		mNotifyFail: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "notifex_alert_notify_failures_total", Help: "Alert workflow triggers that failed, by kind (retried: transient; dropped: the rule's workflow can't run).",
		}, []string{"kind"}),
	}
	if reg != nil {
		reg.MustRegister(s.mEvaluated, s.mTransition, s.mNotifyFail)
	}
	return s
}

// SetClock overrides the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

func require(a tenant.Actor, c rbac.Capability) error {
	if !rbac.Allow(a.Role, c) {
		return fmt.Errorf("%w: %s requires %s", tenant.ErrForbidden, a.Role, c)
	}
	return nil
}

func actorOf(a tenant.Actor) audit.Actor {
	return audit.Actor{Type: store.ActorUser, ID: a.ID.String()}
}

var channels = map[string]bool{"email": true, "sms": true, "push": true, "slack": true, "outlook": true, "whatsapp": true, "webhook": true}

// validate checks a rule as it would be stored.
func (s *Service) validate(ctx context.Context, tx store.Store, r store.AlertRule) error {
	switch {
	case r.Name == "" || len(r.Name) > 200:
		return invalid("name must be 1-200 characters")
	case r.WindowMinutes < 15 || r.WindowMinutes > 1440:
		return invalid("window_minutes must be between 15 and 1440")
	case r.CooldownMinutes < 5 || r.CooldownMinutes > 1440:
		return invalid("cooldown_minutes must be between 5 and 1440")
	case math.IsNaN(r.Threshold) || math.IsInf(r.Threshold, 0):
		return invalid("threshold must be a number")
	case r.FilterWorkflow != nil && (*r.FilterWorkflow == "" || len(*r.FilterWorkflow) > 63):
		return invalid("filter_workflow must be 1-63 characters")
	case r.FilterChannel != nil && !channels[*r.FilterChannel]:
		return invalid("filter_channel is not a known channel")
	}
	switch r.Metric {
	case store.AlertFailureRate:
		if r.Threshold <= 0 || r.Threshold > 1 {
			return invalid("a failure_rate threshold is a fraction in (0, 1]")
		}
	case store.AlertLatencyP95:
		if r.Threshold <= 0 {
			return invalid("a latency_p95 threshold is a positive number of milliseconds")
		}
	case store.AlertPlatformSMSRemaining:
		if r.Threshold < 0 {
			return invalid("a platform_sms_remaining threshold can't be negative")
		}
	default:
		return invalid("metric must be failure_rate, latency_p95 or platform_sms_remaining")
	}
	if _, err := tx.Workflows().GetByKey(ctx, r.TenantID, r.ApplicationID, r.Workflow); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return invalid("workflow must be a workflow of this application")
		}
		return err
	}
	return nil
}

func ruleDoc(r store.AlertRule) map[string]any {
	d := map[string]any{"name": r.Name, "metric": r.Metric, "threshold": r.Threshold, "window_minutes": r.WindowMinutes,
		"cooldown_minutes": r.CooldownMinutes, "workflow": r.Workflow, "enabled": r.Enabled}
	if r.FilterWorkflow != nil {
		d["filter_workflow"] = *r.FilterWorkflow
	}
	if r.FilterChannel != nil {
		d["filter_channel"] = *r.FilterChannel
	}
	return d
}

// List returns the application's rules (any member).
func (s *Service) List(ctx context.Context, a tenant.Actor, appID uuid.UUID) ([]store.AlertRule, error) {
	if err := require(a, rbac.ViewTenant); err != nil {
		return nil, err
	}
	if _, err := s.st.Applications().Get(ctx, a.TenantID, appID); err != nil {
		return nil, fmt.Errorf("list alert rules: %w", err)
	}
	rs, err := s.st.AlertRules().List(ctx, a.TenantID, appID)
	if err != nil {
		return nil, fmt.Errorf("list alert rules: %w", err)
	}
	return rs, nil
}

// Get returns one rule (any member).
func (s *Service) Get(ctx context.Context, a tenant.Actor, appID, id uuid.UUID) (store.AlertRule, error) {
	if err := require(a, rbac.ViewTenant); err != nil {
		return store.AlertRule{}, err
	}
	r, err := s.st.AlertRules().Get(ctx, a.TenantID, appID, id)
	if err != nil {
		return store.AlertRule{}, fmt.Errorf("get alert rule: %w", err)
	}
	return r, nil
}

// Create adds a rule (admin, owner; audited).
func (s *Service) Create(ctx context.Context, a tenant.Actor, appID uuid.UUID, r store.AlertRule) (store.AlertRule, error) {
	if err := require(a, rbac.ManageSettings); err != nil {
		return store.AlertRule{}, err
	}
	r.TenantID, r.ApplicationID = a.TenantID, appID
	if r.CooldownMinutes == 0 {
		r.CooldownMinutes = 60
	}
	var out store.AlertRule
	err := s.st.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
		if _, err := tx.Applications().Get(ctx, a.TenantID, appID); err != nil {
			return err
		}
		if err := s.validate(ctx, tx, r); err != nil {
			return err
		}
		existing, err := tx.AlertRules().List(ctx, a.TenantID, appID)
		if err != nil {
			return err
		}
		if len(existing) >= MaxRulesPerApp {
			return invalid("an application can have at most %d alert rules", MaxRulesPerApp)
		}
		if out, err = tx.AlertRules().Create(ctx, a.TenantID, r); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actorOf(a), audit.Event{TenantID: &a.TenantID, Action: "alert_rule.create",
			EntityType: "alert_rule", EntityID: out.ID.String(), After: ruleDoc(out)})
	})
	if err != nil {
		return store.AlertRule{}, fmt.Errorf("create alert rule: %w", err)
	}
	return out, nil
}

// Update changes a rule (admin, owner; audited).
func (s *Service) Update(ctx context.Context, a tenant.Actor, appID, id uuid.UUID, p store.AlertRulePatch) (store.AlertRule, error) {
	if err := require(a, rbac.ManageSettings); err != nil {
		return store.AlertRule{}, err
	}
	var out store.AlertRule
	err := s.st.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
		before, err := tx.AlertRules().Get(ctx, a.TenantID, appID, id)
		if err != nil {
			return err
		}
		next := apply(before, p)
		if err := s.validate(ctx, tx, next); err != nil {
			return err
		}
		if out, err = tx.AlertRules().Update(ctx, a.TenantID, appID, id, p); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actorOf(a), audit.Event{TenantID: &a.TenantID, Action: "alert_rule.update",
			EntityType: "alert_rule", EntityID: id.String(), Before: ruleDoc(before), After: ruleDoc(out)})
	})
	if err != nil {
		return store.AlertRule{}, fmt.Errorf("update alert rule: %w", err)
	}
	return out, nil
}

func apply(r store.AlertRule, p store.AlertRulePatch) store.AlertRule {
	if p.Name != nil {
		r.Name = *p.Name
	}
	if p.Threshold != nil {
		r.Threshold = *p.Threshold
	}
	if p.WindowMinutes != nil {
		r.WindowMinutes = *p.WindowMinutes
	}
	if p.CooldownMinutes != nil {
		r.CooldownMinutes = *p.CooldownMinutes
	}
	if p.ClearFilterWorkflow {
		r.FilterWorkflow = nil
	} else if p.FilterWorkflow != nil {
		r.FilterWorkflow = p.FilterWorkflow
	}
	if p.ClearFilterChannel {
		r.FilterChannel = nil
	} else if p.FilterChannel != nil {
		r.FilterChannel = p.FilterChannel
	}
	if p.Workflow != nil {
		r.Workflow = *p.Workflow
	}
	if p.Enabled != nil {
		r.Enabled = *p.Enabled
	}
	return r
}

// Delete removes a rule (admin, owner; audited).
func (s *Service) Delete(ctx context.Context, a tenant.Actor, appID, id uuid.UUID) error {
	if err := require(a, rbac.ManageSettings); err != nil {
		return err
	}
	err := s.st.WithTx(ctx, func(ctx context.Context, tx store.Store) error {
		before, err := tx.AlertRules().Get(ctx, a.TenantID, appID, id)
		if err != nil {
			return err
		}
		if err := tx.AlertRules().Delete(ctx, a.TenantID, appID, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actorOf(a), audit.Event{TenantID: &a.TenantID, Action: "alert_rule.delete",
			EntityType: "alert_rule", EntityID: id.String(), Before: ruleDoc(before)})
	})
	if err != nil {
		return fmt.Errorf("delete alert rule: %w", err)
	}
	return nil
}

// ---- evaluation (scheduler leader, every 5 minutes)

// Evaluate checks every enabled rule once. One rule's failure never stops
// the others.
func (s *Service) Evaluate(ctx context.Context) error {
	var after uuid.UUID
	var firstErr error
	for {
		rules, err := s.st.AlertRules().Enabled(ctx, after, evalBatch)
		if err != nil {
			return fmt.Errorf("alert: list rules: %w", err)
		}
		for _, r := range rules {
			if err := s.evaluate(ctx, r); err != nil {
				s.log.WarnContext(ctx, "alert rule evaluation failed", slog.String("tenant_id", r.TenantID.String()),
					slog.String("alert_rule_id", r.ID.String()), slog.Any("error", err))
				if firstErr == nil {
					firstErr = err
				}
			}
			after = r.ID
		}
		if len(rules) < evalBatch || ctx.Err() != nil {
			return firstErr
		}
	}
}

// Value computes the rule's metric now: the failure rate (failed /
// accepted) or dispatch p95 (ms) over the window's hourly rollups (the
// window is widened to whole hours), or the tenant's platform SMS left
// today. ok is false with no data (no traffic, no latency samples).
func (s *Service) Value(ctx context.Context, r store.AlertRule, now time.Time) (float64, bool, error) {
	if r.Metric == store.AlertPlatformSMSRemaining {
		ten, err := s.st.Tenants().Get(ctx, r.TenantID)
		if err != nil {
			return 0, false, err
		}
		used, err := s.st.SMSLimits().Count(ctx, r.TenantID, now)
		if err != nil {
			return 0, false, err
		}
		return float64(max(ten.PlatformSMSDailyLimit-used, 0)), true, nil
	}
	q := store.MetricsQuery{ApplicationID: r.ApplicationID, From: now.Add(-time.Duration(r.WindowMinutes) * time.Minute).Truncate(time.Hour), To: now.Add(time.Hour)}
	if r.FilterWorkflow != nil {
		q.WorkflowKey = *r.FilterWorkflow
	}
	if r.FilterChannel != nil {
		q.Channel = *r.FilterChannel
	}
	rows, err := s.st.Rollups().Metrics(ctx, r.TenantID, q)
	if err != nil {
		return 0, false, err
	}
	var accepted, failed int64
	hist := make([]int64, len(store.LatencyBounds)+1)
	for _, row := range rows {
		accepted += row.Accepted
		failed += row.Failed
		for i, c := range row.Dispatch {
			hist[i] += c
		}
	}
	if r.Metric == store.AlertFailureRate {
		if accepted == 0 {
			return 0, false, nil
		}
		return float64(failed) / float64(accepted), true, nil
	}
	p := rollup.Estimate(hist)
	if p == nil {
		return 0, false, nil
	}
	return float64(p.P95), true, nil
}

// breached: below the threshold for SMS remaining, at or above it otherwise.
func breached(r store.AlertRule, v float64) bool {
	if r.Metric == store.AlertPlatformSMSRemaining {
		return v <= r.Threshold
	}
	return v >= r.Threshold
}

func (s *Service) evaluate(ctx context.Context, r store.AlertRule) error {
	now := s.now().UTC()
	v, ok, err := s.Value(ctx, r, now)
	if err != nil {
		return err
	}
	s.mEvaluated.Inc()
	breach := ok && breached(r, v)
	st := store.AlertState{State: r.State, Value: v, EvaluatedAt: now}
	cooled := r.LastFiredAt == nil || now.Sub(*r.LastFiredAt) >= time.Duration(r.CooldownMinutes)*time.Minute
	switch {
	case r.State == store.AlertOK && breach && cooled:
		st.State, st.SetFiredAt, st.LastFiredAt = store.AlertFiring, true, &now
	case r.State == store.AlertFiring && !breach:
		st.State = store.AlertOK
	}
	changed, err := s.st.AlertRules().SetState(ctx, r.TenantID, r.ID, r.State, st)
	if err != nil || !changed || st.State == r.State {
		return err
	}
	s.mTransition.WithLabelValues(st.State).Inc()
	if err := s.notify(ctx, r, st, now); err != nil {
		// Transient: put the state back so the next evaluation retries.
		s.mNotifyFail.WithLabelValues("retried").Inc()
		back := store.AlertState{State: r.State, Value: v, EvaluatedAt: now, SetFiredAt: true, LastFiredAt: r.LastFiredAt}
		if _, rerr := s.st.AlertRules().SetState(ctx, r.TenantID, r.ID, st.State, back); rerr != nil {
			return errors.Join(err, rerr)
		}
		return err
	}
	return nil
}

// notify triggers the rule's workflow in the application's prod
// environment (else staging, else dev). The rule's workflow failing
// validation (gone, inactive, payload schema) is logged and dropped, not
// retried; anything else is returned for a retry.
func (s *Service) notify(ctx context.Context, r store.AlertRule, st store.AlertState, now time.Time) error {
	if s.trig == nil {
		return nil
	}
	env, err := s.environment(ctx, r)
	if err != nil {
		return err
	}
	status := "firing"
	if st.State == store.AlertOK {
		status = "resolved"
	}
	rid := ids.Format(ids.AlertRule, r.ID)
	p := auth.Principal{TenantID: r.TenantID, ApplicationID: r.ApplicationID, EnvironmentID: env.ID, Environment: env.Name}
	req := trigger.Request{
		Workflow: r.Workflow, Source: "alert", ActorType: store.ActorSystem, ActorID: rid,
		IdempotencyKey: "alert:" + rid + ":" + status + ":" + strconv.FormatInt(now.UnixMilli(), 10),
		Recipients:     []trigger.Recipient{{ID: "alert:" + rid}},
		Payload: map[string]any{"alert": map[string]any{
			"rule_id": rid, "name": r.Name, "metric": r.Metric, "status": status, "value": st.Value,
			"threshold": r.Threshold, "window_minutes": r.WindowMinutes, "at": now.Format(time.RFC3339),
		}},
	}
	_, err = s.trig.Accept(ctx, p, req)
	var fe *tenant.FieldError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, trigger.ErrWorkflowNotFound), errors.Is(err, trigger.ErrWorkflowNotActive), errors.As(err, &fe):
		s.mNotifyFail.WithLabelValues("dropped").Inc()
		s.log.WarnContext(ctx, "alert workflow could not run", slog.String("tenant_id", r.TenantID.String()),
			slog.String("alert_rule_id", r.ID.String()), slog.Any("error", err))
		return nil
	}
	return fmt.Errorf("alert: trigger: %w", err)
}

func (s *Service) environment(ctx context.Context, r store.AlertRule) (store.Environment, error) {
	envs, err := s.st.Environments().List(ctx, r.TenantID, r.ApplicationID)
	if err != nil {
		return store.Environment{}, err
	}
	for _, want := range []store.EnvironmentName{store.EnvProd, store.EnvStaging, store.EnvDev} {
		for _, e := range envs {
			if e.Name == want {
				return e, nil
			}
		}
	}
	return store.Environment{}, fmt.Errorf("alert: application has no environment: %w", store.ErrNotFound)
}
