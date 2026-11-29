package entstore

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/ent"
	"github.com/ticatwolves/notifex/ent/alertrule"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/tenantscope"
)

type alertRules struct{ c *ent.Client }

// AlertRules implements store.Store.
func (s *Store) AlertRules() store.AlertRuleStore { return alertRules{s.client} }

func toAlertRule(r *ent.AlertRule) store.AlertRule {
	return store.AlertRule{ID: r.ID, TenantID: store.TenantID(r.TenantID), ApplicationID: r.ApplicationID, Name: r.Name,
		Metric: string(r.Metric), Threshold: r.Threshold, WindowMinutes: r.WindowMinutes, CooldownMinutes: r.CooldownMinutes,
		FilterWorkflow: r.FilterWorkflow, FilterChannel: r.FilterChannel, Workflow: r.Workflow, Enabled: r.Enabled,
		State: string(r.State), LastFiredAt: r.LastFiredAt, LastEvaluatedAt: r.LastEvaluatedAt, LastValue: r.LastValue,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

func (s alertRules) Create(ctx context.Context, tid store.TenantID, r store.AlertRule) (store.AlertRule, error) {
	row, err := s.c.AlertRule.Create().SetTenantID(tid.UUID()).SetApplicationID(r.ApplicationID).SetName(r.Name).
		SetMetric(alertrule.Metric(r.Metric)).SetThreshold(r.Threshold).SetWindowMinutes(r.WindowMinutes).
		SetCooldownMinutes(r.CooldownMinutes).SetNillableFilterWorkflow(r.FilterWorkflow).SetNillableFilterChannel(r.FilterChannel).
		SetWorkflow(r.Workflow).SetEnabled(r.Enabled).Save(scoped(ctx, tid))
	if err != nil {
		return store.AlertRule{}, fmt.Errorf("alert_rules.create: %w", mapErr(err, opCreate))
	}
	return toAlertRule(row), nil
}

func (s alertRules) Get(ctx context.Context, tid store.TenantID, appID, id uuid.UUID) (store.AlertRule, error) {
	row, err := s.c.AlertRule.Query().Where(alertrule.TenantID(tid.UUID()), alertrule.ApplicationID(appID), alertrule.ID(id)).Only(scoped(ctx, tid))
	if err != nil {
		return store.AlertRule{}, fmt.Errorf("alert_rules.get: %w", mapErr(err, opRead))
	}
	return toAlertRule(row), nil
}

func (s alertRules) List(ctx context.Context, tid store.TenantID, appID uuid.UUID) ([]store.AlertRule, error) {
	rows, err := s.c.AlertRule.Query().Where(alertrule.TenantID(tid.UUID()), alertrule.ApplicationID(appID)).
		Order(ent.Asc(alertrule.FieldID)).Limit(store.MaxPageSize).All(scoped(ctx, tid))
	if err != nil {
		return nil, fmt.Errorf("alert_rules.list: %w", mapErr(err, opRead))
	}
	return mapSlice(rows, toAlertRule), nil
}

func (s alertRules) Update(ctx context.Context, tid store.TenantID, appID, id uuid.UUID, p store.AlertRulePatch) (store.AlertRule, error) {
	u := s.c.AlertRule.Update().Where(alertrule.TenantID(tid.UUID()), alertrule.ApplicationID(appID), alertrule.ID(id)).SetUpdatedAt(time.Now().UTC())
	if p.Name != nil {
		u.SetName(*p.Name)
	}
	if p.Threshold != nil {
		u.SetThreshold(*p.Threshold)
	}
	if p.WindowMinutes != nil {
		u.SetWindowMinutes(*p.WindowMinutes)
	}
	if p.CooldownMinutes != nil {
		u.SetCooldownMinutes(*p.CooldownMinutes)
	}
	switch {
	case p.ClearFilterWorkflow:
		u.ClearFilterWorkflow()
	case p.FilterWorkflow != nil:
		u.SetFilterWorkflow(*p.FilterWorkflow)
	}
	switch {
	case p.ClearFilterChannel:
		u.ClearFilterChannel()
	case p.FilterChannel != nil:
		u.SetFilterChannel(*p.FilterChannel)
	}
	if p.Workflow != nil {
		u.SetWorkflow(*p.Workflow)
	}
	if p.Enabled != nil {
		u.SetEnabled(*p.Enabled)
	}
	n, err := u.Save(scoped(ctx, tid))
	if err != nil {
		return store.AlertRule{}, fmt.Errorf("alert_rules.update: %w", mapErr(err, opWrite))
	}
	if n == 0 {
		return store.AlertRule{}, fmt.Errorf("alert_rules.update: %w", store.ErrNotFound)
	}
	return s.Get(ctx, tid, appID, id)
}

func (s alertRules) Delete(ctx context.Context, tid store.TenantID, appID, id uuid.UUID) error {
	n, err := s.c.AlertRule.Delete().Where(alertrule.TenantID(tid.UUID()), alertrule.ApplicationID(appID), alertrule.ID(id)).Exec(scoped(ctx, tid))
	if err != nil {
		return fmt.Errorf("alert_rules.delete: %w", mapErr(err, opWrite))
	}
	if n == 0 {
		return fmt.Errorf("alert_rules.delete: %w", store.ErrNotFound)
	}
	return nil
}

func (s alertRules) Enabled(ctx context.Context, after uuid.UUID, limit int) ([]store.AlertRule, error) {
	q := s.c.AlertRule.Query().Where(alertrule.Enabled(true))
	if after != uuid.Nil {
		q = q.Where(alertrule.IDGT(after))
	}
	rows, err := q.Order(ent.Asc(alertrule.FieldID)).Limit(limit).All(tenantscope.Bypass(ctx, tenantscope.ReasonAlertEvaluation))
	if err != nil {
		return nil, fmt.Errorf("alert_rules.enabled: %w", mapErr(err, opRead))
	}
	return mapSlice(rows, toAlertRule), nil
}

func (s alertRules) SetState(ctx context.Context, tid store.TenantID, id uuid.UUID, from string, st store.AlertState) (bool, error) {
	u := s.c.AlertRule.Update().Where(alertrule.TenantID(tid.UUID()), alertrule.ID(id), alertrule.StateEQ(alertrule.State(from))).
		SetState(alertrule.State(st.State)).SetLastValue(st.Value).SetLastEvaluatedAt(st.EvaluatedAt)
	if st.SetFiredAt {
		if st.LastFiredAt != nil {
			u.SetLastFiredAt(*st.LastFiredAt)
		} else {
			u.ClearLastFiredAt()
		}
	}
	n, err := u.Save(scoped(ctx, tid))
	if err != nil {
		return false, fmt.Errorf("alert_rules.set_state: %w", mapErr(err, opWrite))
	}
	return n == 1, nil
}
