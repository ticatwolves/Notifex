package httptransport

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/ticatwolves/notifex/internal/ids"
	"github.com/ticatwolves/notifex/internal/rollup"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/tenant"
)

// RollupReads is what the metrics, failures and usage routes need from
// internal/rollup.
type RollupReads interface {
	Metrics(ctx context.Context, a tenant.Actor, appID uuid.UUID, q rollup.MetricsQuery) ([]rollup.Series, error)
	Failures(ctx context.Context, a tenant.Actor, appID uuid.UUID, q rollup.FailureQuery) (rollup.FailureReport, error)
	Usage(ctx context.Context, a tenant.Actor, from, to time.Time) (rollup.UsageReport, error)
}

var channels = map[string]bool{"email": true, "sms": true, "push": true, "slack": true, "outlook": true, "whatsapp": true, "webhook": true}

// window parses the required from/to date-times.
func window(c *gin.Context, layout, what string) (time.Time, time.Time, bool) {
	var out [2]time.Time
	for i, name := range []string{"from", "to"} {
		t, err := time.Parse(layout, c.Query(name))
		if err != nil {
			writeError(c, http.StatusBadRequest, "validation_failed", name+" is required and must be "+what)
			return time.Time{}, time.Time{}, false
		}
		out[i] = t.UTC()
	}
	return out[0], out[1], true
}

// rollupFilter parses environment, workflow and channel.
func rollupFilter(c *gin.Context) (rollup.Filter, bool) {
	var f rollup.Filter
	if v := c.Query("environment"); v != "" {
		env := store.EnvironmentName(v)
		if env != store.EnvDev && env != store.EnvStaging && env != store.EnvProd {
			writeError(c, http.StatusBadRequest, "validation_failed", "environment must be dev, staging or prod")
			return f, false
		}
		f.Environment = &env
	}
	if v := c.Query("workflow"); v != "" {
		if len(v) > 63 {
			writeError(c, http.StatusBadRequest, "validation_failed", "workflow must be at most 63 characters")
			return f, false
		}
		f.Workflow = v
	}
	if v := c.Query("channel"); v != "" {
		if !channels[v] {
			writeError(c, http.StatusBadRequest, "validation_failed", "channel is not a known channel")
			return f, false
		}
		f.Channel = v
	}
	return f, true
}

func percentilesJSON(p *rollup.Percentiles) any {
	if p == nil {
		return nil
	}
	return gin.H{"p50": p.P50, "p95": p.P95, "p99": p.P99}
}

func registerRollups(one *gin.RouterGroup, rr RollupReads) {
	app := one.Group("/applications/:application_id")
	app.GET("/metrics", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp)
		if !ok {
			return
		}
		from, to, ok := window(c, time.RFC3339, "an RFC 3339 date-time")
		if !ok {
			return
		}
		q := rollup.MetricsQuery{From: from, To: to}
		switch c.DefaultQuery("granularity", "hour") {
		case "hour":
		case "day":
			q.Daily = true
		default:
			writeError(c, http.StatusBadRequest, "validation_failed", "granularity must be hour or day")
			return
		}
		switch g := c.Query("group_by"); g {
		case "", "workflow", "channel", "environment":
			q.GroupBy = g
		default:
			writeError(c, http.StatusBadRequest, "validation_failed", "group_by must be workflow, channel or environment")
			return
		}
		if q.Filter, ok = rollupFilter(c); !ok {
			return
		}
		series, err := rr.Metrics(c.Request.Context(), actor(c), id[0], q)
		if err != nil {
			consoleError(c, err)
			return
		}
		out := make([]gin.H, len(series))
		for i, s := range series {
			pts := make([]gin.H, len(s.Points))
			for j, p := range s.Points {
				pts[j] = gin.H{"at": p.At, "accepted": p.Accepted, "sent": p.Sent, "delivered": p.Delivered, "failed": p.Failed,
					"sent_unconfirmed": p.SentUnconfirmed, "expired": p.Expired, "canceled": p.Canceled,
					"dispatch_latency_ms": percentilesJSON(p.Dispatch), "delivery_latency_ms": percentilesJSON(p.Delivery)}
			}
			out[i] = gin.H{"points": pts}
			if q.GroupBy != "" {
				out[i]["group"] = s.Group
			}
		}
		g := "hour"
		if q.Daily {
			g = "day"
		}
		c.JSON(http.StatusOK, gin.H{"granularity": g, "series": out})
	})
	app.GET("/failures", func(c *gin.Context) {
		id, ok := pathIDs(c, pApp)
		if !ok {
			return
		}
		from, to, ok := window(c, time.RFC3339, "an RFC 3339 date-time")
		if !ok {
			return
		}
		p, ok := pageParams(c, ids.Notification)
		if !ok {
			return
		}
		q := rollup.FailureQuery{From: from, To: to, Page: p}
		if v := c.Query("code"); v != "" {
			if len(v) > 64 {
				writeError(c, http.StatusBadRequest, "validation_failed", "code must be at most 64 characters")
				return
			}
			q.Code = v
		}
		if q.Filter, ok = rollupFilter(c); !ok {
			return
		}
		r, err := rr.Failures(c.Request.Context(), actor(c), id[0], q)
		if err != nil {
			consoleError(c, err)
			return
		}
		codes := make([]gin.H, len(r.Codes))
		for i, cc := range r.Codes {
			codes[i] = gin.H{"code": cc.Code, "count": cc.Count}
		}
		out := gin.H{"codes": codes}
		if r.Notifications != nil {
			ns := make([]gin.H, len(r.Notifications))
			for i, n := range r.Notifications {
				h := gin.H{"id": ids.Format(ids.Notification, n.ID), "channel": n.Channel, "status": n.Status}
				if n.RecipientRef != "" {
					h["recipient_ref"] = n.RecipientRef
				}
				if n.LastErrorCode != "" {
					h["error"] = gin.H{"code": n.LastErrorCode, "message": n.LastError}
				}
				ns[i] = h
			}
			out["notifications"] = ns
			var next any
			if len(r.Notifications) == p.Limit {
				next = ids.Format(ids.Notification, r.Notifications[len(r.Notifications)-1].ID)
			}
			out["next_cursor"] = next
		}
		c.JSON(http.StatusOK, out)
	})
	one.GET("/usage", func(c *gin.Context) {
		from, to, ok := window(c, time.DateOnly, "a date (YYYY-MM-DD)")
		if !ok {
			return
		}
		rep, err := rr.Usage(c.Request.Context(), actor(c), from, to)
		if err != nil {
			consoleError(c, err)
			return
		}
		out := make([]gin.H, len(rep.Days))
		for i, u := range rep.Days {
			out[i] = gin.H{"day": u.Day.Format(time.DateOnly), "channel": u.Channel, "credential_mode": u.CredentialMode,
				"billing_basis": u.BillingBasis, "count": u.Count}
		}
		sms := rep.PlatformSMS
		c.JSON(http.StatusOK, gin.H{"data": out, "platform_sms": gin.H{"limit": sms.Limit, "used_today": sms.UsedToday, "remaining": sms.Remaining}})
	})
}
