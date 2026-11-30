package httptransport

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/ids"
	"github.com/ticatwolves/notifex/internal/runs"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/tenant"
	"github.com/ticatwolves/notifex/internal/trigger"
)

// RunsAdmin is what the console run routes need from internal/runs.
type RunsAdmin interface {
	List(ctx context.Context, a tenant.Actor, appID uuid.UUID, q runs.Query) ([]runs.Summary, error)
	Get(ctx context.Context, a tenant.Actor, appID, id uuid.UUID) (runs.View, error)
	GetNotification(ctx context.Context, a tenant.Actor, appID, id uuid.UUID) (trigger.NotificationView, error)
	Cancel(ctx context.Context, a tenant.Actor, appID, id uuid.UUID) (runs.View, error)
	Replay(ctx context.Context, a tenant.Actor, appID, id uuid.UUID) (trigger.NotificationView, error)
}

var runStatuses = map[string]store.RunStatus{
	"accepted": store.RunAccepted, "processing": store.RunProcessing, "completed": store.RunCompleted,
	"partially_failed": store.RunPartiallyFailed, "failed": store.RunFailed, "canceled": store.RunCanceled,
}

// runQuery parses the run-list filters shared by the data plane and the console.
func runQuery(c *gin.Context) (trigger.RunQuery, bool) {
	var q trigger.RunQuery
	p, ok := pageParams(c, ids.Run)
	if !ok {
		return q, false
	}
	q.Page = p
	if v := c.Query("workflow"); v != "" {
		if len(v) > 63 {
			writeError(c, http.StatusBadRequest, "validation_failed", "workflow must be at most 63 characters")
			return q, false
		}
		q.Workflow = v
	}
	if v := c.Query("status"); v != "" {
		st, ok := runStatuses[v]
		if !ok {
			writeError(c, http.StatusBadRequest, "validation_failed", "status must be accepted, processing, completed, partially_failed, failed or canceled")
			return q, false
		}
		q.Status = &st
	}
	for _, f := range []struct {
		name string
		dst  **time.Time
	}{{"from", &q.From}, {"to", &q.To}} {
		if v := c.Query(f.name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				writeError(c, http.StatusBadRequest, "validation_failed", f.name+" must be an RFC 3339 date-time")
				return q, false
			}
			*f.dst = &t
		}
	}
	return q, true
}

func runCursor(list []trigger.RunSummary, p store.Page) any {
	if len(list) == p.Limit {
		return ids.Format(ids.Run, list[len(list)-1].Run.ID)
	}
	return nil
}

func countsJSON(c store.RunCounts) gin.H {
	return gin.H{"total": c.Total, "pending": c.Pending, "sent": c.Sent, "delivered": c.Delivered,
		"failed": c.Failed, "canceled": c.Canceled, "other": c.Other}
}

func runSummaryJSON(r trigger.RunSummary, env store.EnvironmentName) gin.H {
	out := gin.H{
		"id": ids.Format(ids.Run, r.Run.ID), "workflow": r.Run.WorkflowKey, "status": string(r.Run.Status),
		"source": r.Run.Source, "created_at": r.Run.CreatedAt.UTC(), "schedule_at": utcPtr(r.Run.ScheduleAt),
		"terminal_at": utcPtr(r.Run.TerminalAt), "counts": countsJSON(r.Counts),
	}
	if env != "" {
		out["environment"] = string(env)
	}
	return out
}

func runJSON(v trigger.RunView) gin.H {
	return gin.H{
		"id": ids.Format(ids.Run, v.Run.ID), "workflow": v.Run.WorkflowKey, "status": string(v.Run.Status),
		"source": v.Run.Source, "created_at": v.Run.CreatedAt.UTC(), "schedule_at": utcPtr(v.Run.ScheduleAt),
		"terminal_at": utcPtr(v.Run.TerminalAt), "counts": countsJSON(v.Counts), "notifications": outcomesJSON(v.Notifications),
	}
}

func notificationJSON(v trigger.NotificationView) gin.H {
	n := v.Notification
	evs := make([]gin.H, len(v.Events))
	for i, e := range v.Events {
		ev := gin.H{"type": e.Type, "at": e.CreatedAt.UTC()}
		if e.Detail != nil {
			ev["detail"] = e.Detail
		}
		evs[i] = ev
	}
	out := gin.H{
		"id": ids.Format(ids.Notification, n.ID), "run_id": ids.Format(ids.Run, n.RunID), "channel": n.Channel,
		"status": n.Status, "recipient_masked": n.RecipientMasked, "attempt": n.Attempt,
		"payload_expired": n.PurgedAt != nil, "created_at": n.CreatedAt.UTC(), "terminal_at": utcPtr(n.TerminalAt), "events": evs,
	}
	if n.RecipientRef != "" {
		out["recipient_ref"] = n.RecipientRef
	}
	if n.LastErrorCode != "" {
		out["last_error"] = gin.H{"code": n.LastErrorCode, "message": n.LastError}
	}
	if n.ReplayOf != nil {
		out["replay_of"] = ids.Format(ids.Notification, *n.ReplayOf)
	}
	return out
}

var pRun = idSpec{"run_id", ids.Run}
var pNotif = idSpec{"notification_id", ids.Notification}

func registerRuns(one *gin.RouterGroup, rs RunsAdmin) {
	app := one.Group("/applications/:application_id")
	app.GET("/runs", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp)
		if !ok {
			return
		}
		tq, ok := runQuery(c)
		if !ok {
			return
		}
		q := runs.Query{Workflow: tq.Workflow, Status: tq.Status, From: tq.From, To: tq.To, Page: tq.Page}
		if v := c.Query("environment"); v != "" {
			env := store.EnvironmentName(v)
			if env != store.EnvDev && env != store.EnvStaging && env != store.EnvProd {
				writeError(c, http.StatusBadRequest, "validation_failed", "environment must be dev, staging or prod")
				return
			}
			q.Environment = &env
		}
		list, err := rs.List(c.Request.Context(), actor(c), id[0], q)
		if err != nil {
			consoleError(c, err)
			return
		}
		out := make([]gin.H, len(list))
		sums := make([]trigger.RunSummary, len(list))
		for i, r := range list {
			out[i] = runSummaryJSON(r.RunSummary, r.Environment)
			sums[i] = r.RunSummary
		}
		c.JSON(http.StatusOK, gin.H{"data": out, "next_cursor": runCursor(sums, q.Page)})
	})
	app.GET("/runs/:run_id", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp, pRun)
		if !ok {
			return
		}
		v, err := rs.Get(c.Request.Context(), actor(c), id[0], id[1])
		if err != nil {
			consoleError(c, err)
			return
		}
		c.JSON(http.StatusOK, runJSON(v.RunView))
	})
	// Console cancel and replay (ADR-017 §8): the data-plane rules and
	// errors (dataError), authorized by notifications.operate.
	app.POST("/runs/:run_id/cancel", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp, pRun)
		if !ok {
			return
		}
		v, err := rs.Cancel(c.Request.Context(), actor(c), id[0], id[1])
		if err != nil {
			dataError(c, err)
			return
		}
		c.JSON(http.StatusOK, runJSON(v.RunView))
	})
	app.POST("/notifications/:notification_id/replay", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp, pNotif)
		if !ok {
			return
		}
		v, err := rs.Replay(c.Request.Context(), actor(c), id[0], id[1])
		if err != nil {
			dataError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, notificationJSON(v))
	})
	app.GET("/notifications/:notification_id", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp, pNotif)
		if !ok {
			return
		}
		v, err := rs.GetNotification(c.Request.Context(), actor(c), id[0], id[1])
		if err != nil {
			consoleError(c, err)
			return
		}
		c.JSON(http.StatusOK, notificationJSON(v))
	})
}
