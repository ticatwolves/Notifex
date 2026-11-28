package vendor_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/channel"
	"github.com/ticatwolves/notifex/internal/channel/vendor"
	"github.com/ticatwolves/notifex/internal/workflow/render"
)

const entraTenant, entraClient = "11111111-2222-3333-4444-555555555555", "66666666-7777-8888-9999-000000000000"

type graphFake struct {
	mu         sync.Mutex
	tokenForms []url.Values
	tokenPaths []string
	sends      []*http.Request
	bodies     [][]byte
	sendStatus int
	sendBody   string
}

func (f *graphFake) server(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token") {
			form, _ := url.ParseQuery(string(b))
			f.tokenForms = append(f.tokenForms, form)
			f.tokenPaths = append(f.tokenPaths, r.URL.Path)
			if form.Get("client_secret") == "wrong" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"error":"invalid_client"}`)
				return
			}
			_, _ = io.WriteString(w, `{"token_type":"Bearer","expires_in":3599,"access_token":"graph-token"}`)
			return
		}
		f.sends = append(f.sends, r)
		f.bodies = append(f.bodies, b)
		if f.sendStatus != 0 {
			w.WriteHeader(f.sendStatus)
			_, _ = io.WriteString(w, f.sendBody)
			return
		}
		w.Header().Set("request-id", "req-1")
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(s.Close)
	return s
}

func outlookMsg() channel.Message {
	return channel.Message{NotificationID: uuid.Must(uuid.NewV7()), TenantID: uuid.Must(uuid.NewV7()), Channel: "outlook", To: "user@example.com",
		ReplyTo: "help@acme.test", Email: &render.EmailOutput{Subject: "Order A1", HTML: "<p>Hi</p>", Text: "Hi"}}
}

func graphCred(secret string) channel.Credential {
	return channel.Credential{Mode: "byo", Provider: "graph_app",
		Config: map[string]any{"entra_tenant_id": entraTenant, "client_id": entraClient, "sender": "orders@acme.test"},
		Secret: map[string]any{"client_secret": secret}}
}

func TestOutlookGraph(t *testing.T) {
	t.Parallel()
	f := &graphFake{}
	srv := f.server(t)
	o := vendor.NewOutlook(loopback)
	o.LoginBase, o.GraphBase = srv.URL, srv.URL
	m := outlookMsg()
	res, err := o.Send(context.Background(), m, graphCred("test-client-secret"))
	require.NoError(t, err)
	assert.True(t, res.Delivered, "Graph's 202 is delivery (ADR-007: API success)")
	assert.Equal(t, "req-1", res.VendorMessageID)

	f.mu.Lock()
	require.Len(t, f.tokenForms, 1)
	assert.Equal(t, "/"+entraTenant+"/oauth2/v2.0/token", f.tokenPaths[0])
	assert.Equal(t, "client_credentials", f.tokenForms[0].Get("grant_type"))
	assert.Equal(t, vendor.GraphScope, f.tokenForms[0].Get("scope"))
	assert.Equal(t, entraClient, f.tokenForms[0].Get("client_id"))
	r := f.sends[0]
	assert.Equal(t, "/v1.0/users/orders@acme.test/sendMail", r.URL.Path)
	assert.Equal(t, "Bearer graph-token", r.Header.Get("Authorization"))
	var body map[string]any
	require.NoError(t, json.Unmarshal(f.bodies[0], &body))
	assert.Equal(t, false, body["saveToSentItems"])
	msg := body["message"].(map[string]any)
	assert.Equal(t, "Order A1", msg["subject"])
	assert.Equal(t, map[string]any{"contentType": "HTML", "content": "<p>Hi</p>"}, msg["body"])
	assert.Equal(t, []any{map[string]any{"emailAddress": map[string]any{"address": "user@example.com"}}}, msg["toRecipients"])
	assert.Equal(t, []any{map[string]any{"emailAddress": map[string]any{"address": "help@acme.test"}}}, msg["replyTo"])
	assert.Equal(t, []any{map[string]any{"name": "x-notifex-notification-id", "value": m.NotificationID.String()}}, msg["internetMessageHeaders"])
	f.mu.Unlock()

	// The app token is reused.
	_, err = o.Send(context.Background(), outlookMsg(), graphCred("test-client-secret"))
	require.NoError(t, err)
	f.mu.Lock()
	assert.Len(t, f.tokenForms, 1)
	f.mu.Unlock()
}

func TestOutlookFailures(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		status    int
		body      string
		code      string
		retryable bool
	}{
		"bad recipient":   {400, `{"error":{"code":"ErrorInvalidRecipients"}}`, "invalid_recipient", false},
		"no such mailbox": {404, `{"error":{"code":"ErrorInvalidUser"}}`, "sender_not_found", false},
		"not allowed":     {403, `{"error":{"code":"ErrorAccessDenied"}}`, "auth_failed", false},
		"throttled":       {429, `{"error":{"code":"ApplicationThrottled"}}`, "rate_limited", true},
		"graph down":      {503, `{"error":{"code":"ServiceNotAvailable"}}`, "vendor_unavailable", true},
	} {
		f := &graphFake{sendStatus: c.status, sendBody: c.body}
		srv := f.server(t)
		o := vendor.NewOutlook(loopback)
		o.LoginBase, o.GraphBase = srv.URL, srv.URL
		_, err := o.Send(context.Background(), outlookMsg(), graphCred("s"))
		se := classify(t, err)
		assert.Equal(t, c.code, se.Code, name)
		assert.Equal(t, c.retryable, se.Retryable, name)
	}
	f := &graphFake{}
	srv := f.server(t)
	o := vendor.NewOutlook(loopback)
	o.LoginBase, o.GraphBase = srv.URL, srv.URL
	_, err := o.Send(context.Background(), outlookMsg(), graphCred("wrong"))
	assert.Equal(t, "auth_failed", classify(t, err).Code, "Entra refuses the secret")

	noTo := outlookMsg()
	noTo.To = ""
	_, err = o.Send(context.Background(), noTo, graphCred("s"))
	assert.Equal(t, "recipient_missing", classify(t, err).Code)
	inj := outlookMsg()
	inj.Email.Subject = "Hi\r\nBcc: v@x.test"
	_, err = o.Send(context.Background(), inj, graphCred("s"))
	assert.Equal(t, "invalid_content", classify(t, err).Code)
	bad := graphCred("s")
	bad.Config["entra_tenant_id"] = "../evil"
	_, err = o.Send(context.Background(), outlookMsg(), bad)
	assert.Equal(t, "credential_invalid", classify(t, err).Code, "no path injection through the tenant id")
}

func TestTeamsWorkflow(t *testing.T) {
	t.Parallel()
	rc := &recorder{respond: status(202)}
	srv := rc.server(t)
	tm := vendor.NewTeams(loopback)
	tm.AllowTestURL = true
	m := outlookMsg()
	m.To = ""
	res, err := tm.Send(context.Background(), m, channel.Credential{Secret: map[string]any{"webhook_url": srv.URL + "/workflows/abc/triggers/manual/paths/invoke?sig=x"}})
	require.NoError(t, err)
	assert.True(t, res.Delivered)
	_, b := rc.last()
	var card map[string]any
	require.NoError(t, json.Unmarshal(b, &card))
	att := card["attachments"].([]any)[0].(map[string]any)
	assert.Equal(t, "application/vnd.microsoft.card.adaptive", att["contentType"])
	body := att["content"].(map[string]any)["body"].([]any)
	assert.Equal(t, "Order A1", body[0].(map[string]any)["text"], "the subject is the card title")
	assert.Equal(t, "Hi", body[1].(map[string]any)["text"])

	rc.respond = status(404)
	_, err = tm.Send(context.Background(), m, channel.Credential{Secret: map[string]any{"webhook_url": srv.URL + "/workflows/abc"}})
	assert.Equal(t, "destination_gone", classify(t, err).Code)

	strict := vendor.NewTeams(loopback)
	_, err = strict.Send(context.Background(), m, channel.Credential{Secret: map[string]any{"webhook_url": srv.URL + "/workflows/abc"}})
	assert.Equal(t, "credential_invalid", classify(t, err).Code, "only Microsoft workflow hosts")
}
