package httptransport

import (
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"

	"github.com/ticatwolves/notifex/internal/clientip"
	"github.com/ticatwolves/notifex/internal/health"
	"github.com/ticatwolves/notifex/internal/ratelimit"
)

// TestClientIPHeader: behind CloudFront every request reaches the api from
// the load balancer, so per-IP limits key on the header CloudFront sets
// (ADR-019 slice 6), and only when trust is switched on.
func TestClientIPHeader(t *testing.T) {
	t.Parallel()
	router := func(trust bool) func(remote, header string, extra ...string) int {
		h := NewRouter(Deps{Service: "api", Logger: slog.New(slog.DiscardHandler), Metrics: prometheus.NewRegistry(),
			Health: health.NewRegistry(time.Second), APIKeys: rejectAllAuth{},
			Limits:              Limits{Login: ratelimit.New(100, 100, 100), Credential: ratelimit.New(100, 100, 100), APIKeyFail: ratelimit.New(1, 1, 100)},
			TrustClientIPHeader: trust})
		return func(remote, header string, extra ...string) int {
			req := httptest.NewRequest("GET", "/v1/whoami", nil)
			req.RemoteAddr = remote
			req.Header.Set("Authorization", "Bearer nope")
			if header != "" {
				req.Header.Set(clientip.Header, header)
			}
			for _, v := range extra {
				req.Header.Add(clientip.Header, v)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			return w.Code
		}
	}
	const alb = "10.0.4.20:3000"

	trusted := router(true)
	assert.Equal(t, 401, trusted(alb, "203.0.113.1"))
	assert.Equal(t, 401, trusted(alb, "203.0.113.2"), "each viewer has its own budget behind the load balancer")
	assert.Equal(t, 429, trusted(alb, "203.0.113.1"))
	assert.Equal(t, 401, trusted(alb, "::ffff:203.0.113.3"), "a mapped address counts as its IPv4")
	assert.Equal(t, 429, trusted(alb, "203.0.113.3"))

	// Junk never becomes the key: a port, a list, a zone or two headers
	// fall back to the connection (all one bucket here).
	fallback := router(true)
	assert.Equal(t, 401, fallback(alb, "203.0.113.9:5555"))
	assert.Equal(t, 429, fallback(alb, "203.0.113.9, 198.51.100.1"))
	assert.Equal(t, 429, fallback(alb, "fe80::1%eth0"))
	assert.Equal(t, 429, fallback(alb, "203.0.113.10", "203.0.113.11"))
	assert.Equal(t, 429, fallback(alb, "not-an-ip"))

	// Without trust the header is just client input.
	untrusted := router(false)
	assert.Equal(t, 401, untrusted(alb, "203.0.113.1"))
	assert.Equal(t, 429, untrusted(alb, "203.0.113.2"), "a client can't pick its own address")
}
