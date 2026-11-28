package httptransport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/callback"
	"github.com/ticatwolves/notifex/internal/health"
	"github.com/ticatwolves/notifex/internal/ids"
	"github.com/ticatwolves/notifex/internal/ratelimit"
)

type fakeCallbacks struct {
	mu   sync.Mutex
	got  []callback.Request
	resp error
}

func (f *fakeCallbacks) VerifyWhatsApp(_ context.Context, _ uuid.UUID, mode, token, challenge string) (string, error) {
	if mode == "subscribe" && token == "right" {
		return challenge, nil
	}
	return "", callback.ErrUnauthorized
}

func (f *fakeCallbacks) Handle(_ context.Context, r callback.Request) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, r)
	return f.resp
}

// TestCallbackRoute: no API key or session is needed; the service's
// verdict maps to fixed statuses with no detail; the URI the vendor called
// and the raw body reach the service unchanged.
func TestCallbackRoute(t *testing.T) {
	t.Parallel()
	fake := &fakeCallbacks{}
	lim := DefaultLimits()
	lim.Callback = ratelimit.New(3, 3, 100)
	h := NewRouter(Deps{Service: "api", Metrics: prometheus.NewRegistry(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Health: health.NewRegistry(time.Second),
		Callbacks: fake, Limits: lim})
	cred := ids.Format(ids.Credential, uuid.Must(uuid.NewV7()))
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("X-Twilio-Signature", "sig")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := post("/v1/callbacks/twilio/"+cred+"?n=abc", "MessageSid=SM1&MessageStatus=delivered")
	assert.Equal(t, http.StatusNoContent, rec.Code)
	require.Len(t, fake.got, 1)
	assert.Equal(t, "twilio", fake.got[0].Provider)
	assert.Equal(t, "/v1/callbacks/twilio/"+cred+"?n=abc", fake.got[0].RequestURI)
	assert.Equal(t, "MessageSid=SM1&MessageStatus=delivered", string(fake.got[0].Body))
	assert.Equal(t, "sig", fake.got[0].Header.Get("X-Twilio-Signature"))

	for name, c := range map[string]struct {
		err  error
		code int
	}{
		"bad signature":  {callback.ErrUnauthorized, http.StatusUnauthorized},
		"not configured": {callback.ErrNotFound, http.StatusNotFound},
		"database down":  {errors.New("db: connection refused at 10.0.0.5"), http.StatusServiceUnavailable},
	} {
		fake.resp = c.err
		other := ids.Format(ids.Credential, uuid.Must(uuid.NewV7()))
		rec := post("/v1/callbacks/sendgrid/"+other, "[]")
		assert.Equal(t, c.code, rec.Code, name)
		assert.NotContains(t, rec.Body.String(), "10.0.0.5", "%s: no internal detail", name)
	}
	fake.resp = nil

	assert.Equal(t, http.StatusNotFound, post("/v1/callbacks/ses/not-an-id", "{}").Code)

	big := bytes.Repeat([]byte("x"), MaxRequestBody+1)
	req := httptest.NewRequest(http.MethodPost, "/v1/callbacks/sendgrid/"+ids.Format(ids.Credential, uuid.Must(uuid.NewV7())), bytes.NewReader(big))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)

	// Per-credential rate limit.
	limited := ids.Format(ids.Credential, uuid.Must(uuid.NewV7()))
	codes := []int{}
	for range 5 {
		codes = append(codes, post("/v1/callbacks/sendgrid/"+limited, "[]").Code)
	}
	assert.Contains(t, codes, http.StatusTooManyRequests)

	// WhatsApp handshake: the challenge is echoed as plain text only for
	// the right token.
	get := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/callbacks/whatsapp/"+ids.Format(ids.Credential, uuid.Must(uuid.NewV7()))+"?"+q, nil))
		return rec
	}
	rec = get("hub.mode=subscribe&hub.verify_token=right&hub.challenge=1158201444")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "1158201444", rec.Body.String())
	assert.Equal(t, "text/plain; charset=utf-8", rec.Header().Get("Content-Type"))
	assert.Equal(t, http.StatusUnauthorized, get("hub.mode=subscribe&hub.verify_token=wrong&hub.challenge=1").Code)

	// Off unless enabled: no Callbacks, no route.
	off := NewRouter(Deps{Service: "api", Metrics: prometheus.NewRegistry(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Health: health.NewRegistry(time.Second)})
	rec = httptest.NewRecorder()
	off.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/callbacks/sendgrid/"+cred, strings.NewReader("[]")))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}
