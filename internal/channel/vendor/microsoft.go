package vendor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ticatwolves/notifex/internal/channel"
	"github.com/ticatwolves/notifex/internal/credential"
	"github.com/ticatwolves/notifex/internal/netguard"
)

// GraphScope is the client-credentials scope for Microsoft Graph.
const GraphScope = "https://graph.microsoft.com/.default"

var entraGUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Outlook sends mail through Microsoft Graph sendMail with the tenant's
// Entra app (client credentials). Graph's 202 is delivery for billing
// (ADR-007: API success). Only the public cloud hosts are used; sovereign
// clouds aren't supported.
type Outlook struct {
	Client *http.Client
	// LoginBase and GraphBase replace the Microsoft hosts (tests only).
	LoginBase string // https://login.microsoftonline.com
	GraphBase string // https://graph.microsoft.com
	Now       func() time.Time

	mu     sync.Mutex
	tokens map[string]oauthToken
}

// NewOutlook returns an Outlook sender over a guarded client.
func NewOutlook(g *netguard.Guard) *Outlook {
	return &Outlook{Client: g.HTTPClient(20*time.Second, nil), LoginBase: "https://login.microsoftonline.com",
		GraphBase: "https://graph.microsoft.com", Now: time.Now, tokens: map[string]oauthToken{}}
}

func (o *Outlook) cacheKey(tenantID, clientID, secret string) string {
	sum := sha256.Sum256([]byte(tenantID + "|" + clientID + "|" + secret))
	return hex.EncodeToString(sum[:])
}

func (o *Outlook) token(ctx context.Context, tenantID, clientID, secret string) (string, error) {
	key := o.cacheKey(tenantID, clientID, secret)
	now := o.Now()
	o.mu.Lock()
	if t, ok := o.tokens[key]; ok && now.Before(t.expiry) {
		o.mu.Unlock()
		return t.value, nil
	}
	o.mu.Unlock()
	form := url.Values{"client_id": {clientID}, "client_secret": {secret}, "scope": {GraphScope}, "grant_type": {"client_credentials"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.LoginBase+"/"+tenantID+"/oauth2/v2.0/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", channel.Permanent("credential_invalid", "bad token request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := o.Client.Do(req)
	if err != nil {
		return "", netError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, respLimit)).Decode(&out)
	netguard.Drain(resp.Body, respLimit)
	switch {
	case resp.StatusCode == http.StatusOK && out.AccessToken != "":
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized:
		return "", channel.Permanent("auth_failed", "Microsoft Entra refused the app's client secret (expired or wrong?)")
	default:
		return "", httpStatus(resp.StatusCode, resp.Header, "auth_failed")
	}
	ttl := time.Duration(max(out.ExpiresIn, 60)) * time.Second
	o.mu.Lock()
	if len(o.tokens) > 1000 {
		o.tokens = map[string]oauthToken{}
	}
	o.tokens[key] = oauthToken{value: out.AccessToken, expiry: now.Add(ttl - min(5*time.Minute, ttl/2))}
	o.mu.Unlock()
	return out.AccessToken, nil
}

// Send implements channel.Sender for outlook/graph_app.
func (o *Outlook) Send(ctx context.Context, m channel.Message, c channel.Credential) (channel.Result, error) {
	if m.Email == nil {
		return channel.Result{}, channel.Permanent("render_failed", "no mail content")
	}
	if m.To == "" {
		return channel.Result{}, channel.Permanent("recipient_missing", "Outlook mail needs the recipient's email address")
	}
	tenantID, clientID, sender := cfgStr(c.Config, "entra_tenant_id"), cfgStr(c.Config, "client_id"), cfgStr(c.Config, "sender")
	secret := cfgStr(c.Secret, "client_secret")
	if !entraGUID.MatchString(tenantID) || !entraGUID.MatchString(clientID) || sender == "" || secret == "" {
		return channel.Result{}, channel.Permanent("credential_invalid", "the Outlook credential is invalid; update it")
	}
	if !headerSafe(m.To, m.Email.Subject, m.ReplyTo) {
		return channel.Result{}, channel.Permanent("invalid_content", "a header field contains a line break")
	}
	tok, err := o.token(ctx, tenantID, clientID, secret)
	if err != nil {
		return channel.Result{}, err
	}
	body := map[string]string{"contentType": "Text", "content": m.Email.Text}
	if m.Email.HTML != "" {
		body = map[string]string{"contentType": "HTML", "content": m.Email.HTML}
	}
	msg := map[string]any{
		"subject":                m.Email.Subject,
		"body":                   body,
		"toRecipients":           []any{map[string]any{"emailAddress": map[string]string{"address": m.To}}},
		"internetMessageHeaders": []any{map[string]string{"name": "x-notifex-notification-id", "value": m.NotificationID.String()}},
	}
	if m.ReplyTo != "" {
		msg["replyTo"] = []any{map[string]any{"emailAddress": map[string]string{"address": m.ReplyTo}}}
	}
	raw, err := json.Marshal(map[string]any{"message": msg, "saveToSentItems": false})
	if err != nil {
		return channel.Result{}, channel.Permanent("render_failed", "the mail is not encodable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.GraphBase+"/v1.0/users/"+url.PathEscape(sender)+"/sendMail", bytes.NewReader(raw))
	if err != nil {
		return channel.Result{}, channel.Permanent("credential_invalid", "bad Graph request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := o.Client.Do(req)
	if err != nil {
		return channel.Result{}, netError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, respLimit)).Decode(&out)
	netguard.Drain(resp.Body, respLimit)
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK {
		return channel.Result{VendorMessageID: short(resp.Header.Get("request-id"), 128), Delivered: true}, nil
	}
	switch out.Error.Code {
	case "ErrorInvalidRecipients", "ErrorInvalidRecipientsCount":
		return channel.Result{}, channel.Permanent("invalid_recipient", "Graph: "+out.Error.Code)
	case "ErrorInvalidUser", "MailboxNotEnabledForRESTAPI", "ResourceNotFound":
		return channel.Result{}, channel.Permanent("sender_not_found", "Graph: the sender mailbox isn't available ("+out.Error.Code+")")
	case "ErrorAccessDenied", "Authorization_RequestDenied", "InvalidAuthenticationToken":
		if resp.StatusCode == http.StatusUnauthorized {
			o.mu.Lock()
			delete(o.tokens, o.cacheKey(tenantID, clientID, secret))
			o.mu.Unlock()
		}
		return channel.Result{}, channel.Permanent("auth_failed", "Graph: the app can't send as this mailbox ("+out.Error.Code+")")
	case "ErrorMessageSizeExceeded":
		return channel.Result{}, channel.Permanent("email_rejected", "Graph: message too large")
	}
	return channel.Result{}, httpStatus(resp.StatusCode, resp.Header, "email_rejected")
}

// Teams posts an Adaptive Card to a Teams Workflows webhook (outlook/
// teams_workflow). A 2xx is delivery.
type Teams struct {
	Client *http.Client
	// AllowTestURL skips the Microsoft host rule (tests only).
	AllowTestURL bool
}

// NewTeams returns a Teams sender over a guarded client.
func NewTeams(g *netguard.Guard) *Teams {
	return &Teams{Client: g.HTTPClient(15*time.Second, nil)}
}

// Send implements channel.Sender.
func (t *Teams) Send(ctx context.Context, m channel.Message, c channel.Credential) (channel.Result, error) {
	if m.Email == nil {
		return channel.Result{}, channel.Permanent("render_failed", "no content")
	}
	hook := cfgStr(c.Secret, "webhook_url")
	if err := credential.TeamsWorkflowURL(hook); err != nil && !t.AllowTestURL {
		return channel.Result{}, channel.Permanent("credential_invalid", "the Teams webhook URL is invalid; update the credential")
	}
	blocks := []any{}
	if m.Email.Subject != "" {
		blocks = append(blocks, map[string]any{"type": "TextBlock", "text": m.Email.Subject, "weight": "Bolder", "size": "Medium", "wrap": true})
	}
	if m.Email.Text != "" {
		blocks = append(blocks, map[string]any{"type": "TextBlock", "text": m.Email.Text, "wrap": true})
	}
	raw, err := json.Marshal(map[string]any{"type": "message", "attachments": []any{map[string]any{
		"contentType": "application/vnd.microsoft.card.adaptive",
		"content": map[string]any{"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard",
			"version": "1.4", "body": blocks},
	}}})
	if err != nil {
		return channel.Result{}, channel.Permanent("render_failed", "the card is not encodable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook, bytes.NewReader(raw))
	if err != nil {
		return channel.Result{}, channel.Permanent("credential_invalid", "the Teams webhook URL is invalid; update the credential")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.Client.Do(req)
	if err != nil {
		return channel.Result{}, netError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	netguard.Drain(resp.Body, respLimit)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return channel.Result{Delivered: true}, nil
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return channel.Result{}, channel.Permanent("destination_gone", "the Teams workflow no longer exists or was turned off")
	}
	return channel.Result{}, httpStatus(resp.StatusCode, resp.Header, "teams_rejected")
}
