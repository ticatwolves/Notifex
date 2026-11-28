package vendor

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ticatwolves/notifex/internal/channel"
	"github.com/ticatwolves/notifex/internal/credential"
	"github.com/ticatwolves/notifex/internal/netguard"
)

// ---- shared: per-token results (ADR-015 §7)

type tokenResult struct {
	masked string
	id     string
	err    *channel.SendError
}

func maskToken(t string) string {
	if len(t) <= 4 {
		return "***"
	}
	return "***" + t[len(t)-4:]
}

// aggregate turns per-token results into one outcome: sent if any token was
// accepted (failed tokens are not retried, to avoid duplicate pushes);
// retryable if none was accepted and any failure is retryable; otherwise
// permanent with the first failure's code.
func aggregate(rs []tokenResult) (channel.Result, error) {
	var ids []string
	var failed []map[string]any
	var firstRetry, firstPerm *channel.SendError
	for _, r := range rs {
		if r.err == nil {
			ids = append(ids, r.id)
			continue
		}
		failed = append(failed, map[string]any{"token": r.masked, "code": r.err.Code})
		switch {
		case r.err.Retryable && firstRetry == nil:
			firstRetry = r.err
		case !r.err.Retryable && firstPerm == nil:
			firstPerm = r.err
		}
	}
	if len(ids) > 0 {
		id := ids[0]
		if len(ids) > 1 {
			id += fmt.Sprintf(" (+%d)", len(ids)-1)
		}
		detail := map[string]any{"tokens": len(rs), "accepted": len(ids)}
		if len(failed) > 0 {
			detail["failed"] = failed
		}
		return channel.Result{VendorMessageID: short(id, 128), Detail: detail}, nil
	}
	if firstRetry != nil {
		return channel.Result{}, firstRetry
	}
	if firstPerm == nil {
		return channel.Result{}, channel.Permanent("recipient_missing", "no push tokens")
	}
	return channel.Result{}, &channel.SendError{Code: firstPerm.Code,
		Message: fmt.Sprintf("all %d push tokens were rejected (%s)", len(rs), firstPerm.Message)}
}

func pushChecks(m channel.Message) error {
	if m.Push == nil {
		return channel.Permanent("render_failed", "no push content")
	}
	if len(m.PushTokens) == 0 {
		return channel.Permanent("recipient_missing", "no push tokens")
	}
	return nil
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// ---- FCM HTTP v1

// FCMScope is the OAuth scope for sending.
const FCMScope = "https://www.googleapis.com/auth/firebase.messaging"

// FCM sends through Firebase Cloud Messaging HTTP v1 with an OAuth token
// from the tenant's service account (JWT bearer grant, hand-rolled so the
// token request goes through netguard like every other call).
type FCM struct {
	Client *http.Client
	Base   string // https://fcm.googleapis.com
	// TokenURL replaces the pinned Google token endpoint (tests only).
	TokenURL string
	Now      func() time.Time

	mu     sync.Mutex
	tokens map[string]oauthToken
}

type oauthToken struct {
	value  string
	expiry time.Time
}

// NewFCM returns an FCM sender over a guarded client.
func NewFCM(g *netguard.Guard) *FCM {
	return &FCM{Client: g.HTTPClient(15*time.Second, nil), Base: "https://fcm.googleapis.com", Now: time.Now, tokens: map[string]oauthToken{}}
}

func (f *FCM) token(ctx context.Context, sa credential.ServiceAccount, key *rsa.PrivateKey, raw string) (string, error) {
	sum := sha256.Sum256([]byte(raw)) // a rotated key gets a new token
	cacheKey := hex.EncodeToString(sum[:])
	now := f.Now()
	f.mu.Lock()
	if t, ok := f.tokens[cacheKey]; ok && now.Before(t.expiry) {
		f.mu.Unlock()
		return t.value, nil
	}
	f.mu.Unlock()

	header := b64url([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{"iss": sa.ClientEmail, "scope": FCMScope, "aud": credential.GoogleTokenURI,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	if err != nil {
		return "", channel.Permanent("credential_invalid", "the service account can't be used")
	}
	signing := header + "." + b64url(claims)
	h := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, h[:])
	if err != nil {
		return "", channel.Permanent("credential_invalid", "the service account key can't sign")
	}
	tokenURL := credential.GoogleTokenURI
	if f.TokenURL != "" {
		tokenURL = f.TokenURL
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {signing + "." + b64url(sig)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", channel.Permanent("credential_invalid", "bad token request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.Client.Do(req)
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
		return "", channel.Permanent("auth_failed", "Google refused the service account (revoked or disabled key?)")
	default:
		return "", httpStatus(resp.StatusCode, resp.Header, "auth_failed")
	}
	ttl := time.Duration(max(out.ExpiresIn, 60)) * time.Second
	f.mu.Lock()
	if len(f.tokens) > 1000 {
		f.tokens = map[string]oauthToken{}
	}
	f.tokens[cacheKey] = oauthToken{value: out.AccessToken, expiry: now.Add(ttl - min(5*time.Minute, ttl/2))}
	f.mu.Unlock()
	return out.AccessToken, nil
}

// Send implements channel.Sender.
func (f *FCM) Send(ctx context.Context, m channel.Message, c channel.Credential) (channel.Result, error) {
	if err := pushChecks(m); err != nil {
		return channel.Result{}, err
	}
	raw := cfgStr(c.Secret, "service_account_json")
	sa, key, err := credential.ParseServiceAccount(raw)
	project := cfgStr(c.Config, "project_id")
	if err != nil || project == "" || strings.ContainsAny(project, "/?#") {
		return channel.Result{}, channel.Permanent("credential_invalid", "the FCM credential is invalid; update it")
	}
	tok, err := f.token(ctx, sa, key, raw)
	if err != nil {
		return channel.Result{}, err
	}
	endpoint := f.Base + "/v1/projects/" + project + "/messages:send"
	results := make([]tokenResult, 0, len(m.PushTokens))
	for _, t := range m.PushTokens {
		r := tokenResult{masked: maskToken(t)}
		r.id, r.err = f.sendOne(ctx, endpoint, tok, t, m)
		results = append(results, r)
	}
	return aggregate(results)
}

func (f *FCM) sendOne(ctx context.Context, endpoint, bearer, token string, m channel.Message) (string, *channel.SendError) {
	msg := map[string]any{"token": token, "notification": map[string]string{"title": m.Push.Title, "body": m.Push.Body}}
	if len(m.Push.Data) > 0 {
		msg["data"] = m.Push.Data
	}
	body, err := json.Marshal(map[string]any{"message": msg})
	if err != nil {
		return "", channel.Permanent("render_failed", "the push is not encodable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", channel.Permanent("credential_invalid", "bad FCM request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := f.Client.Do(req)
	if err != nil {
		return "", netError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Name  string `json:"name"`
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, respLimit)).Decode(&out)
	netguard.Drain(resp.Body, respLimit)
	if resp.StatusCode == http.StatusOK {
		return out.Name, nil
	}
	code := out.Error.Status
	for _, d := range out.Error.Details {
		if d.ErrorCode != "" {
			code = d.ErrorCode
		}
	}
	switch code {
	case "UNREGISTERED", "NOT_FOUND", "SENDER_ID_MISMATCH":
		return "", channel.Permanent("token_invalid", "FCM: "+code)
	case "INVALID_ARGUMENT":
		return "", channel.Permanent("push_rejected", "FCM rejected the message (INVALID_ARGUMENT)")
	case "QUOTA_EXCEEDED":
		return "", &channel.SendError{Code: "rate_limited", Message: "FCM quota exceeded", Retryable: true, RetryAfter: retryAfter(resp.Header)}
	}
	return "", httpStatus(resp.StatusCode, resp.Header, "push_rejected")
}

// ---- APNs (token-based auth over HTTP/2)

var apnsTokenRE = regexp.MustCompile(`^[0-9A-Fa-f]{32,200}$`)

// APNs sends through Apple Push Notification service with an ES256
// provider token (refreshed every 50 minutes, within Apple's 20-60 minute
// window). The client negotiates HTTP/2, which APNs requires.
type APNs struct {
	Client *http.Client
	// Base replaces the APNs host (tests only); empty picks production or
	// sandbox from the credential.
	Base string
	Now  func() time.Time

	mu   sync.Mutex
	jwts map[string]providerToken
}

type providerToken struct {
	value  string
	issued time.Time
}

// NewAPNs returns an APNs sender over a guarded client.
func NewAPNs(g *netguard.Guard) *APNs {
	return &APNs{Client: g.HTTPClient(15*time.Second, nil), Now: time.Now, jwts: map[string]providerToken{}}
}

func (a *APNs) providerToken(teamID, keyID string, key *ecdsa.PrivateKey, raw string) (string, error) {
	sum := sha256.Sum256([]byte(teamID + "|" + keyID + "|" + raw))
	cacheKey := hex.EncodeToString(sum[:])
	now := a.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if t, ok := a.jwts[cacheKey]; ok && now.Sub(t.issued) < 50*time.Minute {
		return t.value, nil
	}
	header := b64url([]byte(`{"alg":"ES256","kid":"` + keyID + `"}`))
	claims := b64url([]byte(`{"iss":"` + teamID + `","iat":` + strconv.FormatInt(now.Unix(), 10) + `}`))
	signing := header + "." + claims
	h := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, key, h[:])
	if err != nil {
		return "", channel.Permanent("credential_invalid", "the APNs key can't sign")
	}
	sig := make([]byte, 64) // JOSE: r || s, 32 bytes each
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	tok := signing + "." + b64url(sig)
	if len(a.jwts) > 1000 {
		a.jwts = map[string]providerToken{}
	}
	a.jwts[cacheKey] = providerToken{value: tok, issued: now}
	return tok, nil
}

func (a *APNs) forget(teamID, keyID, raw string) {
	sum := sha256.Sum256([]byte(teamID + "|" + keyID + "|" + raw))
	a.mu.Lock()
	delete(a.jwts, hex.EncodeToString(sum[:]))
	a.mu.Unlock()
}

// Send implements channel.Sender.
func (a *APNs) Send(ctx context.Context, m channel.Message, c channel.Credential) (channel.Result, error) {
	if err := pushChecks(m); err != nil {
		return channel.Result{}, err
	}
	raw := cfgStr(c.Secret, "private_key")
	key, err := credential.ParseAPNsKey(raw)
	teamID, keyID, topic := cfgStr(c.Config, "team_id"), cfgStr(c.Config, "key_id"), cfgStr(c.Config, "bundle_id")
	if err != nil || teamID == "" || keyID == "" || topic == "" || strings.ContainsAny(teamID+keyID, `"\`) {
		return channel.Result{}, channel.Permanent("credential_invalid", "the APNs credential is invalid; update it")
	}
	base := a.Base
	if base == "" {
		base = "https://api.push.apple.com"
		if cfgStr(c.Config, "environment") == "sandbox" {
			base = "https://api.sandbox.push.apple.com"
		}
	}
	jwt, err := a.providerToken(teamID, keyID, key, raw)
	if err != nil {
		return channel.Result{}, err
	}
	aps := map[string]any{"alert": map[string]string{"title": m.Push.Title, "body": m.Push.Body}}
	payload := map[string]any{"aps": aps}
	for k, v := range m.Push.Data {
		payload[k] = v
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return channel.Result{}, channel.Permanent("render_failed", "the push is not encodable")
	}
	results := make([]tokenResult, 0, len(m.PushTokens))
	for _, t := range m.PushTokens {
		r := tokenResult{masked: maskToken(t)}
		if !apnsTokenRE.MatchString(t) {
			r.err = channel.Permanent("token_invalid", "not an APNs device token")
		} else {
			r.id, r.err = a.sendOne(ctx, base, jwt, topic, t, m, body)
			if r.err != nil && r.err.Code == "provider_token_expired" {
				a.forget(teamID, keyID, raw)
			}
		}
		results = append(results, r)
	}
	return aggregate(results)
}

func (a *APNs) sendOne(ctx context.Context, base, jwt, topic, token string, m channel.Message, body []byte) (string, *channel.SendError) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/3/device/"+token, bytes.NewReader(body))
	if err != nil {
		return "", channel.Permanent("credential_invalid", "bad APNs request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "bearer "+jwt)
	req.Header.Set("apns-topic", topic)
	req.Header.Set("apns-push-type", "alert")
	req.Header.Set("apns-priority", "10")
	req.Header.Set("apns-id", m.NotificationID.String())
	resp, err := a.Client.Do(req)
	if err != nil {
		return "", netError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, respLimit)).Decode(&out)
	netguard.Drain(resp.Body, respLimit)
	if resp.StatusCode == http.StatusOK {
		return resp.Header.Get("apns-id"), nil
	}
	switch out.Reason {
	case "BadDeviceToken", "Unregistered", "DeviceTokenNotForTopic", "ExpiredToken":
		return "", channel.Permanent("token_invalid", "APNs: "+out.Reason)
	case "InvalidProviderToken", "MissingProviderToken", "BadCertificate", "BadCertificateEnvironment":
		return "", channel.Permanent("auth_failed", "APNs: "+out.Reason)
	case "ExpiredProviderToken":
		return "", channel.Retryable("provider_token_expired", "APNs: the provider token expired")
	case "TopicDisallowed", "BadTopic", "PayloadTooLarge", "BadMessageId":
		return "", channel.Permanent("push_rejected", "APNs: "+out.Reason)
	}
	return "", httpStatus(resp.StatusCode, resp.Header, "push_rejected")
}
