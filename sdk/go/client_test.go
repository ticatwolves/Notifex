package notifex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// testKey is built from repeats so it is never key-shaped.
var testKey = "nfx_dev_" + strings.Repeat("a", 12) + "_" + strings.Repeat("b", 49)

type recorded struct {
	method, path, query, uri string
	header                   http.Header
	body                     map[string]any
}

// server answers each request with the next response in turn and records
// what it received.
type server struct {
	t     *testing.T
	mu    sync.Mutex
	reqs  []recorded
	resps []func(w http.ResponseWriter)
	srv   *httptest.Server
}

func newServer(t *testing.T, resps ...func(w http.ResponseWriter)) *server {
	t.Helper()
	s := &server{t: t, resps: resps}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		rec := recorded{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, uri: r.RequestURI, header: r.Header.Clone()}
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			_ = json.Unmarshal(b, &rec.body)
		}
		s.reqs = append(s.reqs, rec)
		i := len(s.reqs) - 1
		s.mu.Unlock()
		if i >= len(s.resps) {
			t.Errorf("unexpected request %d: %s %s", i+1, r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		s.resps[i](w)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *server) calls() []recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recorded(nil), s.reqs...)
}

func jsonResp(code int, body string, headers ...string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

func apiError(code int, errCode string, headers ...string) func(w http.ResponseWriter) {
	return jsonResp(code, fmt.Sprintf(`{"error":{"code":%q,"message":"m","request_id":"req_1"}}`, errCode), headers...)
}

// client returns a Client for s whose sleeps are recorded, not waited.
func client(t *testing.T, s *server, opts ...Option) (*Client, *[]time.Duration) {
	t.Helper()
	c, err := New(append([]Option{WithBaseURL(s.srv.URL), WithAPIKey(testKey)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	var slept []time.Duration
	c.sleep = func(d time.Duration, _ <-chan struct{}) bool { slept = append(slept, d); return true }
	return c, &slept
}

const acceptedBody = `{"run_id":"run_1","status":"accepted","notifications":[
 {"id":"ntf_1","channel":"email","recipient_ref":"u1","status":"queued"},
 {"id":"ntf_2","channel":"sms","recipient_ref":"u1","status":"failed","error":{"code":"platform_sms_daily_limit","message":"limit","retry_after":"2026-12-01T00:00:00Z"}}]}`

var uuidV7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func trig() TriggerInput {
	return TriggerInput{Workflow: "order", Recipients: []Recipient{{ID: "u1", Email: "a@example.com", Phone: "+919876543210"}}, Payload: map[string]any{"id": "A1"}}
}

func TestNewConfig(t *testing.T) {
	t.Setenv(EnvAPIKey, "")
	t.Setenv(EnvBaseURL, "")
	for name, tc := range map[string]struct {
		opts []Option
		ok   bool
	}{
		"https":              {[]Option{WithAPIKey("k"), WithBaseURL("https://api.example.com/")}, true},
		"path prefix":        {[]Option{WithAPIKey("k"), WithBaseURL("https://example.com/notifex")}, true},
		"http localhost":     {[]Option{WithAPIKey("k"), WithBaseURL("http://localhost:8080")}, true},
		"http 127.0.0.1":     {[]Option{WithAPIKey("k"), WithBaseURL("http://127.0.0.1:8080")}, true},
		"http ::1":           {[]Option{WithAPIKey("k"), WithBaseURL("http://[::1]:8080")}, true},
		"http remote":        {[]Option{WithAPIKey("k"), WithBaseURL("http://api.example.com")}, false},
		"http lookalike":     {[]Option{WithAPIKey("k"), WithBaseURL("http://localhost.evil.test")}, false},
		"other scheme":       {[]Option{WithAPIKey("k"), WithBaseURL("ftp://api.example.com")}, false},
		"relative":           {[]Option{WithAPIKey("k"), WithBaseURL("api.example.com")}, false},
		"credentials in URL": {[]Option{WithAPIKey("k"), WithBaseURL("https://u:p@api.example.com")}, false},
		"query in URL":       {[]Option{WithAPIKey("k"), WithBaseURL("https://api.example.com?x=1")}, false},
		"no key":             {[]Option{WithBaseURL("https://api.example.com")}, false},
		"blank key":          {[]Option{WithAPIKey("  "), WithBaseURL("https://api.example.com")}, false},
		"no URL":             {[]Option{WithAPIKey("k")}, false},
	} {
		_, err := New(tc.opts...)
		if tc.ok && err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !tc.ok && !errors.Is(err, ErrConfig) {
			t.Errorf("%s: err = %v, want ErrConfig", name, err)
		}
	}
	t.Setenv(EnvAPIKey, "from-env")
	t.Setenv(EnvBaseURL, "https://env.example.com")
	c, err := New()
	if err != nil || c.key != "from-env" || c.base.Host != "env.example.com" {
		t.Fatalf("env not used: %v %v", c, err)
	}
	if c, _ = New(WithAPIKey("opt")); c.key != "opt" {
		t.Error("an option beats the environment")
	}
}

func TestKeyNeverPrinted(t *testing.T) {
	c, err := New(WithAPIKey(testKey), WithBaseURL("https://api.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{fmt.Sprint(c), fmt.Sprintf("%v %+v %#v %s", c, c, c, c), fmt.Sprintf("%v %+v %#v", *c, *c, *c)} {
		if strings.Contains(s, testKey) || strings.Contains(s, strings.Repeat("b", 49)) {
			t.Fatalf("key printed: %s", s)
		}
	}
	// Nor in any error, transport or API.
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	c2, _ := New(WithAPIKey(testKey), WithBaseURL(dead.URL), WithRetry(RetryPolicy{MaxAttempts: 1}))
	_, err = c2.Trigger(context.Background(), trig())
	if err == nil || strings.Contains(err.Error(), strings.Repeat("b", 49)) {
		t.Fatalf("transport error: %v", err)
	}
	s := newServer(t, apiError(401, "unauthenticated"))
	c3, _ := client(t, s)
	_, err = c3.WhoAmI(context.Background())
	if err == nil || strings.Contains(err.Error(), strings.Repeat("b", 49)) {
		t.Fatalf("api error: %v", err)
	}
}

func TestTriggerRequestAndResult(t *testing.T) {
	s := newServer(t, jsonResp(202, acceptedBody))
	c, _ := client(t, s)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	in := trig()
	in.Channels = []string{"email", "sms"}
	in.ScheduleAt = &at
	in.Context = map[string]any{"trace": "t1"}
	in.Recipients[0].PushTokens = []string{"tok"}
	res, err := c.Trigger(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	r := s.calls()[0]
	if r.method != "POST" || r.path != "/v1/trigger" {
		t.Fatalf("got %s %s", r.method, r.path)
	}
	for h, want := range map[string]string{"Authorization": "Bearer " + testKey, "Notifex-Client": "sdk:go/" + Version, "User-Agent": "notifex-go/" + Version, "Content-Type": "application/json"} {
		if got := r.header.Get(h); got != want {
			t.Errorf("%s = %q, want %q", h, got, want)
		}
	}
	if k := r.header.Get("Idempotency-Key"); !uuidV7.MatchString(k) || k != res.IdempotencyKey {
		t.Errorf("idempotency key %q, result %q", k, res.IdempotencyKey)
	}
	rec := r.body["recipients"].([]any)[0].(map[string]any)
	if rec["id"] != "u1" || rec["email"] != "a@example.com" || rec["phone"] != "+919876543210" || rec["push_tokens"].([]any)[0] != "tok" {
		t.Errorf("recipient %v", rec)
	}
	if _, has := rec["locale"]; has {
		t.Error("empty fields are omitted")
	}
	if r.body["schedule_at"] != "2026-12-01T10:00:00Z" || r.body["context"].(map[string]any)["trace"] != "t1" || len(r.body["channels"].([]any)) != 2 {
		t.Errorf("body %v", r.body)
	}
	if res.RunID != "run_1" || len(res.Notifications) != 2 {
		t.Fatalf("result %+v", res)
	}
	rej := res.Rejected()
	if len(rej) != 1 || rej[0].Error.Code != CodePlatformSMSDailyLimit || rej[0].Error.RetryAt == nil {
		t.Errorf("rejected %+v", rej)
	}

	// A caller's key is used as given.
	s2 := newServer(t, jsonResp(202, acceptedBody))
	c2, _ := client(t, s2)
	in = trig()
	in.IdempotencyKey = "order-A1-attempt"
	res, err = c2.Trigger(context.Background(), in)
	if err != nil || s2.calls()[0].header.Get("Idempotency-Key") != "order-A1-attempt" || res.IdempotencyKey != "order-A1-attempt" {
		t.Errorf("caller key not used: %v %+v", err, res)
	}
}

func TestInputValidatedBeforeAnyRequest(t *testing.T) {
	s := newServer(t)
	c, _ := client(t, s)
	ctx := context.Background()
	_, e1 := c.Trigger(ctx, TriggerInput{Recipients: []Recipient{{Email: "a@example.com"}}})
	_, e2 := c.Trigger(ctx, TriggerInput{Workflow: "order"})
	_, e3 := c.GetRun(ctx, "")
	_, e4 := c.GetNotification(ctx, "")
	_, e5 := c.ReplayNotification(ctx, "")
	_, e6 := c.CancelRun(ctx, "")
	_, e7 := c.GetWorkflow(ctx, "")
	for i, err := range []error{e1, e2, e3, e4, e5, e6, e7} {
		if !errors.Is(err, ErrInput) {
			t.Errorf("%d: %v", i, err)
		}
	}
	if n := len(s.calls()); n != 0 {
		t.Errorf("%d requests sent", n)
	}
}

func TestRetriesKeepTheIdempotencyKey(t *testing.T) {
	s := newServer(t, apiError(503, "unavailable"), apiError(502, "internal"), jsonResp(202, acceptedBody))
	c, slept := client(t, s)
	res, err := c.Trigger(context.Background(), trig())
	if err != nil {
		t.Fatal(err)
	}
	calls := s.calls()
	if len(calls) != 3 {
		t.Fatalf("%d calls", len(calls))
	}
	for _, r := range calls {
		if r.header.Get("Idempotency-Key") != res.IdempotencyKey {
			t.Fatal("a retry changed the idempotency key")
		}
	}
	if len(*slept) != 2 {
		t.Fatalf("slept %v", *slept)
	}
	for i, d := range *slept { // full jitter under 200 ms, then 400 ms
		if limit := 200 * time.Millisecond << i; d < 0 || d >= limit {
			t.Errorf("backoff %d = %v, want [0, %v)", i, d, limit)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	// Short: waited out exactly.
	s := newServer(t, apiError(429, "rate_limited", "Retry-After", "2"), jsonResp(202, acceptedBody))
	c, slept := client(t, s)
	if _, err := c.Trigger(context.Background(), trig()); err != nil {
		t.Fatal(err)
	}
	if len(*slept) != 1 || (*slept)[0] != 2*time.Second {
		t.Errorf("slept %v, want [2s]", *slept)
	}

	// Long: returned at once, with the wait.
	s = newServer(t, apiError(429, "rate_limited", "Retry-After", "60"))
	c, slept = client(t, s)
	_, err := c.Trigger(context.Background(), trig())
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.RetryAfter != time.Minute || apiErr.Code != CodeRateLimited || len(*slept) != 0 {
		t.Fatalf("err %v slept %v", err, *slept)
	}

	// A per-notification limit resetting tomorrow isn't slept on either.
	s = newServer(t, jsonResp(429, `{"error":{"code":"platform_sms_daily_limit","message":"m","retry_after":"2099-01-01T00:00:00Z"}}`))
	c, slept = client(t, s)
	_, err = c.Trigger(context.Background(), trig())
	if !errors.As(err, &apiErr) || apiErr.RetryAt == nil || len(s.calls()) != 1 || len(*slept) != 0 {
		t.Fatalf("err %v calls %d", err, len(s.calls()))
	}

	// A lower cap applies.
	s = newServer(t, apiError(503, "unavailable", "Retry-After", "10"))
	c, _ = client(t, s, WithRetry(RetryPolicy{MaxRetryAfter: 5 * time.Second}))
	_, err = c.WhoAmI(context.Background())
	if len(s.calls()) != 1 {
		t.Fatalf("calls %d err %v", len(s.calls()), err)
	}
}

func TestNoRetryOnClientErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{{400, CodeValidationFailed}, {401, CodeUnauthenticated}, {403, CodeWorkflowNotExposed}, {404, CodeWorkflowNotFound},
		{409, CodeIdempotencyConflict}, {409, CodeWorkflowNotActive}} {
		s := newServer(t, apiError(tc.status, tc.code))
		c, _ := client(t, s)
		_, err := c.Trigger(context.Background(), trig())
		var apiErr *Error
		if !errors.As(err, &apiErr) || apiErr.StatusCode != tc.status || apiErr.Code != tc.code || apiErr.RequestID != "req_1" {
			t.Errorf("%d %s: %v", tc.status, tc.code, err)
		}
		if n := len(s.calls()); n != 1 {
			t.Errorf("%d %s: %d calls", tc.status, tc.code, n)
		}
	}
}

func TestAttemptsAreBounded(t *testing.T) {
	s := newServer(t, apiError(503, "unavailable"), apiError(503, "unavailable"), apiError(503, "unavailable"))
	c, _ := client(t, s)
	_, err := c.Trigger(context.Background(), trig())
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 503 || len(s.calls()) != 3 {
		t.Fatalf("err %v, %d calls", err, len(s.calls()))
	}
	s = newServer(t, apiError(503, "unavailable"))
	c, _ = client(t, s, WithRetry(RetryPolicy{MaxAttempts: 1}))
	_, _ = c.Trigger(context.Background(), trig())
	if len(s.calls()) != 1 {
		t.Fatal("MaxAttempts 1 still retried")
	}
}

// Replay has no idempotency key: only provably-unprocessed failures retry.
func TestReplayRetriesOnlyWhenUnsent(t *testing.T) {
	notif := `{"id":"ntf_9","run_id":"run_1","channel":"email","status":"queued","recipient_masked":"a***@e***.com","attempt":0,"payload_expired":false,"replay_of":"ntf_1","terminal_at":null,"created_at":"2026-11-30T00:00:00Z","events":[]}`
	s := newServer(t, apiError(503, "unavailable"))
	c, _ := client(t, s)
	if _, err := c.ReplayNotification(context.Background(), "ntf_1"); err == nil || len(s.calls()) != 1 {
		t.Fatalf("503 retried for replay: %v, %d calls", err, len(s.calls()))
	}
	s = newServer(t, apiError(429, "rate_limited", "Retry-After", "1"), jsonResp(202, notif))
	c, _ = client(t, s)
	n, err := c.ReplayNotification(context.Background(), "ntf_1")
	if err != nil || len(s.calls()) != 2 || n.ReplayOf != "ntf_1" {
		t.Fatalf("429 not retried: %v, %d calls", err, len(s.calls()))
	}
	if s.calls()[0].header.Get("Idempotency-Key") != "" {
		t.Error("replay sends no idempotency key")
	}
}

// failingTransport fails the first n requests with err, then passes through.
type failingTransport struct {
	mu   sync.Mutex
	n    int
	err  error
	sent int
}

func (f *failingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.sent++
	fail := f.sent <= f.n
	f.mu.Unlock()
	if fail {
		return nil, f.err
	}
	return http.DefaultTransport.RoundTrip(r)
}

func TestNetworkErrors(t *testing.T) {
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	reset := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
	notif := `{"id":"ntf_9","run_id":"run_1","channel":"email","status":"queued","recipient_masked":"x","attempt":0,"payload_expired":false,"replay_of":null,"terminal_at":null,"created_at":"2026-11-30T00:00:00Z","events":[]}`

	// Trigger retries both (its idempotency key makes that safe).
	for _, e := range []error{dial, reset} {
		s := newServer(t, jsonResp(202, acceptedBody))
		ft := &failingTransport{n: 1, err: e}
		c, _ := client(t, s, WithHTTPClient(&http.Client{Transport: ft}))
		if _, err := c.Trigger(context.Background(), trig()); err != nil || ft.sent != 2 {
			t.Errorf("trigger after %v: %v (%d sent)", e, err, ft.sent)
		}
	}
	// Replay retries a dial failure (never sent) but not a reset (maybe processed).
	s := newServer(t, jsonResp(202, notif))
	ft := &failingTransport{n: 1, err: dial}
	c, _ := client(t, s, WithHTTPClient(&http.Client{Transport: ft}))
	if _, err := c.ReplayNotification(context.Background(), "ntf_1"); err != nil || ft.sent != 2 {
		t.Errorf("replay after dial failure: %v (%d sent)", err, ft.sent)
	}
	ft = &failingTransport{n: 1, err: reset}
	c, _ = client(t, newServer(t), WithHTTPClient(&http.Client{Transport: ft}))
	if _, err := c.ReplayNotification(context.Background(), "ntf_1"); err == nil || ft.sent != 1 {
		t.Errorf("replay retried after a reset: %v (%d sent)", err, ft.sent)
	}
}

func TestContextStopsRetries(t *testing.T) {
	s := newServer(t, apiError(503, "unavailable"))
	c, _ := client(t, s)
	c.sleep = func(time.Duration, <-chan struct{}) bool { return false } // canceled while waiting
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Trigger(ctx, trig())
	if !errors.Is(err, context.Canceled) || len(s.calls()) > 1 {
		t.Fatalf("err %v, %d calls", err, len(s.calls()))
	}
}

func TestReads(t *testing.T) {
	run := `{"id":"run_1","workflow":"order","status":"completed","source":"sdk:go","created_at":"2026-11-30T00:00:00Z","schedule_at":null,"terminal_at":"2026-11-30T00:01:00Z",
	 "counts":{"total":1,"pending":0,"sent":0,"delivered":1,"failed":0,"canceled":0,"other":0},"notifications":[{"id":"ntf_1","channel":"email","status":"delivered"}]}`
	list := `{"data":[{"id":"run_1","workflow":"order","status":"completed","source":"rest","environment":"prod","created_at":"2026-11-30T00:00:00Z","schedule_at":null,"terminal_at":null,
	 "counts":{"total":1,"pending":0,"sent":0,"delivered":1,"failed":0,"canceled":0,"other":0}}],"next_cursor":"run_0"}`
	wf := `{"key":"order","name":"Order","status":"active","payload_schema":{"type":"object"},"channels":["email"],"exposed_to_terraform":false}`
	notif := `{"id":"ntf_1","run_id":"run_1","channel":"email","status":"delivered","recipient_masked":"a***@e***.com","recipient_ref":"u1","attempt":1,"payload_expired":false,"replay_of":null,
	 "terminal_at":null,"created_at":"2026-11-30T00:00:00Z","events":[{"type":"sent","at":"2026-11-30T00:00:01Z","detail":{"provider":"ses"}}]}`
	who := `{"tenant_id":"ten_1","application_id":"app_1","environment_id":"env_1","environment":"prod","api_key_id":"key_1","api_key_prefix":"aaaaaaaaaaaa","scopes":[]}`
	s := newServer(t, jsonResp(200, run), jsonResp(200, list), jsonResp(200, wf), jsonResp(200, notif), jsonResp(200, who), jsonResp(200, run))
	c, _ := client(t, s)
	ctx := context.Background()

	r, err := c.GetRun(ctx, "run_1")
	if err != nil || r.Counts == nil || r.Counts.Delivered != 1 || r.Source != "sdk:go" || r.TerminalAt == nil || len(r.Notifications) != 1 {
		t.Fatalf("run %+v %v", r, err)
	}
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.FixedZone("IST", 19800))
	page, err := c.ListRuns(ctx, ListRunsParams{Workflow: "order", Status: "completed", From: &from, Limit: 10, After: "run_9"})
	if err != nil || page.NextCursor != "run_0" || page.Runs[0].Environment != "prod" {
		t.Fatalf("page %+v %v", page, err)
	}
	if q := s.calls()[1].query; q != "after=run_9&from=2026-10-31T18%3A30%3A00Z&limit=10&status=completed&workflow=order" {
		t.Errorf("query %s", q)
	}
	w, err := c.GetWorkflow(ctx, "order")
	if err != nil || w.Channels[0] != "email" || w.PayloadSchema["type"] != "object" {
		t.Fatalf("workflow %+v %v", w, err)
	}
	n, err := c.GetNotification(ctx, "ntf_1")
	if err != nil || n.RecipientRef != "u1" || n.Events[0].Detail["provider"] != "ses" {
		t.Fatalf("notification %+v %v", n, err)
	}
	me, err := c.WhoAmI(ctx)
	if err != nil || me.Environment != "prod" {
		t.Fatalf("whoami %+v %v", me, err)
	}
	if _, err = c.CancelRun(ctx, "run_1"); err != nil {
		t.Fatal(err)
	}
	paths := []string{}
	for _, r := range s.calls() {
		paths = append(paths, r.method+" "+r.path)
	}
	want := "GET /v1/runs/run_1|GET /v1/runs|GET /v1/workflows/order|GET /v1/notifications/ntf_1|GET /v1/whoami|POST /v1/runs/run_1/cancel"
	if got := strings.Join(paths, "|"); got != want {
		t.Errorf("paths %s", got)
	}
}

func TestPathsAreEscaped(t *testing.T) {
	s := newServer(t, apiError(404, "not_found"))
	c, _ := client(t, s)
	_, _ = c.GetRun(context.Background(), "../admin?x=1")
	// The id stays one escaped path segment: no traversal, no query.
	if uri := s.calls()[0].uri; uri != "/v1/runs/..%2Fadmin%3Fx=1" {
		t.Errorf("request URI %s", uri)
	}
}

func TestBaseURLPathPrefix(t *testing.T) {
	s := newServer(t, jsonResp(200, `{"tenant_id":"t","application_id":"a","environment_id":"e","environment":"dev","api_key_id":"k","api_key_prefix":"aaaaaaaaaaaa","scopes":[]}`))
	c, err := New(WithAPIKey(testKey), WithBaseURL(s.srv.URL+"/notifex/"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.WhoAmI(context.Background()); err != nil || s.calls()[0].path != "/notifex/v1/whoami" {
		t.Fatalf("%v %v", err, s.calls())
	}
}

func TestUUIDv7(t *testing.T) {
	seen := map[string]bool{}
	prev := ""
	for range 1000 {
		u := newUUIDv7()
		if !uuidV7.MatchString(u) || seen[u] {
			t.Fatalf("bad or repeated: %s", u)
		}
		if u[:13] < prev[:min(len(prev), 13)] {
			t.Fatalf("not time-ordered: %s after %s", u, prev)
		}
		seen[u], prev = true, u
	}
}

func TestBackoffBounds(t *testing.T) {
	c := &Client{retry: withDefaults(RetryPolicy{})}
	for attempt := 1; attempt <= 40; attempt++ {
		limit := min(c.retry.MaxDelay, c.retry.BaseDelay<<min(attempt-1, 30))
		for range 50 {
			if d := c.backoff(attempt); d < 0 || d >= limit {
				t.Fatalf("attempt %d: %v outside [0, %v)", attempt, d, limit)
			}
		}
	}
}

func TestClientName(t *testing.T) {
	s := newServer(t, jsonResp(202, acceptedBody))
	c, _ := client(t, s, WithClientName("terraform/0.1.0"))
	if _, err := c.Trigger(context.Background(), trig()); err != nil {
		t.Fatal(err)
	}
	if got := s.calls()[0].header.Get("Notifex-Client"); got != "terraform/0.1.0" {
		t.Errorf("Notifex-Client = %q", got)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path+" "+r.Header.Get("Authorization"))
		if r.URL.Path == "/v1/whoami" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	c, err := New(WithBaseURL(srv.URL), WithAPIKey(testKey))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.WhoAmI(context.Background())
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusFound {
		t.Fatalf("err %v, want a 302 *Error", err)
	}
	if len(hits) != 1 {
		t.Fatalf("redirect followed: %v", hits)
	}
}
