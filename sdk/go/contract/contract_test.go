// Package contract checks the Go SDK against api/openapi.yaml. It is its own
// module so the validator never becomes a dependency of the SDK itself.
package contract

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pb33f/libopenapi"
	validator "github.com/pb33f/libopenapi-validator"

	notifex "github.com/ticatwolves/notifex/sdk/go"
)

// The contract test (ADR-018 §4): every request the SDK sends, and every
// response fixture it parses, must conform to api/openapi.yaml. With
// generated wire types this catches drift at runtime too: a renamed field,
// a new required one, a changed query parameter.

func specValidator(t *testing.T) validator.Validator {
	t.Helper()
	spec, err := os.ReadFile("../../../api/openapi.yaml")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	doc, err := libopenapi.NewDocument(spec)
	if err != nil {
		t.Fatal(err)
	}
	v, errs := validator.NewValidator(doc)
	if len(errs) > 0 {
		t.Fatalf("validator: %v", errs)
	}
	return v
}

// Fixtures: what the API returns, per route.
var fixtures = map[string]struct {
	status int
	body   string
}{
	"GET /v1/whoami": {200, `{"tenant_id":"ten_0000000000000000000001","application_id":"app_0000000000000000000001","environment_id":"env_0000000000000000000001","environment":"prod","api_key_id":"key_0000000000000000000001","api_key_prefix":"aaaaaaaaaaaa","scopes":[]}`},
	"POST /v1/trigger": {202, `{"run_id":"run_0000000000000000000001","status":"accepted","notifications":[{"id":"ntf_0000000000000000000001","channel":"email","recipient_ref":"u1","status":"queued"},
		{"id":"ntf_0000000000000000000002","channel":"sms","recipient_ref":"u1","status":"failed","error":{"code":"platform_sms_daily_limit","message":"limit reached","retry_after":"2026-12-02T00:00:00Z"}}]}`},
	"GET /v1/workflows/order": {200, `{"key":"order","name":"Order","status":"active","payload_schema":{"type":"object"},"channels":["email","sms"],"exposed_to_terraform":false}`},
	"GET /v1/runs": {200, `{"data":[{"id":"run_0000000000000000000001","workflow":"order","status":"completed","source":"sdk:go","environment":"prod","created_at":"2026-12-01T00:00:00Z","schedule_at":null,"terminal_at":"2026-12-01T00:01:00Z",
		"counts":{"total":1,"pending":0,"sent":0,"delivered":1,"failed":0,"canceled":0,"other":0}}],"next_cursor":null}`},
	"GET /v1/runs/run_0000000000000000000001":                  {200, run},
	"POST /v1/runs/run_0000000000000000000001/cancel":          {200, run},
	"GET /v1/notifications/ntf_0000000000000000000001":         {200, notification},
	"POST /v1/notifications/ntf_0000000000000000000001/replay": {202, notification},
}

const run = `{"id":"run_0000000000000000000001","workflow":"order","status":"completed","source":"sdk:go","created_at":"2026-12-01T00:00:00Z","schedule_at":null,"terminal_at":"2026-12-01T00:01:00Z",
	"counts":{"total":1,"pending":0,"sent":0,"delivered":1,"failed":0,"canceled":0,"other":0},"notifications":[{"id":"ntf_0000000000000000000001","channel":"email","recipient_ref":"u1","status":"delivered"}]}`

const notification = `{"id":"ntf_0000000000000000000001","run_id":"run_0000000000000000000001","channel":"email","status":"delivered","recipient_masked":"a***@e***.com","recipient_ref":"u1",
	"attempt":1,"payload_expired":false,"replay_of":null,"terminal_at":"2026-12-01T00:01:00Z","created_at":"2026-12-01T00:00:00Z","events":[{"type":"accepted","at":"2026-12-01T00:00:00Z"}]}`

func TestRequestsAndFixturesConformToTheSpec(t *testing.T) {
	v := specValidator(t)
	seen := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := r.Method + " " + r.URL.Path
		seen[route] = true
		body, _ := io.ReadAll(r.Body)
		// Validate as the spec's server sees it.
		vr, _ := http.NewRequest(r.Method, "http://localhost:8080"+r.URL.RequestURI(), bytes.NewReader(body))
		vr.Header = r.Header.Clone()
		if ok, errs := v.ValidateHttpRequest(vr); !ok {
			for _, e := range errs {
				t.Errorf("%s: request: %s (%s)", route, e.Message, e.Reason)
			}
		}
		f, found := fixtures[route]
		if !found {
			t.Errorf("no fixture for %s", route)
			w.WriteHeader(500)
			return
		}
		resp := &http.Response{StatusCode: f.status, Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_1"}},
			Body: io.NopCloser(bytes.NewBufferString(f.body))}
		vr2, _ := http.NewRequest(r.Method, "http://localhost:8080"+r.URL.RequestURI(), nil)
		vr2.Header = r.Header.Clone()
		if ok, errs := v.ValidateHttpResponse(vr2, resp); !ok {
			for _, e := range errs {
				t.Errorf("%s: fixture: %s (%s)", route, e.Message, e.Reason)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req_1")
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, f.body)
	}))
	defer srv.Close()

	c, err := notifex.New(notifex.WithBaseURL(srv.URL), notifex.WithAPIKey("nfx_dev_"+strings.Repeat("a", 12)+"_"+strings.Repeat("b", 49)))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	at := time.Now().Add(time.Hour)
	from := time.Now().Add(-24 * time.Hour)
	steps := []func() error{
		func() error { _, err := c.WhoAmI(ctx); return err },
		func() error {
			_, err := c.Trigger(ctx, notifex.TriggerInput{Workflow: "order", Payload: map[string]any{"id": "A1"}, Context: map[string]any{"k": "v"},
				Channels: []string{"email", "sms"}, ScheduleAt: &at,
				Recipients: []notifex.Recipient{{ID: "u1", Email: "a@example.com", Phone: "+919876543210", WhatsApp: "+919876543210",
					PushTokens: []string{"tok"}, SlackUser: "U123", Locale: "en-IN", Timezone: "Asia/Kolkata"}}})
			return err
		},
		func() error { _, err := c.GetWorkflow(ctx, "order"); return err },
		func() error {
			_, err := c.ListRuns(ctx, notifex.ListRunsParams{Workflow: "order", Status: "completed", From: &from, Limit: 10, After: "run_0000000000000000000009"})
			return err
		},
		func() error { _, err := c.GetRun(ctx, "run_0000000000000000000001"); return err },
		func() error { _, err := c.CancelRun(ctx, "run_0000000000000000000001"); return err },
		func() error { _, err := c.GetNotification(ctx, "ntf_0000000000000000000001"); return err },
		func() error { _, err := c.ReplayNotification(ctx, "ntf_0000000000000000000001"); return err },
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Errorf("step %d: %v", i, err)
		}
	}
	if len(seen) != len(fixtures) {
		t.Errorf("exercised %d of %d routes: %v", len(seen), len(fixtures), seen)
	}
}
