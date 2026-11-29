package httptransport

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/ids"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/tenant"
)

// AlertAdmin is what the alert rule routes need from internal/alert.
type AlertAdmin interface {
	List(ctx context.Context, a tenant.Actor, appID uuid.UUID) ([]store.AlertRule, error)
	Get(ctx context.Context, a tenant.Actor, appID, id uuid.UUID) (store.AlertRule, error)
	Create(ctx context.Context, a tenant.Actor, appID uuid.UUID, r store.AlertRule) (store.AlertRule, error)
	Update(ctx context.Context, a tenant.Actor, appID, id uuid.UUID, p store.AlertRulePatch) (store.AlertRule, error)
	Delete(ctx context.Context, a tenant.Actor, appID, id uuid.UUID) error
}

var pAlert = idSpec{"alert_rule_id", ids.AlertRule}

func alertRuleJSON(r store.AlertRule) gin.H {
	return gin.H{
		"id": ids.Format(ids.AlertRule, r.ID), "name": r.Name, "metric": r.Metric, "threshold": r.Threshold,
		"window_minutes": r.WindowMinutes, "cooldown_minutes": r.CooldownMinutes, "filter_workflow": r.FilterWorkflow,
		"filter_channel": r.FilterChannel, "workflow": r.Workflow, "enabled": r.Enabled, "state": r.State,
		"last_fired_at": utcPtr(r.LastFiredAt), "last_value": r.LastValue, "created_at": r.CreatedAt.UTC(), "updated_at": r.UpdatedAt.UTC(),
	}
}

// nullableString reads an optional, nullable string: absent (nil, false),
// null (nil, true) or a value.
func nullableString(raw json.RawMessage) (*string, bool, bool) {
	if raw == nil {
		return nil, false, true
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true, true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, false, false
	}
	return &s, false, true
}

func registerAlerts(one *gin.RouterGroup, as AlertAdmin) {
	rules := one.Group("/applications/:application_id/alert-rules")
	rules.GET("", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp)
		if !ok {
			return
		}
		list, err := as.List(c.Request.Context(), actor(c), id[0])
		if err != nil {
			consoleError(c, err)
			return
		}
		out := make([]gin.H, len(list))
		for i, r := range list {
			out[i] = alertRuleJSON(r)
		}
		c.JSON(http.StatusOK, gin.H{"data": out})
	})
	rules.POST("", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp)
		if !ok {
			return
		}
		var in struct {
			Name            string  `json:"name"`
			Metric          string  `json:"metric"`
			Threshold       float64 `json:"threshold"`
			WindowMinutes   int     `json:"window_minutes"`
			CooldownMinutes *int    `json:"cooldown_minutes"`
			FilterWorkflow  *string `json:"filter_workflow"`
			FilterChannel   *string `json:"filter_channel"`
			Workflow        string  `json:"workflow"`
			Enabled         *bool   `json:"enabled"`
		}
		if !bindJSON(c, &in) {
			return
		}
		r := store.AlertRule{Name: in.Name, Metric: in.Metric, Threshold: in.Threshold, WindowMinutes: in.WindowMinutes,
			FilterWorkflow: in.FilterWorkflow, FilterChannel: in.FilterChannel, Workflow: in.Workflow, Enabled: true}
		if in.CooldownMinutes != nil {
			r.CooldownMinutes = *in.CooldownMinutes
		}
		if in.Enabled != nil {
			r.Enabled = *in.Enabled
		}
		created, err := as.Create(c.Request.Context(), actor(c), id[0], r)
		if err != nil {
			consoleError(c, err)
			return
		}
		c.JSON(http.StatusCreated, alertRuleJSON(created))
	})
	one1 := rules.Group("/:alert_rule_id")
	one1.GET("", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp, pAlert)
		if !ok {
			return
		}
		r, err := as.Get(c.Request.Context(), actor(c), id[0], id[1])
		if err != nil {
			consoleError(c, err)
			return
		}
		c.JSON(http.StatusOK, alertRuleJSON(r))
	})
	one1.PATCH("", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp, pAlert)
		if !ok {
			return
		}
		var in struct {
			Name            *string         `json:"name"`
			Threshold       *float64        `json:"threshold"`
			WindowMinutes   *int            `json:"window_minutes"`
			CooldownMinutes *int            `json:"cooldown_minutes"`
			FilterWorkflow  json.RawMessage `json:"filter_workflow"` // absent: unchanged; null: none
			FilterChannel   json.RawMessage `json:"filter_channel"`
			Workflow        *string         `json:"workflow"`
			Enabled         *bool           `json:"enabled"`
		}
		if !bindJSON(c, &in) {
			return
		}
		p := store.AlertRulePatch{Name: in.Name, Threshold: in.Threshold, WindowMinutes: in.WindowMinutes,
			CooldownMinutes: in.CooldownMinutes, Workflow: in.Workflow, Enabled: in.Enabled}
		var ok1, ok2 bool
		p.FilterWorkflow, p.ClearFilterWorkflow, ok1 = nullableString(in.FilterWorkflow)
		p.FilterChannel, p.ClearFilterChannel, ok2 = nullableString(in.FilterChannel)
		if !ok1 || !ok2 {
			writeError(c, http.StatusBadRequest, "validation_failed", "filter_workflow and filter_channel must be strings or null")
			return
		}
		if p.Name == nil && p.Threshold == nil && p.WindowMinutes == nil && p.CooldownMinutes == nil && p.Workflow == nil &&
			p.Enabled == nil && in.FilterWorkflow == nil && in.FilterChannel == nil {
			writeError(c, http.StatusBadRequest, "validation_failed", "nothing to update")
			return
		}
		r, err := as.Update(c.Request.Context(), actor(c), id[0], id[1], p)
		if err != nil {
			consoleError(c, err)
			return
		}
		c.JSON(http.StatusOK, alertRuleJSON(r))
	})
	one1.DELETE("", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp, pAlert)
		if !ok {
			return
		}
		if err := as.Delete(c.Request.Context(), actor(c), id[0], id[1]); err != nil {
			consoleError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
}
