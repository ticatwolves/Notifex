package httptransport

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// getJSON GETs a console path and decodes the body.
func (e consoleEnv) getJSON(token, path string) map[string]any {
	e.t.Helper()
	rec := e.do(call{method: "GET", path: path, token: token})
	require.Equal(e.t, 200, rec.Code, rec.Body.String())
	out := map[string]any{}
	require.NoError(e.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// ADR-018 over HTTP: key kind, default deny, the data-plane workflow read,
// and the Notifex-Client source label.
func TestTerraformKeysAndClientSource(t *testing.T) {
	t.Parallel()
	e := newConsoleEnv(t, Limits{}, nil)
	_, owner := e.account()
	base, backendKey, _ := e.dataPlane(owner, nil)
	apps := e.getJSON(owner, base+"/applications")["data"].([]any)
	appBase := base + "/applications/" + apps[0].(map[string]any)["id"].(string)
	envs := e.getJSON(owner, appBase+"/environments")["data"].([]any)
	var prodID any
	for _, en := range envs {
		if en.(map[string]any)["name"] == "prod" {
			prodID = en.(map[string]any)["id"]
		}
	}
	wf := e.getJSON(owner, appBase+"/workflows")["data"].([]any)[0].(map[string]any)
	wfBase := appBase + "/workflows/" + wf["id"].(string)
	assert.Equal(t, false, wf["exposed_to_terraform"], "unexposed by default")

	// Admin API: kind on create, default backend, unknown kinds refused.
	created := e.post(owner, appBase+"/api-keys", map[string]any{"environment_id": prodID, "name": "tf", "kind": "terraform"}, 201)
	assert.Equal(t, "terraform", created["api_key"].(map[string]any)["kind"])
	tfKey := created["key"].(string)
	plain := e.post(owner, appBase+"/api-keys", map[string]any{"environment_id": prodID, "name": "svc"}, 201)
	assert.Equal(t, "backend", plain["api_key"].(map[string]any)["kind"])
	rec := e.do(call{method: "POST", path: appBase + "/api-keys", token: owner, body: map[string]any{"environment_id": prodID, "name": "x", "kind": "root"}})
	assert.Equal(t, 400, rec.Code)

	body := map[string]any{"workflow": "order", "payload": map[string]any{"id": "T1"}, "recipients": []map[string]any{{"email": "a@example.com"}}}

	// Not exposed: trigger and read refused for the terraform key only.
	code, res := e.trigger(triggerCall{key: tfKey, body: body})
	assert.Equal(t, 403, code)
	assert.Equal(t, "workflow_not_exposed", res["error"].(map[string]any)["code"])
	rec = e.do(call{method: "GET", path: "/v1/workflows/order", token: tfKey})
	assert.Equal(t, 403, rec.Code)
	assert.Equal(t, "workflow_not_exposed", errCode(t, rec))
	rec = e.do(call{method: "GET", path: "/v1/workflows/order", token: backendKey})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var info map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &info))
	assert.Equal(t, []any{"email"}, info["channels"])
	assert.Equal(t, "active", info["status"])
	assert.NotContains(t, info, "id", "no ids on the data plane")

	// Expose it in the console (audited like any workflow update).
	rec = e.do(call{method: "PATCH", path: wfBase, token: owner, body: map[string]any{"exposed_to_terraform": true}})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"exposed_to_terraform":true`)
	rec = e.do(call{method: "GET", path: "/v1/workflows/order", token: tfKey})
	assert.Equal(t, 200, rec.Code)
	trail := e.do(call{method: "GET", path: base + "/audit-events", token: owner})
	require.Equal(t, 200, trail.Code)
	assert.Contains(t, trail.Body.String(), `"exposed_to_terraform":true`, "the change is audited")
	assert.Contains(t, trail.Body.String(), `"kind":"terraform"`, "the key's kind is audited")

	// Accepted, with the client's label as the source.
	rec = e.doWithHeader(call{method: "POST", path: "/v1/trigger", token: tfKey, body: body}, "Notifex-Client", "terraform/0.1.0")
	require.Equal(t, 202, rec.Code, rec.Body.String())
	var acc map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &acc))
	runID := acc["run_id"].(string)
	rec = e.do(call{method: "GET", path: "/v1/runs/" + runID, token: tfKey})
	require.Equal(t, 200, rec.Code)
	assert.Contains(t, rec.Body.String(), `"source":"terraform"`)

	// Terraform keys can't cancel or replay.
	rec = e.do(call{method: "POST", path: "/v1/runs/" + runID + "/cancel", token: tfKey})
	assert.Equal(t, 403, rec.Code)
	assert.Equal(t, "forbidden", errCode(t, rec))
	nid := acc["notifications"].([]any)[0].(map[string]any)["id"].(string)
	rec = e.do(call{method: "POST", path: "/v1/notifications/" + nid + "/replay", token: tfKey})
	assert.Equal(t, 403, rec.Code)

	// The header is a label: allowlisted names only, never more access.
	for header, want := range map[string]string{"sdk:python/0.1.0": "sdk:python", "alert": "rest", "console": "rest"} {
		rec = e.doWithHeader(call{method: "POST", path: "/v1/trigger", token: backendKey, body: body}, "Notifex-Client", header)
		require.Equal(t, 202, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &acc))
		rec = e.do(call{method: "GET", path: "/v1/runs/" + acc["run_id"].(string), token: backendKey})
		assert.Contains(t, rec.Body.String(), `"source":"`+want+`"`, header)
	}

	// The read: unknown and malformed keys are not found; it needs the read scope.
	assert.Equal(t, 404, e.do(call{method: "GET", path: "/v1/workflows/missing", token: backendKey}).Code)
	assert.Equal(t, 404, e.do(call{method: "GET", path: "/v1/workflows/BAD.KEY", token: backendKey}).Code)
	triggerOnly := e.post(owner, appBase+"/api-keys", map[string]any{"environment_id": prodID, "name": "w", "scopes": []string{"trigger"}}, 201)["key"].(string)
	assert.Equal(t, 403, e.do(call{method: "GET", path: "/v1/workflows/order", token: triggerOnly}).Code)
	assert.Equal(t, 401, e.do(call{method: "GET", path: "/v1/workflows/order", token: owner}).Code, "console sessions aren't API keys")
}
