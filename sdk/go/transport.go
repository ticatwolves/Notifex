package notifex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ticatwolves/notifex/sdk/go/internal/wire"
)

// retryMode says which failures a call may retry (ADR-018 §5).
type retryMode int

const (
	// retrySafe: reads, cancel (idempotent) and trigger (idempotency key):
	// 429, 503, other 5xx and network errors.
	retrySafe retryMode = iota
	// retryUnsent: replay has no idempotency key, so only failures that prove
	// the request wasn't processed: 429, or a connection that never opened.
	retryUnsent
)

const (
	maxResponseBytes = 8 << 20
	maxErrorBytes    = 64 << 10
)

type request struct {
	method, path string
	query        url.Values
	body         any
	idemKey      string
	mode         retryMode
}

func sleepCtx(d time.Duration, done <-chan struct{}) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-done:
		return false
	}
}

// do sends r, retrying per policy, and decodes a 2xx body into out (if non-nil).
func (c *Client) do(ctx context.Context, r request, out any) error {
	var body []byte
	if r.body != nil {
		b, err := json.Marshal(r.body)
		if err != nil {
			return fmt.Errorf("notifex: encode request: %w", err)
		}
		body = b
	}
	// r.path is already escaped (ids are url.PathEscape'd), so it is joined
	// to the base's escaped form; url.URL.String() would escape it twice.
	target := c.base.String() + r.path
	if q := r.query.Encode(); q != "" {
		target += "?" + q
	}

	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, r.method, target, bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("notifex: build request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+c.key)
		req.Header.Set("Notifex-Client", "sdk:go/"+Version)
		req.Header.Set("User-Agent", "notifex-go/"+Version)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if r.idemKey != "" {
			req.Header.Set("Idempotency-Key", r.idemKey)
		}

		resp, err := c.hc.Do(req) //nolint:bodyclose // closed by decode or parseError (drain)
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("notifex: %s %s: %w", r.method, r.path, ctx.Err())
			}
			if attempt >= c.retry.MaxAttempts || (r.mode == retryUnsent && !neverSent(err)) {
				return fmt.Errorf("notifex: %s %s: %w", r.method, r.path, err)
			}
			if !c.sleep(c.backoff(attempt), ctx.Done()) {
				return fmt.Errorf("notifex: %s %s: %w", r.method, r.path, ctx.Err())
			}
			continue
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return decode(resp, out)
		}
		apiErr := c.parseError(resp)
		if attempt >= c.retry.MaxAttempts || !retryableStatus(resp.StatusCode, r.mode) {
			return apiErr
		}
		wait, ok := c.waitFor(apiErr, attempt)
		if !ok {
			return apiErr // the API asked for a longer wait than we'll sit out
		}
		if !c.sleep(wait, ctx.Done()) {
			return fmt.Errorf("notifex: %s %s: %w", r.method, r.path, ctx.Err())
		}
	}
}

func retryableStatus(code int, mode retryMode) bool {
	if code == http.StatusTooManyRequests {
		return true
	}
	return mode == retrySafe && code >= 500
}

// waitFor picks the delay before the next attempt; false when the API's
// requested wait exceeds MaxRetryAfter.
func (c *Client) waitFor(e *Error, attempt int) (time.Duration, bool) {
	if e.RetryAfter > 0 {
		return e.RetryAfter, e.RetryAfter <= c.retry.MaxRetryAfter
	}
	if e.RetryAt != nil {
		d := e.RetryAt.Sub(c.now())
		if d > c.retry.MaxRetryAfter {
			return 0, false
		}
		if d > 0 {
			return d, true
		}
	}
	return c.backoff(attempt), true
}

// backoff is full jitter: uniform in [0, min(MaxDelay, BaseDelay·2^(attempt-1))).
func (c *Client) backoff(attempt int) time.Duration {
	ceiling := c.retry.MaxDelay
	if attempt < 31 {
		if d := c.retry.BaseDelay << (attempt - 1); d > 0 && d < ceiling {
			ceiling = d
		}
	}
	if ceiling <= 0 {
		return 0
	}
	return rand.N(ceiling) //nolint:gosec // jitter, not security
}

// neverSent reports a failure before the request left: dialing or DNS.
func neverSent(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return true
	}
	var dns *net.DNSError
	return errors.As(err, &dns)
}

func decode(resp *http.Response, out any) error {
	defer drain(resp)
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(out); err != nil {
		return fmt.Errorf("notifex: decode response: %w", err)
	}
	return nil
}

func (c *Client) parseError(resp *http.Response) *Error {
	defer drain(resp)
	e := &Error{StatusCode: resp.StatusCode, Code: "http_" + strconv.Itoa(resp.StatusCode), Message: http.StatusText(resp.StatusCode),
		RequestID: resp.Header.Get("X-Request-ID"), RetryAfter: retryAfter(resp.Header.Get("Retry-After"), c.now())}
	var w wire.Error
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxErrorBytes)).Decode(&w); err == nil && w.Error.Code != "" {
		e.Code, e.Message = string(w.Error.Code), w.Error.Message
		if w.Error.RequestID != nil {
			e.RequestID = *w.Error.RequestID
		}
		e.RetryAt = w.Error.RetryAfter
		if w.Error.Details != nil {
			for _, d := range *w.Error.Details {
				e.Details = append(e.Details, problemOf(d))
			}
		}
	}
	return e
}

// retryAfter parses seconds or an HTTP date; 0 when absent or invalid.
func retryAfter(v string, now time.Time) time.Duration {
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(v); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBytes))
	_ = resp.Body.Close()
}
