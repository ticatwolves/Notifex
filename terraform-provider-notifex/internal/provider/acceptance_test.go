package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	notifex "github.com/ticatwolves/notifex/sdk/go"
)

// Acceptance tests (TF_ACC=1): real Terraform drives the provider against a
// mock Notifex API that records every request, so each test can assert what
// was sent, and that nothing was sent at plan time.

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"notifex": providerserver.NewProtocol6WithError(New("test")()),
}

// Terraform actions arrived in 1.14 (ADR-018 §1).
var needsActions = []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)}

type fakeAPI struct {
	mu       sync.Mutex
	workflow map[string]any // GET /v1/workflows/deploy
	wfStatus int            // non-zero: answer the workflow read with this error status
	wfCode   string
	trigger  []func(w http.ResponseWriter) // answers to POST /v1/trigger, in turn
	runs     []string                      // answers to GET /v1/runs/{id}, in turn (the last repeats)
	triggers []*http.Request
	bodies   []map[string]any
	srv      *httptest.Server
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{workflow: map[string]any{"key": "deploy", "name": "Deploy", "status": "active", "channels": []string{"slack", "email"},
		"exposed_to_terraform": true, "payload_schema": map[string]any{"type": "object", "required": []string{"service"},
			"properties": map[string]any{"service": map[string]any{"type": "string"}}}}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func apiErr(status int, code string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": "m", "request_id": "req_1"}})
	}
}

func accepted(notifications ...map[string]any) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		writeJSON(w, 202, map[string]any{"run_id": "run_1", "status": "accepted", "notifications": notifications})
	}
}

var queuedSlack = map[string]any{"id": "ntf_1", "channel": "slack", "recipient_ref": "ops", "status": "queued"}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == "GET" && r.URL.Path == "/v1/workflows/deploy":
		if f.wfStatus != 0 {
			apiErr(f.wfStatus, f.wfCode)(w)
			return
		}
		writeJSON(w, 200, f.workflow)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/workflows/"):
		apiErr(404, "workflow_not_found")(w)
	case r.Method == "POST" && r.URL.Path == "/v1/trigger":
		body := map[string]any{}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		f.triggers, f.bodies = append(f.triggers, r.Clone(r.Context())), append(f.bodies, body)
		i := len(f.triggers) - 1
		if i >= len(f.trigger) {
			i = len(f.trigger) - 1
		}
		f.trigger[i](w)
	case r.Method == "GET" && r.URL.Path == "/v1/runs/run_1":
		status := f.runs[0]
		if len(f.runs) > 1 {
			f.runs = f.runs[1:]
		}
		writeJSON(w, 200, map[string]any{"id": "run_1", "workflow": "deploy", "status": "processing", "source": "terraform",
			"created_at": "2026-12-14T00:00:00Z", "schedule_at": nil, "terminal_at": nil,
			"notifications": []map[string]any{{"id": "ntf_1", "channel": "slack", "recipient_ref": "ops", "status": status}}})
	default:
		apiErr(404, "not_found")(w)
	}
}

func (f *fakeAPI) sent() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.triggers)
}

func (f *fakeAPI) config(action string) string {
	return fmt.Sprintf(`
provider "notifex" {
  base_url = %q
  api_key  = "test-key"
}

data "notifex_workflow" "deploy" {
  key = "deploy"
}

action "notifex_trigger_workflow" "done" {
  config {
%s
  }
}

resource "terraform_data" "release" {
  input = "v1"
  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.notifex_trigger_workflow.done]
    }
  }
}
`, f.srv.URL, action)
}

const baseAction = `
    workflow   = data.notifex_workflow.deploy.key
    recipients = [{ id = "ops", slack_user = "U123" }]
    payload    = jsonencode({ service = "api", version = "1.2.3" })
    channels   = ["slack"]`

func TestAccDataSourceReadsTheWorkflow(t *testing.T) {
	f := newFakeAPI(t)
	f.trigger = []func(http.ResponseWriter){accepted(queuedSlack)}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		TerraformVersionChecks:   needsActions,
		Steps: []resource.TestStep{{
			Config: f.config(baseAction) + `
output "status"   { value = data.notifex_workflow.deploy.status }
output "channels" { value = data.notifex_workflow.deploy.channels }
output "exposed"  { value = data.notifex_workflow.deploy.exposed_to_terraform }
output "schema"   { value = jsondecode(data.notifex_workflow.deploy.payload_schema).required }
`,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownOutputValue("status", knownvalue.StringExact("active")),
				statecheck.ExpectKnownOutputValue("channels", knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("slack"), knownvalue.StringExact("email")})),
				statecheck.ExpectKnownOutputValue("exposed", knownvalue.Bool(true)),
				statecheck.ExpectKnownOutputValue("schema", knownvalue.ListExact([]knownvalue.Check{knownvalue.StringExact("service")})),
			},
		}},
	})
}

func TestAccActionTriggersOnApply(t *testing.T) {
	f := newFakeAPI(t)
	f.trigger = []func(http.ResponseWriter){accepted(queuedSlack)}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		TerraformVersionChecks:   needsActions,
		Steps: []resource.TestStep{{
			Config: f.config(baseAction),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("terraform_data.release", tfjsonpath.New("input"), knownvalue.StringExact("v1")),
			},
		}},
	})
	if f.sent() != 1 {
		t.Fatalf("%d triggers, want 1", f.sent())
	}
	r, body := f.triggers[0], f.bodies[0]
	if got := r.Header.Get("Notifex-Client"); got != "terraform/test" {
		t.Errorf("Notifex-Client = %q", got)
	}
	if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
		t.Errorf("Authorization = %q", got)
	}
	want := deriveKey(notifex.TriggerInput{Workflow: "deploy", Recipients: []notifex.Recipient{{ID: "ops", SlackUser: "U123"}},
		Payload: map[string]any{"service": "api", "version": "1.2.3"}, Channels: []string{"slack"}})
	if got := r.Header.Get("Idempotency-Key"); got != want {
		t.Errorf("Idempotency-Key = %q, want the derived %q", got, want)
	}
	if body["workflow"] != "deploy" || body["payload"].(map[string]any)["version"] != "1.2.3" {
		t.Errorf("body %v", body)
	}
}

func TestAccPlanFailsEarlyAndSendsNothing(t *testing.T) {
	cases := map[string]struct {
		setup  func(f *fakeAPI)
		action string
		err    string
	}{
		"payload breaks the schema": {func(*fakeAPI) {}, strings.Replace(baseAction, `service = "api"`, `service = 5`, 1), `/service`},
		"channel not in workflow":   {func(*fakeAPI) {}, strings.Replace(baseAction, `["slack"]`, `["sms"]`, 1), `has no enabled sms action`},
		"workflow not active":       {func(f *fakeAPI) { f.workflow["status"] = "draft" }, baseAction, `Workflow not active`},
		"not exposed":               {func(f *fakeAPI) { f.wfStatus, f.wfCode = 403, "workflow_not_exposed" }, baseAction, `isn't exposed to Terraform`},
		"invalid JSON payload":      {func(*fakeAPI) {}, strings.Replace(baseAction, `jsonencode({ service = "api", version = "1.2.3" })`, `"[1]"`, 1), `must be a JSON object`},
		"bad wait_for":              {func(*fakeAPI) {}, baseAction + "\n    wait_for = \"read\"", `Invalid wait_for`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeAPI(t)
			f.trigger = []func(http.ResponseWriter){accepted(queuedSlack)}
			tc.setup(f)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories,
				TerraformVersionChecks:   needsActions,
				Steps:                    []resource.TestStep{{Config: f.config(tc.action), ExpectError: regexp.MustCompile(regexp.QuoteMeta(tc.err))}},
			})
			if f.sent() != 0 {
				t.Errorf("%d triggers sent; plan-time failures must send nothing", f.sent())
			}
		})
	}
}

func TestAccFailOnError(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers []func(http.ResponseWriter)
		extra   string
		fail    bool
	}{
		{"API error, default: warning only", []func(http.ResponseWriter){apiErr(409, "workflow_not_active")}, "", false},
		{"API error, fail_on_error", []func(http.ResponseWriter){apiErr(409, "workflow_not_active")}, "fail_on_error = true", true},
		{"rejected notification, fail_on_error", []func(http.ResponseWriter){accepted(map[string]any{"id": "ntf_1", "channel": "slack",
			"recipient_ref": "ops", "status": "failed", "error": map[string]any{"code": "recipient_missing", "message": "no address"}})},
			"fail_on_error = true", true},
		{"retries 503 then succeeds", []func(http.ResponseWriter){apiErr(503, "unavailable"), accepted(queuedSlack)}, "fail_on_error = true", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAPI(t)
			f.trigger = tc.answers
			step := resource.TestStep{Config: f.config(baseAction + "\n    " + tc.extra)}
			if tc.fail {
				step.ExpectError = regexp.MustCompile(`Workflow not active|Notification rejected`)
			}
			resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: factories, TerraformVersionChecks: needsActions, Steps: []resource.TestStep{step}})
		})
	}
}

func TestAccWaitFor(t *testing.T) {
	t.Run("until sent", func(t *testing.T) {
		f := newFakeAPI(t)
		f.trigger = []func(http.ResponseWriter){accepted(queuedSlack)}
		f.runs = []string{"queued", "sending", "sent"}
		resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: factories, TerraformVersionChecks: needsActions,
			Steps: []resource.TestStep{{Config: f.config(baseAction + "\n    wait_for = \"sent\"\n    fail_on_error = true")}}})
	})
	t.Run("times out", func(t *testing.T) {
		f := newFakeAPI(t)
		f.trigger = []func(http.ResponseWriter){accepted(queuedSlack)}
		f.runs = []string{"queued"}
		resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: factories, TerraformVersionChecks: needsActions,
			Steps: []resource.TestStep{{
				Config:      f.config(baseAction + "\n    wait_for = \"delivered\"\n    wait_timeout = \"1s\"\n    fail_on_error = true"),
				ExpectError: regexp.MustCompile(`Timed out waiting for notifications`),
			}}})
	})
}

func TestAccIdempotencyKeyOverride(t *testing.T) {
	f := newFakeAPI(t)
	f.trigger = []func(http.ResponseWriter){accepted(queuedSlack)}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: factories, TerraformVersionChecks: needsActions,
		Steps: []resource.TestStep{{Config: f.config(baseAction + "\n    idempotency_key = \"release-v1.2.3\"")}}})
	if f.sent() != 1 || f.triggers[0].Header.Get("Idempotency-Key") != "release-v1.2.3" {
		t.Fatalf("sent %d, key %q", f.sent(), f.triggers[0].Header.Get("Idempotency-Key"))
	}
}
