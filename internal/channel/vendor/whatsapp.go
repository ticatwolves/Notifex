package vendor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ticatwolves/notifex/internal/channel"
	"github.com/ticatwolves/notifex/internal/netguard"
)

// GraphVersion is the pinned Meta Graph API version. Meta retires versions
// about two years after release; bump it deliberately and re-run the tests.
const GraphVersion = "v23.0"

// WhatsApp sends template messages through Meta's WhatsApp Cloud API
// (ADR-015 §7). Acceptance is `sent`; delivery arrives as a signed webhook.
// The notification id rides in biz_opaque_callback_data so receipts find it.
type WhatsApp struct {
	Client *http.Client
	Base   string // https://graph.facebook.com (tests replace it)
}

// NewWhatsApp returns a WhatsApp sender over a guarded client.
func NewWhatsApp(g *netguard.Guard) *WhatsApp {
	return &WhatsApp{Client: g.HTTPClient(20*time.Second, nil), Base: "https://graph.facebook.com"}
}

var waPhoneID = regexp.MustCompile(`^[0-9]{5,25}$`)

// waPermanent maps Meta error codes to our codes; anything not here falls
// back to the HTTP status.
var waPermanent = map[int]string{
	131026: "recipient_unreachable",  // not on WhatsApp, or can't receive
	131030: "recipient_not_allowed",  // test number not in the allowed list
	131047: "outside_service_window", // free-form after 24 h (we only send templates)
	131051: "push_rejected",          // unsupported message type
	132000: "template_mismatch",      // parameter count doesn't match the approved template
	132001: "template_not_found",     // name or language not approved
	132005: "template_mismatch",      // rendered text too long
	132007: "template_rejected",      // policy
	132012: "template_mismatch",      // parameter format
	133010: "sender_not_registered",  // phone number not registered
	368:    "sender_blocked",         // policy violation
	190:    "auth_failed",            // expired or revoked access token
	10:     "auth_failed",            // permission denied
	200:    "auth_failed",            // permission
}

// waRetryable are Meta's throttling and transient codes.
var waRetryable = map[int]bool{4: true, 80007: true, 130429: true, 131048: true, 131056: true, 131000: true, 131016: true, 2: true}

// Send implements channel.Sender.
func (w *WhatsApp) Send(ctx context.Context, m channel.Message, c channel.Credential) (channel.Result, error) {
	if m.WhatsApp == nil {
		return channel.Result{}, channel.Permanent("render_failed", "no WhatsApp content")
	}
	if m.To == "" {
		return channel.Result{}, channel.Permanent("recipient_missing", "no WhatsApp number")
	}
	phoneID := cfgStr(c.Config, "phone_number_id")
	if !waPhoneID.MatchString(phoneID) {
		return channel.Result{}, channel.Permanent("credential_invalid", "the WhatsApp phone number id is invalid")
	}
	params := make([]map[string]string, len(m.WhatsApp.Parameters))
	for i, p := range m.WhatsApp.Parameters {
		params[i] = map[string]string{"type": "text", "text": p}
	}
	tpl := map[string]any{"name": m.WhatsApp.Name, "language": map[string]string{"code": m.WhatsApp.Language}}
	if len(params) > 0 {
		tpl["components"] = []map[string]any{{"type": "body", "parameters": params}}
	}
	body, err := json.Marshal(map[string]any{
		"messaging_product": "whatsapp", "recipient_type": "individual", "to": strings.TrimPrefix(m.To, "+"),
		"type": "template", "template": tpl, "biz_opaque_callback_data": m.NotificationID.String(),
	})
	if err != nil {
		return channel.Result{}, channel.Permanent("render_failed", "the message is not encodable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.Base+"/"+GraphVersion+"/"+phoneID+"/messages", bytes.NewReader(body))
	if err != nil {
		return channel.Result{}, channel.Permanent("credential_invalid", "bad WhatsApp request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfgStr(c.Secret, "access_token"))
	resp, err := w.Client.Do(req)
	if err != nil {
		return channel.Result{}, netError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
		Error struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, respLimit)).Decode(&out)
	netguard.Drain(resp.Body, respLimit)
	if resp.StatusCode == http.StatusOK && len(out.Messages) > 0 {
		return channel.Result{VendorMessageID: short(out.Messages[0].ID, 128)}, nil
	}
	if code, ok := waPermanent[out.Error.Code]; ok {
		return channel.Result{}, channel.Permanent(code, fmt.Sprintf("WhatsApp rejected the message (error %d)", out.Error.Code))
	}
	if waRetryable[out.Error.Code] {
		return channel.Result{}, &channel.SendError{Code: "rate_limited", Message: fmt.Sprintf("WhatsApp is throttling (error %d)", out.Error.Code),
			Retryable: true, RetryAfter: max(retryAfter(resp.Header), 30*time.Second)}
	}
	return channel.Result{}, httpStatus(resp.StatusCode, resp.Header, "whatsapp_rejected")
}
