package httptransport

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/ticatwolves/notifex/internal/callback"
	"github.com/ticatwolves/notifex/internal/ids"
)

// CallbackHandler verifies and applies vendor callbacks (callback.Service).
type CallbackHandler interface {
	Handle(ctx context.Context, r callback.Request) error
}

// registerCallbacks serves POST /v1/callbacks/{provider}/{credential_id}
// (ADR-015 §2): no API key or session; the provider's signature is the
// authentication. Responses carry no detail beyond the status.
func registerCallbacks(r *gin.Engine, d Deps) {
	lim := d.Limits.Callback
	r.POST("/v1/callbacks/:provider/:credential_id", func(c *gin.Context) {
		id, ok := pathID(c, "credential_id", ids.Credential)
		if !ok {
			return
		}
		if ok, retry := lim.Allow(id.String()); !ok {
			rateLimited(c, "rate_limited", retry)
			return
		}
		body, err := io.ReadAll(c.Request.Body)
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(c, http.StatusRequestEntityTooLarge, "payload_too_large", "body too large")
			return
		}
		if err != nil {
			writeError(c, http.StatusBadRequest, "validation_failed", "unreadable body")
			return
		}
		err = d.Callbacks.Handle(c.Request.Context(), callback.Request{
			Provider: c.Param("provider"), CredentialID: id, RequestURI: c.Request.URL.RequestURI(),
			Header: c.Request.Header, Body: body,
		})
		switch {
		case err == nil:
			c.Status(http.StatusNoContent)
		case errors.Is(err, callback.ErrNotFound):
			writeError(c, http.StatusNotFound, "not_found", "not found")
		case errors.Is(err, callback.ErrUnauthorized):
			writeError(c, http.StatusUnauthorized, "unauthenticated", "invalid signature")
		default:
			d.Logger.ErrorContext(c.Request.Context(), "callback failed", slog.String("provider", c.Param("provider")), slog.Any("error", err))
			c.Header("Retry-After", "30")
			writeError(c, http.StatusServiceUnavailable, "unavailable", "try again later")
		}
	})
}
