// Package notifex is the Go client for the Notifex data plane: trigger
// workflows and follow their runs and notifications (ADR-018).
//
//	client, err := notifex.New(notifex.WithBaseURL("https://api.example.com"), notifex.WithAPIKey(key))
//	run, err := client.Trigger(ctx, notifex.TriggerInput{
//		Workflow:   "order_shipped",
//		Recipients: []notifex.Recipient{{ID: "u_42", Email: "a@example.com"}},
//		Payload:    map[string]any{"order_id": "A123"},
//	})
//
// Triggers always carry an idempotency key (generated when you give none)
// and are retried safely on 429, 503, other 5xx and network errors.
package notifex

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Version is the SDK version, sent as Notifex-Client: sdk:go/<Version>.
const Version = "0.1.0"

// Environment variables read by New when the matching option is absent.
const (
	EnvAPIKey  = "NOTIFEX_API_KEY" //nolint:gosec // the variable's name, not a credential
	EnvBaseURL = "NOTIFEX_API_URL"
)

// RetryPolicy controls retries (ADR-018 §5).
type RetryPolicy struct {
	// MaxAttempts counts the first try; 1 disables retries. Default 3.
	MaxAttempts int
	// BaseDelay and MaxDelay bound the full-jitter exponential backoff.
	// Defaults 200 ms and 5 s.
	BaseDelay, MaxDelay time.Duration
	// MaxRetryAfter is the longest Retry-After the client waits out; a
	// longer one is returned to the caller as an *Error. Default 30 s.
	MaxRetryAfter time.Duration
}

// DefaultRetryPolicy is used unless WithRetry is given.
var DefaultRetryPolicy = RetryPolicy{MaxAttempts: 3, BaseDelay: 200 * time.Millisecond, MaxDelay: 5 * time.Second, MaxRetryAfter: 30 * time.Second}

type config struct {
	key, baseURL string
	hc           *http.Client
	timeout      time.Duration
	retry        RetryPolicy
	client       string
}

// Option configures a Client.
type Option func(*config)

// WithAPIKey sets the API key (default: $NOTIFEX_API_KEY).
func WithAPIKey(key string) Option { return func(c *config) { c.key = key } }

// WithBaseURL sets the API's base URL (default: $NOTIFEX_API_URL). It must
// be https, except for localhost, 127.0.0.1 and [::1].
func WithBaseURL(u string) Option { return func(c *config) { c.baseURL = u } }

// WithHTTPClient sets the HTTP client (default: a client with a 30 s timeout
// that never follows redirects). A client you pass is used as it is.
func WithHTTPClient(hc *http.Client) Option { return func(c *config) { c.hc = hc } }

// WithTimeout bounds each attempt when the default HTTP client is used.
// Bound a whole call, retries included, with the context.
func WithTimeout(d time.Duration) Option { return func(c *config) { c.timeout = d } }

// WithClientName replaces the Notifex-Client header ("sdk:go/<Version>"),
// for Notifex's own tools built on this SDK, such as the Terraform provider
// ("terraform/0.1.0"). The API only uses it to label runs (ADR-018 §3).
func WithClientName(name string) Option { return func(c *config) { c.client = name } }

// WithRetry replaces the retry policy; zero fields keep their defaults.
func WithRetry(p RetryPolicy) Option { return func(c *config) { c.retry = p } }

// Client calls the Notifex data plane. It is safe for concurrent use.
type Client struct {
	base  *url.URL
	key   string // never logged, printed or put in an error
	hc    *http.Client
	retry RetryPolicy
	// client is the Notifex-Client header value.
	client string
	// Test seams.
	sleep  func(d time.Duration, done <-chan struct{}) bool
	newKey func() string
	now    func() time.Time
}

// ErrConfig reports a missing or unsafe client setting.
var ErrConfig = errors.New("notifex: invalid configuration")

// New returns a Client. It fails when the key or base URL is missing, or
// when the base URL is plain http to anything but localhost.
func New(opts ...Option) (*Client, error) {
	cfg := config{key: os.Getenv(EnvAPIKey), baseURL: os.Getenv(EnvBaseURL), retry: DefaultRetryPolicy, timeout: 30 * time.Second,
		client: "sdk:go/" + Version}
	for _, o := range opts {
		o(&cfg)
	}
	if strings.TrimSpace(cfg.key) == "" {
		return nil, fmt.Errorf("%w: no API key (WithAPIKey or $%s)", ErrConfig, EnvAPIKey)
	}
	base, err := parseBase(cfg.baseURL)
	if err != nil {
		return nil, err
	}
	hc := cfg.hc
	if hc == nil {
		// Never follow redirects: a 3xx comes back as an *Error, and the key is
		// never sent on to wherever it points.
		hc = &http.Client{Timeout: cfg.timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &Client{base: base, key: strings.TrimSpace(cfg.key), hc: hc, retry: withDefaults(cfg.retry), client: cfg.client,
		sleep: sleepCtx, newKey: newUUIDv7, now: time.Now}, nil
}

func parseBase(raw string) (*url.URL, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("%w: no base URL (WithBaseURL or $%s)", ErrConfig, EnvBaseURL)
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%w: base URL must be absolute, like https://api.example.com", ErrConfig)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return nil, fmt.Errorf("%w: base URL must use https (plain http only for localhost)", ErrConfig)
		}
	default:
		return nil, fmt.Errorf("%w: base URL must use https", ErrConfig)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%w: base URL must not carry credentials, a query or a fragment", ErrConfig)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func withDefaults(p RetryPolicy) RetryPolicy {
	d := DefaultRetryPolicy
	if p.MaxAttempts > 0 {
		d.MaxAttempts = p.MaxAttempts
	}
	if p.BaseDelay > 0 {
		d.BaseDelay = p.BaseDelay
	}
	if p.MaxDelay > 0 {
		d.MaxDelay = p.MaxDelay
	}
	if p.MaxRetryAfter > 0 {
		d.MaxRetryAfter = p.MaxRetryAfter
	}
	return d
}

// String never shows the API key (value receiver, so %v and %+v of a
// Client value are covered too).
func (c Client) String() string { return "notifex.Client{" + c.base.String() + ", key redacted}" }

// GoString never shows the API key, even with %#v.
func (c Client) GoString() string { return c.String() }
