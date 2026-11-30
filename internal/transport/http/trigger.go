package httptransport

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/auth"
	"github.com/ticatwolves/notifex/internal/ids"
	"github.com/ticatwolves/notifex/internal/ratelimit"
	"github.com/ticatwolves/notifex/internal/trigger"
)

// TriggerAPI is what the data-plane routes need from internal/trigger.
type TriggerAPI interface {
	Accept(ctx context.Context, p auth.Principal, req trigger.Request) (trigger.Result, error)
	GetRun(ctx context.Context, p auth.Principal, id uuid.UUID) (trigger.RunView, error)
	ListRuns(ctx context.Context, p auth.Principal, q trigger.RunQuery) ([]trigger.RunSummary, error)
	GetNotification(ctx context.Context, p auth.Principal, id uuid.UUID) (trigger.NotificationView, error)
	CancelRun(ctx context.Context, p auth.Principal, id uuid.UUID) (trigger.RunView, error)
	Replay(ctx context.Context, p auth.Principal, id uuid.UUID) (trigger.NotificationView, error)
	DescribeWorkflow(ctx context.Context, p auth.Principal, key string) (trigger.WorkflowInfo, error)
}

var workflowKeyRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9_-]{0,61}[a-z0-9])?$`)

var idempotencyKeyRE = regexp.MustCompile(`^[A-Za-z0-9_.:-]{8,128}$`)

// requireScope allows keys with no scopes (full access, as before scopes
// were enforced) or keys that list the scope.
func requireScope(scope string) gin.HandlerFunc {
	return func(c *gin.Context) {
		p := principal(c)
		if len(p.Scopes) == 0 {
			c.Next()
			return
		}
		for _, s := range p.Scopes {
			if s == scope {
				c.Next()
				return
			}
		}
		writeError(c, http.StatusForbidden, "forbidden", "this API key lacks the "+scope+" scope")
	}
}

// perKey rate-limits by API key (per process, ADR-014 §8).
func perKey(l *ratelimit.Limiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		if ok, retry := l.Allow(principal(c).APIKeyID.String()); !ok {
			rateLimited(c, "rate_limited", retry)
			return
		}
		c.Next()
	}
}

func registerTrigger(r *gin.Engine, d Deps) {
	key := requireAPIKey(d.APIKeys, d.Limits.APIKeyFail)
	t := d.Triggers

	r.POST("/v1/trigger", key, requireScope("trigger"), perKey(d.Limits.Trigger), func(c *gin.Context) {
		var req trigger.Request
		if !bindJSON(c, &req) {
			return
		}
		if k := c.GetHeader("Idempotency-Key"); k != "" {
			if !idempotencyKeyRE.MatchString(k) {
				writeError(c, http.StatusBadRequest, "validation_failed", "Idempotency-Key must be 8-128 characters of letters, digits and _ . : -")
				return
			}
			req.IdempotencyKey = k
		}
		req.Source = trigger.SourceFromClient(c.GetHeader("Notifex-Client"), "rest")
		res, err := t.Accept(c.Request.Context(), principal(c), req)
		if err != nil {
			dataError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{
			"run_id": ids.Format(ids.Run, res.Run.ID), "status": string(res.Run.Status), "notifications": outcomesJSON(res.Notifications),
		})
	})
	r.GET("/v1/workflows/:workflow_key", key, requireScope("read"), func(c *gin.Context) {
		k := c.Param("workflow_key")
		if !workflowKeyRE.MatchString(k) { // can't exist
			dataError(c, trigger.ErrWorkflowNotFound)
			return
		}
		w, err := t.DescribeWorkflow(c.Request.Context(), principal(c), k)
		if err != nil {
			dataError(c, err)
			return
		}
		out := gin.H{
			"key": w.Key, "name": w.Name, "status": string(w.Status), "payload_schema": w.PayloadSchema,
			"channels": w.Channels, "exposed_to_terraform": w.ExposedToTerraform,
		}
		if w.Description != "" {
			out["description"] = w.Description
		}
		c.JSON(http.StatusOK, out)
	})
	r.GET("/v1/runs", key, requireScope("read"), func(c *gin.Context) {
		q, ok := runQuery(c)
		if !ok {
			return
		}
		list, err := t.ListRuns(c.Request.Context(), principal(c), q)
		if err != nil {
			dataError(c, err)
			return
		}
		env := principal(c).Environment
		out := make([]gin.H, len(list))
		for i, r := range list {
			out[i] = runSummaryJSON(r, env)
		}
		c.JSON(http.StatusOK, gin.H{"data": out, "next_cursor": runCursor(list, q.Page)})
	})
	r.GET("/v1/runs/:run_id", key, requireScope("read"), func(c *gin.Context) {
		id, ok := pathID(c, "run_id", ids.Run)
		if !ok {
			return
		}
		v, err := t.GetRun(c.Request.Context(), principal(c), id)
		if err != nil {
			dataError(c, err)
			return
		}
		c.JSON(http.StatusOK, runJSON(v))
	})
	r.POST("/v1/runs/:run_id/cancel", key, requireScope("trigger"), perKey(d.Limits.Trigger), func(c *gin.Context) {
		id, ok := pathID(c, "run_id", ids.Run)
		if !ok {
			return
		}
		v, err := t.CancelRun(c.Request.Context(), principal(c), id)
		if err != nil {
			dataError(c, err)
			return
		}
		c.JSON(http.StatusOK, runJSON(v))
	})
	r.POST("/v1/notifications/:notification_id/replay", key, requireScope("trigger"), perKey(d.Limits.Trigger), func(c *gin.Context) {
		id, ok := pathID(c, "notification_id", ids.Notification)
		if !ok {
			return
		}
		v, err := t.Replay(c.Request.Context(), principal(c), id)
		if err != nil {
			dataError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, notificationJSON(v))
	})
	r.GET("/v1/notifications/:notification_id", key, requireScope("read"), func(c *gin.Context) {
		id, ok := pathID(c, "notification_id", ids.Notification)
		if !ok {
			return
		}
		v, err := t.GetNotification(c.Request.Context(), principal(c), id)
		if err != nil {
			dataError(c, err)
			return
		}
		c.JSON(http.StatusOK, notificationJSON(v))
	})
}

func outcomesJSON(os []trigger.Outcome) []gin.H {
	out := make([]gin.H, len(os))
	for i, o := range os {
		h := gin.H{"id": ids.Format(ids.Notification, o.ID), "channel": o.Channel, "status": o.Status}
		if o.RecipientRef != "" {
			h["recipient_ref"] = o.RecipientRef
		}
		if o.ErrorCode != "" {
			e := gin.H{"code": o.ErrorCode, "message": o.ErrorMessage}
			if o.RetryAfter != nil {
				e["retry_after"] = o.RetryAfter.UTC().Format(time.RFC3339)
			}
			h["error"] = e
		}
		out[i] = h
	}
	return out
}

// dataError maps trigger and store errors to the docs/03 codes.
func dataError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, trigger.ErrWorkflowNotFound):
		writeError(c, http.StatusNotFound, "workflow_not_found", "no workflow with this key in the API key's application")
	case errors.Is(err, trigger.ErrWorkflowNotActive):
		writeError(c, http.StatusConflict, "workflow_not_active", "the workflow is not active")
	case errors.Is(err, trigger.ErrWorkflowNotExposed):
		writeError(c, http.StatusForbidden, "workflow_not_exposed", "this workflow is not exposed to Terraform; expose it in the console to use it with a terraform key")
	case errors.Is(err, trigger.ErrKeyKindForbidden):
		writeError(c, http.StatusForbidden, "forbidden", "terraform keys can't cancel runs or replay notifications")
	case errors.Is(err, trigger.ErrIdempotencyConflict):
		writeError(c, http.StatusConflict, "idempotency_conflict", "this Idempotency-Key was used with a different request")
	case errors.Is(err, trigger.ErrPayloadExpired):
		writeError(c, http.StatusConflict, "payload_expired", "the payload was purged after the retention period; replay is no longer possible")
	case errors.Is(err, trigger.ErrReplayConflict):
		writeError(c, http.StatusConflict, "conflict", replayMessage(err))
	case errors.Is(err, trigger.ErrScheduleHorizon):
		writeError(c, http.StatusBadRequest, "schedule_horizon_exceeded", "schedule_at must be at most 7 days ahead")
	default: // validation (FieldError), not found, unavailable, internal
		consoleError(c, err)
	}
}

// replayMessage is the reason after the sentinel ("…: status delivered").
func replayMessage(err error) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, trigger.ErrReplayConflict.Error()+": "); i >= 0 {
		return "this notification can't be replayed: " + msg[i+len(trigger.ErrReplayConflict.Error())+2:]
	}
	return "this notification can't be replayed"
}
