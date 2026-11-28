package vendor_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/channel"
	"github.com/ticatwolves/notifex/internal/channel/vendor"
	"github.com/ticatwolves/notifex/internal/workflow/render"
)

func waMsg() channel.Message {
	return channel.Message{NotificationID: uuid.Must(uuid.NewV7()), TenantID: uuid.Must(uuid.NewV7()), Channel: "whatsapp", To: "+919876543210",
		WhatsApp: &render.WhatsAppOutput{Name: "order_shipped", Language: "en_US", Parameters: []string{"Ada", "A1"}}}
}

func TestWhatsAppSend(t *testing.T) {
	t.Parallel()
	rc := &recorder{respond: body(200, `{"messaging_product":"whatsapp","contacts":[{"wa_id":"919876543210"}],"messages":[{"id":"wamid.HBgM"}]}`)}
	srv := rc.server(t)
	wa := vendor.NewWhatsApp(loopback)
	wa.Base = srv.URL
	cred := channel.Credential{Mode: "byo", Provider: "cloud_api", Config: map[string]any{"phone_number_id": "106540352242922"},
		Secret: map[string]any{"access_token": "test-access-token", "app_secret": "x"}}
	m := waMsg()
	res, err := wa.Send(context.Background(), m, cred)
	require.NoError(t, err)
	assert.Equal(t, "wamid.HBgM", res.VendorMessageID)
	assert.False(t, res.Delivered, "sent; delivery arrives as a webhook")

	r, b := rc.last()
	assert.Equal(t, "/"+vendor.GraphVersion+"/106540352242922/messages", r.URL.Path)
	assert.Equal(t, "Bearer test-access-token", r.Header.Get("Authorization"))
	var got map[string]any
	require.NoError(t, json.Unmarshal(b, &got))
	assert.Equal(t, "919876543210", got["to"])
	assert.Equal(t, "template", got["type"])
	assert.Equal(t, m.NotificationID.String(), got["biz_opaque_callback_data"], "receipts find the notification by this")
	assert.JSONEq(t, `{"name":"order_shipped","language":{"code":"en_US"},"components":[{"type":"body","parameters":[{"type":"text","text":"Ada"},{"type":"text","text":"A1"}]}]}`,
		mustJSON(t, got["template"]))

	for name, c := range map[string]struct {
		status    int
		resp      string
		code      string
		retryable bool
	}{
		"template missing": {400, `{"error":{"code":132001,"message":"Template name does not exist in the translation"}}`, "template_not_found", false},
		"param mismatch":   {400, `{"error":{"code":132000}}`, "template_mismatch", false},
		"not on WhatsApp":  {400, `{"error":{"code":131026}}`, "recipient_unreachable", false},
		"token expired":    {401, `{"error":{"code":190,"type":"OAuthException"}}`, "auth_failed", false},
		"throttled":        {429, `{"error":{"code":130429}}`, "rate_limited", true},
		"pair rate limit":  {400, `{"error":{"code":131056}}`, "rate_limited", true},
		"meta down":        {500, `{"error":{"code":1}}`, "vendor_unavailable", true},
		"unknown 4xx":      {400, `{"error":{"code":100}}`, "whatsapp_rejected", false},
	} {
		rc.respond = body(c.status, c.resp)
		_, err := wa.Send(context.Background(), waMsg(), cred)
		se := classify(t, err)
		assert.Equal(t, c.code, se.Code, name)
		assert.Equal(t, c.retryable, se.Retryable, name)
	}
	_, err = wa.Send(context.Background(), waMsg(), channel.Credential{Config: map[string]any{"phone_number_id": "../me"}})
	assert.Equal(t, "credential_invalid", classify(t, err).Code)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}
