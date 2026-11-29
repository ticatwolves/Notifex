package httptransport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/ids"
	"github.com/ticatwolves/notifex/internal/rollup"
	"github.com/ticatwolves/notifex/internal/store/storetest"
)

type runPage struct {
	Data []struct {
		ID          string         `json:"id"`
		Workflow    string         `json:"workflow"`
		Environment string         `json:"environment"`
		Status      string         `json:"status"`
		Counts      map[string]int `json:"counts"`
	} `json:"data"`
	NextCursor *string `json:"next_cursor"`
}

func (e consoleEnv) runPage(path, token string) runPage {
	e.t.Helper()
	rec := e.do(call{method: "GET", path: path, token: token})
	require.Equal(e.t, 200, rec.Code, rec.Body.String())
	var p runPage
	require.NoError(e.t, json.Unmarshal(rec.Body.Bytes(), &p))
	return p
}

// TestRunReadsOverHTTP: the data-plane run list (the key's environment,
// filters, keyset pages, counts) and the console's run list, run detail and
// notification detail (any member, across environments). Every response
// is validated against the OpenAPI spec.
func TestRunReadsOverHTTP(t *testing.T) {
	t.Parallel()
	e := newConsoleEnv(t, Limits{}, nil)
	_, owner := e.account()
	base, key, devKey := e.dataPlane(owner, nil)
	body := map[string]any{"workflow": "order", "payload": map[string]any{"id": "A1"},
		"recipients": []map[string]any{{"id": "r1", "email": "a@example.com"}, {"id": "r2"}}}
	var runIDs []string
	for range 3 {
		code, res := e.trigger(triggerCall{key: key, body: body})
		require.Equal(t, 202, code, res)
		runIDs = append(runIDs, res["run_id"].(string))
	}
	code, devRun := e.trigger(triggerCall{key: devKey, body: body})
	require.Equal(t, 202, code)

	// Data plane: newest first, only the key's environment, with counts.
	p := e.runPage("/v1/runs", key)
	require.Len(t, p.Data, 3)
	assert.Equal(t, runIDs[2], p.Data[0].ID)
	assert.Equal(t, "prod", p.Data[0].Environment)
	assert.Equal(t, map[string]int{"total": 2, "pending": 1, "sent": 0, "delivered": 0, "failed": 1, "canceled": 0, "other": 0}, p.Data[0].Counts)
	assert.Nil(t, p.NextCursor)
	for _, r := range p.Data {
		assert.NotEqual(t, devRun["run_id"], r.ID, "other environment")
	}

	// Keyset pages.
	p = e.runPage("/v1/runs?limit=2", key)
	require.Len(t, p.Data, 2)
	require.NotNil(t, p.NextCursor)
	p2 := e.runPage("/v1/runs?limit=2&after="+*p.NextCursor, key)
	require.Len(t, p2.Data, 1)
	assert.Equal(t, runIDs[0], p2.Data[0].ID)

	// Filters.
	assert.Len(t, e.runPage("/v1/runs?workflow=order&status=accepted", key).Data, 3)
	assert.Empty(t, e.runPage("/v1/runs?status=completed", key).Data)
	assert.Empty(t, e.runPage("/v1/runs?workflow=invoice", key).Data)
	future := url.QueryEscape(time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	assert.Empty(t, e.runPage("/v1/runs?from="+future, key).Data)
	assert.Len(t, e.runPage("/v1/runs?to="+future, key).Data, 3)
	for _, q := range []string{"status=done", "from=yesterday", "limit=0", "after=ntf_1", "workflow=" + strings.Repeat("w", 64)} {
		assert.Equal(t, 400, e.do(call{method: "GET", path: "/v1/runs?" + q, token: key}).Code, q)
	}

	// Run detail carries counts and terminal_at.
	rec := e.do(call{method: "GET", path: "/v1/runs/" + runIDs[0], token: key})
	require.Equal(t, 200, rec.Code)
	assert.Contains(t, rec.Body.String(), `"counts":{`)
	assert.Contains(t, rec.Body.String(), `"terminal_at":null`)

	// Console: any member, across environments, with environment names.
	var apps struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(e.do(call{method: "GET", path: base + "/applications", token: owner}).Body.Bytes(), &apps))
	appPath := base + "/applications/" + apps.Data[0].ID
	addr, viewer := e.account()
	e.join(owner, strings.TrimPrefix(base, "/v1/admin/tenants/"), addr, viewer, "viewer")
	cp := e.runPage(appPath+"/runs", viewer)
	require.Len(t, cp.Data, 4)
	assert.Equal(t, devRun["run_id"], cp.Data[0].ID)
	assert.Equal(t, "dev", cp.Data[0].Environment)
	assert.Len(t, e.runPage(appPath+"/runs?environment=prod", viewer).Data, 3)
	assert.Empty(t, e.runPage(appPath+"/runs?environment=staging", viewer).Data)
	assert.Equal(t, 400, e.do(call{method: "GET", path: appPath + "/runs?environment=qa", token: viewer}).Code)

	rec = e.do(call{method: "GET", path: appPath + "/runs/" + devRun["run_id"].(string), token: viewer})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var run struct {
		Notifications []struct {
			ID string `json:"id"`
		} `json:"notifications"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &run))
	require.NotEmpty(t, run.Notifications)
	rec = e.do(call{method: "GET", path: appPath + "/notifications/" + run.Notifications[0].ID, token: viewer})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"recipient_masked":"a***@e***.com"`)
	assert.NotContains(t, rec.Body.String(), "a@example.com")
	assert.NotContains(t, rec.Body.String(), "A1")

	// Malformed ids are 404 like unknown ones.
	assert.Equal(t, 404, e.do(call{method: "GET", path: appPath + "/runs/ntf_1", token: viewer}).Code)
}

// TestCancelAndReplayOverHTTP: cancel returns the run (200, idempotent),
// replay returns the new notification (202) with replay_of; conflicts and
// purged payloads are 409 with their codes; both need the trigger scope.
func TestCancelAndReplayOverHTTP(t *testing.T) {
	t.Parallel()
	e := newConsoleEnv(t, Limits{}, nil)
	_, owner := e.account()
	_, key, devKey := e.dataPlane(owner, nil)
	body := map[string]any{"workflow": "order", "payload": map[string]any{"id": "A1"},
		"recipients": []map[string]any{{"id": "r1", "email": "a@example.com"}, {"id": "r2"}}}
	code, res := e.trigger(triggerCall{key: key, body: body})
	require.Equal(t, 202, code, res)
	runID := res["run_id"].(string)
	failed := res["notifications"].([]any)[1].(map[string]any)["id"].(string) // r2: no email

	rec := e.do(call{method: "POST", path: "/v1/notifications/" + failed + "/replay", token: key})
	require.Equal(t, 202, rec.Code, rec.Body.String())
	var replay map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &replay))
	assert.Equal(t, failed, replay["replay_of"])
	assert.Equal(t, "queued", replay["status"])
	rec = e.do(call{method: "POST", path: "/v1/notifications/" + failed + "/replay", token: key})
	assert.Equal(t, 409, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"conflict"`)
	assert.Contains(t, rec.Body.String(), "still pending")
	assert.Equal(t, 404, e.do(call{method: "POST", path: "/v1/notifications/" + failed + "/replay", token: devKey}).Code)

	rec = e.do(call{method: "POST", path: "/v1/runs/" + runID + "/cancel", token: key})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"status":"canceled"`)
	assert.Contains(t, rec.Body.String(), `"canceled":2`, "r1's email and the replay")
	require.Equal(t, 200, e.do(call{method: "POST", path: "/v1/runs/" + runID + "/cancel", token: key}).Code, "idempotent")
	assert.Equal(t, 404, e.do(call{method: "POST", path: "/v1/runs/" + runID + "/cancel", token: devKey}).Code)
	rec = e.do(call{method: "POST", path: "/v1/notifications/" + failed + "/replay", token: key})
	assert.Equal(t, 409, rec.Code, "canceled run")

	// Purged payload.
	code, res = e.trigger(triggerCall{key: key, body: body})
	require.Equal(t, 202, code)
	_, err := storetest.DB(t).ExecContext(context.Background(), `UPDATE runs SET payload = NULL, purged_at = now() WHERE id = $1`,
		mustParse(t, ids.Run, res["run_id"].(string)))
	require.NoError(t, err)
	rec = e.do(call{method: "POST", path: "/v1/notifications/" + res["notifications"].([]any)[1].(map[string]any)["id"].(string) + "/replay", token: key})
	assert.Equal(t, 409, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"payload_expired"`)

	// Scopes: read-only keys can't cancel or replay.
	_, owner2 := e.account()
	_, readOnly, _ := e.dataPlane(owner2, []string{"read"})
	assert.Equal(t, 403, e.do(call{method: "POST", path: "/v1/runs/" + runID + "/cancel", token: readOnly}).Code)
	assert.Equal(t, 403, e.do(call{method: "POST", path: "/v1/notifications/" + failed + "/replay", token: readOnly}).Code)
}

func mustParse(t *testing.T, k ids.Kind, s string) uuid.UUID {
	t.Helper()
	id, err := ids.Parse(k, s)
	require.NoError(t, err)
	return id
}

// TestRollupReadsOverHTTP: metrics, failures and usage responses match the
// spec after a rollup run; validation errors are 400; usage is admin/owner.
func TestRollupReadsOverHTTP(t *testing.T) {
	t.Parallel()
	e := newConsoleEnv(t, Limits{}, nil)
	_, owner := e.account()
	base, key, _ := e.dataPlane(owner, nil)
	body := map[string]any{"workflow": "order", "payload": map[string]any{"id": "A1"},
		"recipients": []map[string]any{{"id": "r1", "email": "a@example.com"}, {"id": "r2"}}}
	code, _ := e.trigger(triggerCall{key: key, body: body})
	require.Equal(t, 202, code)
	require.NoError(t, rollup.New(e.st, slog.New(slog.NewTextHandler(io.Discard, nil)), nil).Run(context.Background()))

	var apps struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(e.do(call{method: "GET", path: base + "/applications", token: owner}).Body.Bytes(), &apps))
	appPath := base + "/applications/" + apps.Data[0].ID
	from := url.QueryEscape(time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339))
	to := url.QueryEscape(time.Now().Add(time.Hour).UTC().Format(time.RFC3339))

	rec := e.do(call{method: "GET", path: appPath + "/metrics?group_by=channel&from=" + from + "&to=" + to, token: owner})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"group":"email"`)
	assert.Contains(t, rec.Body.String(), `"accepted":2`)
	rec = e.do(call{method: "GET", path: appPath + "/metrics?granularity=day&from=" + from + "&to=" + to, token: owner})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"granularity":"day"`)

	rec = e.do(call{method: "GET", path: appPath + "/failures?from=" + from + "&to=" + to, token: owner})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `{"code":"recipient_missing","count":1}`)
	rec = e.do(call{method: "GET", path: appPath + "/failures?code=recipient_missing&from=" + from + "&to=" + to, token: owner})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"notifications":[{`)
	assert.Contains(t, rec.Body.String(), `"next_cursor":null`)

	today := time.Now().UTC().Format(time.DateOnly)
	rec = e.do(call{method: "GET", path: base + "/usage?from=" + today + "&to=" + today, token: owner})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	addr, viewer := e.account()
	e.join(owner, strings.TrimPrefix(base, "/v1/admin/tenants/"), addr, viewer, "viewer")
	assert.Equal(t, 403, e.do(call{method: "GET", path: base + "/usage?from=" + today + "&to=" + today, token: viewer}).Code)
	assert.Equal(t, 200, e.do(call{method: "GET", path: appPath + "/metrics?from=" + from + "&to=" + to, token: viewer}).Code, "metrics: any member")

	for _, q := range []string{"", "from=" + from, "from=" + from + "&to=" + to + "&granularity=week", "from=" + from + "&to=" + to + "&group_by=tenant",
		"from=" + from + "&to=" + to + "&channel=fax", "from=" + to + "&to=" + from} {
		assert.Equal(t, 400, e.do(call{method: "GET", path: appPath + "/metrics?" + q, token: owner}).Code, q)
	}
	assert.Equal(t, 400, e.do(call{method: "GET", path: base + "/usage?from=yesterday&to=" + today, token: owner}).Code)
}

// TestAlertRulesOverHTTP: alert rule CRUD responses match the spec;
// validation is 400, writes need admin/owner.
func TestAlertRulesOverHTTP(t *testing.T) {
	t.Parallel()
	e := newConsoleEnv(t, Limits{}, nil)
	_, owner := e.account()
	base, _, _ := e.dataPlane(owner, nil)
	var apps struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(e.do(call{method: "GET", path: base + "/applications", token: owner}).Body.Bytes(), &apps))
	rules := base + "/applications/" + apps.Data[0].ID + "/alert-rules"

	r := e.post(owner, rules, map[string]any{"name": "Failures", "metric": "failure_rate", "threshold": 0.2, "window_minutes": 60,
		"workflow": "order", "filter_channel": "email"}, 201)
	assert.Equal(t, "ok", r["state"])
	assert.EqualValues(t, 60, r["cooldown_minutes"], "default cooldown")
	id := r["id"].(string)
	assert.True(t, strings.HasPrefix(id, "alr_"))
	rec := e.do(call{method: "GET", path: rules, token: owner})
	require.Equal(t, 200, rec.Code)
	assert.Contains(t, rec.Body.String(), id)
	rec = e.do(call{method: "PATCH", path: rules + "/" + id, token: owner, body: map[string]any{"filter_channel": nil, "threshold": 0.3}})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"filter_channel":null`)
	assert.Contains(t, rec.Body.String(), `"threshold":0.3`)
	assert.Equal(t, 400, e.do(call{method: "PATCH", path: rules + "/" + id, token: owner, body: map[string]any{}}).Code)
	assert.Equal(t, 400, e.do(call{method: "PATCH", path: rules + "/" + id, token: owner, body: map[string]any{"threshold": 3}}).Code)
	rec = e.do(call{method: "POST", path: rules, token: owner, body: map[string]any{"name": "x", "metric": "failure_rate", "threshold": 0.2,
		"window_minutes": 60, "workflow": "nope"}})
	assert.Equal(t, 400, rec.Code)
	assert.Contains(t, rec.Body.String(), "workflow must be a workflow of this application")

	addr, dev := e.account()
	e.join(owner, strings.TrimPrefix(base, "/v1/admin/tenants/"), addr, dev, "developer")
	assert.Equal(t, 200, e.do(call{method: "GET", path: rules + "/" + id, token: dev}).Code, "any member reads")
	assert.Equal(t, 403, e.do(call{method: "DELETE", path: rules + "/" + id, token: dev}).Code)
	assert.Equal(t, 204, e.do(call{method: "DELETE", path: rules + "/" + id, token: owner}).Code)
	assert.Equal(t, 404, e.do(call{method: "GET", path: rules + "/" + id, token: owner}).Code)
}

// TestConsoleCancelReplayOverHTTP: developers and up cancel and replay from
// the console in any environment of the application, audited as the user;
// viewers can't; errors match the data plane; usage carries platform_sms.
func TestConsoleCancelReplayOverHTTP(t *testing.T) {
	t.Parallel()
	e := newConsoleEnv(t, Limits{}, nil)
	_, owner := e.account()
	base, _, devKey := e.dataPlane(owner, nil)
	var apps struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(e.do(call{method: "GET", path: base + "/applications", token: owner}).Body.Bytes(), &apps))
	appPath := base + "/applications/" + apps.Data[0].ID
	tid := strings.TrimPrefix(base, "/v1/admin/tenants/")
	body := map[string]any{"workflow": "order", "payload": map[string]any{"id": "A1"},
		"recipients": []map[string]any{{"id": "r1", "email": "a@example.com"}, {"id": "r2"}}}
	// A dev-environment run: the console isn't bound to one environment.
	code, res := e.trigger(triggerCall{key: devKey, body: body})
	require.Equal(t, 202, code)
	runID := res["run_id"].(string)
	failed := res["notifications"].([]any)[1].(map[string]any)["id"].(string)

	vAddr, viewer := e.account()
	e.join(owner, tid, vAddr, viewer, "viewer")
	dAddr, dev := e.account()
	e.join(owner, tid, dAddr, dev, "developer")
	assert.Equal(t, 403, e.do(call{method: "POST", path: appPath + "/notifications/" + failed + "/replay", token: viewer}).Code)
	assert.Equal(t, 403, e.do(call{method: "POST", path: appPath + "/runs/" + runID + "/cancel", token: viewer}).Code)

	rec := e.do(call{method: "POST", path: appPath + "/notifications/" + failed + "/replay", token: dev})
	require.Equal(t, 202, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"replay_of":"`+failed+`"`)
	rec = e.do(call{method: "POST", path: appPath + "/notifications/" + failed + "/replay", token: dev})
	assert.Equal(t, 409, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"conflict"`)

	rec = e.do(call{method: "POST", path: appPath + "/runs/" + runID + "/cancel", token: dev})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"status":"canceled"`)
	require.Equal(t, 200, e.do(call{method: "POST", path: appPath + "/runs/" + runID + "/cancel", token: dev}).Code, "idempotent")

	// Audited as the developer.
	var me struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	require.NoError(t, json.Unmarshal(e.do(call{method: "GET", path: "/v1/me", token: dev}).Body.Bytes(), &me))
	rec = e.do(call{method: "GET", path: base + "/audit-events?limit=50", token: owner})
	require.Equal(t, 200, rec.Code)
	var trail struct {
		Data []struct {
			Action  string `json:"action"`
			ActorID string `json:"actor_id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &trail))
	actions := map[string]string{}
	for _, ev := range trail.Data {
		if _, seen := actions[ev.Action]; !seen {
			actions[ev.Action] = ev.ActorID
		}
	}
	assert.Equal(t, me.User.ID, actions["run.cancel"])
	assert.Equal(t, me.User.ID, actions["notification.replay"])

	// Purged payload: payload_expired, as on the data plane.
	code, res = e.trigger(triggerCall{key: devKey, body: body})
	require.Equal(t, 202, code)
	_, err := storetest.DB(t).ExecContext(context.Background(), `UPDATE runs SET payload = NULL, purged_at = now() WHERE id = $1`,
		mustParse(t, ids.Run, res["run_id"].(string)))
	require.NoError(t, err)
	rec = e.do(call{method: "POST", path: appPath + "/notifications/" + res["notifications"].([]any)[1].(map[string]any)["id"].(string) + "/replay", token: dev})
	assert.Equal(t, 409, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"payload_expired"`)

	// Another application's path: not found.
	other := e.post(owner, base+"/applications", map[string]string{"name": "Blog", "key": "blog"}, 201)
	assert.Equal(t, 404, e.do(call{method: "POST", path: base + "/applications/" + other["id"].(string) + "/runs/" + runID + "/cancel", token: dev}).Code)

	// Usage carries today's platform SMS.
	today := time.Now().UTC().Format(time.DateOnly)
	rec = e.do(call{method: "GET", path: base + "/usage?from=" + today + "&to=" + today, token: owner})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"platform_sms":{`)
}
