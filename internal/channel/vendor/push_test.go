package vendor_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/channel"
	"github.com/ticatwolves/notifex/internal/channel/vendor"
	"github.com/ticatwolves/notifex/internal/credential"
	"github.com/ticatwolves/notifex/internal/workflow/render"
)

func pushMsg(tokens ...string) channel.Message {
	return channel.Message{NotificationID: uuid.Must(uuid.NewV7()), TenantID: uuid.Must(uuid.NewV7()), Channel: "push",
		Push: &render.PushOutput{Title: "Order A1", Body: "Shipped", Data: map[string]string{"order": "A1"}}, PushTokens: tokens}
}

func pemPKCS8(t *testing.T, k any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(k)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func jwtParts(t *testing.T, tok string) (header, claims map[string]any, signing string, sig []byte) {
	t.Helper()
	p := strings.Split(tok, ".")
	require.Len(t, p, 3)
	hb, err := base64.RawURLEncoding.DecodeString(p[0])
	require.NoError(t, err)
	cb, err := base64.RawURLEncoding.DecodeString(p[1])
	require.NoError(t, err)
	sig, err = base64.RawURLEncoding.DecodeString(p[2])
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(hb, &header))
	require.NoError(t, json.Unmarshal(cb, &claims))
	return header, claims, p[0] + "." + p[1], sig
}

// ---- FCM

type fcmFake struct {
	mu          sync.Mutex
	tokenCalls  int
	assertions  []string
	sends       []map[string]any
	auth        []string
	tokenStatus int
	perToken    map[string]func(w http.ResponseWriter)
}

func (f *fcmFake) server(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/token" {
			f.tokenCalls++
			form, _ := url.ParseQuery(string(b))
			f.assertions = append(f.assertions, form.Get("assertion"))
			if f.tokenStatus != 0 {
				w.WriteHeader(f.tokenStatus)
				_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"ya29.test-token","expires_in":3600,"token_type":"Bearer"}`)
			return
		}
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		f.sends = append(f.sends, m)
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		tok, _ := m["message"].(map[string]any)["token"].(string)
		if h, ok := f.perToken[tok]; ok {
			h(w)
			return
		}
		_, _ = io.WriteString(w, `{"name":"projects/acme-app/messages/0:`+tok+`"}`)
	}))
	t.Cleanup(s.Close)
	return s
}

func fcmError(status int, code, errorCode string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":{"status":"`+code+`","details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"`+errorCode+`"}]}}`)
	}
}

func serviceAccount(t *testing.T) (string, *rsa.PrivateKey) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	sa, _ := json.Marshal(map[string]string{"type": "service_account", "project_id": "acme-app", "client_email": "notifex@acme-app.iam.gserviceaccount.com",
		"private_key": pemPKCS8(t, k), "token_uri": credential.GoogleTokenURI})
	return string(sa), k
}

func TestFCM(t *testing.T) {
	t.Parallel()
	f := &fcmFake{perToken: map[string]func(http.ResponseWriter){
		"dead-token": fcmError(404, "NOT_FOUND", "UNREGISTERED"),
	}}
	srv := f.server(t)
	sa, key := serviceAccount(t)
	fc := vendor.NewFCM(loopback)
	fc.Base, fc.TokenURL = srv.URL, srv.URL+"/token"
	cred := channel.Credential{Mode: "byo", Provider: "fcm", Config: map[string]any{"project_id": "acme-app"}, Secret: map[string]any{"service_account_json": sa}}

	res, err := fc.Send(context.Background(), pushMsg("tok-1", "dead-token", "tok-2"), cred)
	require.NoError(t, err, "sent when any token is accepted")
	assert.False(t, res.Delivered, "push stops at sent: there is no device receipt")
	assert.Equal(t, 3, res.Detail["tokens"])
	assert.Equal(t, 2, res.Detail["accepted"])
	failed := res.Detail["failed"].([]map[string]any)
	require.Len(t, failed, 1)
	assert.Equal(t, "token_invalid", failed[0]["code"])
	assert.Equal(t, "***oken", failed[0]["token"], "tokens are masked in the detail")

	f.mu.Lock()
	require.Len(t, f.sends, 3)
	msg := f.sends[0]["message"].(map[string]any)
	assert.Equal(t, "tok-1", msg["token"])
	assert.Equal(t, map[string]any{"title": "Order A1", "body": "Shipped"}, msg["notification"])
	assert.Equal(t, map[string]any{"order": "A1"}, msg["data"])
	assert.Equal(t, "Bearer ya29.test-token", f.auth[0])
	// The JWT assertion is signed by the service account, for the FCM scope.
	require.Len(t, f.assertions, 1)
	h, claims, signing, sig := jwtParts(t, f.assertions[0])
	assert.Equal(t, "RS256", h["alg"])
	assert.Equal(t, "notifex@acme-app.iam.gserviceaccount.com", claims["iss"])
	assert.Equal(t, vendor.FCMScope, claims["scope"])
	assert.Equal(t, credential.GoogleTokenURI, claims["aud"])
	sum := sha256.Sum256([]byte(signing))
	assert.NoError(t, rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig))
	f.mu.Unlock()

	// The OAuth token is reused across sends.
	_, err = fc.Send(context.Background(), pushMsg("tok-3"), cred)
	require.NoError(t, err)
	f.mu.Lock()
	assert.Equal(t, 1, f.tokenCalls)
	f.mu.Unlock()
}

func TestFCMFailures(t *testing.T) {
	t.Parallel()
	sa, _ := serviceAccount(t)
	cred := channel.Credential{Config: map[string]any{"project_id": "acme-app"}, Secret: map[string]any{"service_account_json": sa}}
	for name, c := range map[string]struct {
		perToken    map[string]func(http.ResponseWriter)
		tokenStatus int
		code        string
		retryable   bool
	}{
		"all unregistered":          {map[string]func(http.ResponseWriter){"a": fcmError(404, "NOT_FOUND", "UNREGISTERED"), "b": fcmError(400, "INVALID_ARGUMENT", "SENDER_ID_MISMATCH")}, 0, "token_invalid", false},
		"all unavailable":           {map[string]func(http.ResponseWriter){"a": fcmError(503, "UNAVAILABLE", ""), "b": fcmError(503, "UNAVAILABLE", "")}, 0, "vendor_unavailable", true},
		"quota":                     {map[string]func(http.ResponseWriter){"a": fcmError(429, "RESOURCE_EXHAUSTED", "QUOTA_EXCEEDED"), "b": fcmError(429, "RESOURCE_EXHAUSTED", "QUOTA_EXCEEDED")}, 0, "rate_limited", true},
		"one dead, one down: retry": {map[string]func(http.ResponseWriter){"a": fcmError(404, "NOT_FOUND", "UNREGISTERED"), "b": fcmError(503, "UNAVAILABLE", "")}, 0, "vendor_unavailable", true},
		"revoked key":               {nil, http.StatusBadRequest, "auth_failed", false},
	} {
		f := &fcmFake{perToken: c.perToken, tokenStatus: c.tokenStatus}
		srv := f.server(t)
		fc := vendor.NewFCM(loopback)
		fc.Base, fc.TokenURL = srv.URL, srv.URL+"/token"
		_, err := fc.Send(context.Background(), pushMsg("a", "b"), cred)
		se := classify(t, err)
		assert.Equal(t, c.code, se.Code, name)
		assert.Equal(t, c.retryable, se.Retryable, name)
	}

	// A service account pointing at another token host is never used.
	var sam map[string]string
	require.NoError(t, json.Unmarshal([]byte(sa), &sam))
	sam["token_uri"] = "https://evil.test/token"
	evil, _ := json.Marshal(sam)
	_, err := vendor.NewFCM(loopback).Send(context.Background(), pushMsg("a"), channel.Credential{Config: map[string]any{"project_id": "acme-app"},
		Secret: map[string]any{"service_account_json": string(evil)}})
	assert.Equal(t, "credential_invalid", classify(t, err).Code)
	_, err = vendor.NewFCM(loopback).Send(context.Background(), pushMsg(), cred)
	assert.Equal(t, "recipient_missing", classify(t, err).Code)
}

// ---- APNs

type apnsFake struct {
	mu       sync.Mutex
	reqs     []*http.Request
	bodies   [][]byte
	protos   []int
	perToken map[string]func(w http.ResponseWriter)
}

func (f *apnsFake) server(t *testing.T) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, r)
		f.bodies = append(f.bodies, b)
		f.protos = append(f.protos, r.ProtoMajor)
		h := f.perToken[strings.TrimPrefix(r.URL.Path, "/3/device/")]
		f.mu.Unlock()
		if h != nil {
			h(w)
			return
		}
		w.Header().Set("apns-id", r.Header.Get("apns-id"))
		w.WriteHeader(http.StatusOK)
	}))
	s.EnableHTTP2 = true
	s.StartTLS()
	t.Cleanup(s.Close)
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	return s, pool
}

func apnsReason(status int, reason string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"reason":"`+reason+`"}`)
	}
}

func apnsCred(t *testing.T) (channel.Credential, *ecdsa.PrivateKey) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	return channel.Credential{Mode: "byo", Provider: "apns",
		Config: map[string]any{"team_id": "TEAM123456", "key_id": "KEY1234567", "bundle_id": "com.acme.app", "environment": "sandbox"},
		Secret: map[string]any{"private_key": pemPKCS8(t, k)}}, k
}

var tokA, tokB = strings.Repeat("a1", 32), strings.Repeat("b2", 32)

func TestAPNs(t *testing.T) {
	t.Parallel()
	f := &apnsFake{}
	srv, pool := f.server(t)
	cred, key := apnsCred(t)
	ap := vendor.NewAPNs(loopback)
	ap.Client = loopback.HTTPClient(10*time.Second, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool})
	ap.Base = srv.URL
	m := pushMsg(tokA, tokB)
	res, err := ap.Send(context.Background(), m, cred)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Detail["accepted"])
	assert.Equal(t, m.NotificationID.String()+" (+1)", res.VendorMessageID)

	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.reqs, 2)
	assert.Equal(t, []int{2, 2}, f.protos, "APNs requires HTTP/2")
	r := f.reqs[0]
	assert.Equal(t, "/3/device/"+tokA, r.URL.Path)
	assert.Equal(t, "com.acme.app", r.Header.Get("apns-topic"))
	assert.Equal(t, "alert", r.Header.Get("apns-push-type"))
	assert.Equal(t, m.NotificationID.String(), r.Header.Get("apns-id"))
	var payload map[string]any
	require.NoError(t, json.Unmarshal(f.bodies[0], &payload))
	assert.Equal(t, map[string]any{"alert": map[string]any{"title": "Order A1", "body": "Shipped"}}, payload["aps"])
	assert.Equal(t, "A1", payload["order"], "data sits beside aps")

	// The provider token is an ES256 JWT from the tenant's key, with key and team ids.
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "bearer ")
	h, claims, signing, sig := jwtParts(t, auth)
	assert.Equal(t, "ES256", h["alg"])
	assert.Equal(t, "KEY1234567", h["kid"])
	assert.Equal(t, "TEAM123456", claims["iss"])
	require.Len(t, sig, 64, "JOSE signature: r || s")
	sum := sha256.Sum256([]byte(signing))
	assert.True(t, ecdsa.Verify(&key.PublicKey, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])))
	assert.Equal(t, auth, strings.TrimPrefix(f.reqs[1].Header.Get("Authorization"), "bearer "), "the token is reused")
}

func TestAPNsFailures(t *testing.T) {
	t.Parallel()
	cred, _ := apnsCred(t)
	for name, c := range map[string]struct {
		perToken  map[string]func(http.ResponseWriter)
		tokens    []string
		code      string
		retryable bool
	}{
		"unregistered and bad token": {map[string]func(http.ResponseWriter){tokA: apnsReason(410, "Unregistered"), tokB: apnsReason(400, "BadDeviceToken")}, []string{tokA, tokB}, "token_invalid", false},
		"not a device token":         {nil, []string{"../../admin"}, "token_invalid", false},
		"bad provider token":         {map[string]func(http.ResponseWriter){tokA: apnsReason(403, "InvalidProviderToken")}, []string{tokA}, "auth_failed", false},
		"expired provider token":     {map[string]func(http.ResponseWriter){tokA: apnsReason(403, "ExpiredProviderToken")}, []string{tokA}, "provider_token_expired", true},
		"throttled":                  {map[string]func(http.ResponseWriter){tokA: apnsReason(429, "TooManyRequests")}, []string{tokA}, "rate_limited", true},
		"wrong topic":                {map[string]func(http.ResponseWriter){tokA: apnsReason(400, "TopicDisallowed")}, []string{tokA}, "push_rejected", false},
	} {
		f := &apnsFake{perToken: c.perToken}
		srv, pool := f.server(t)
		ap := vendor.NewAPNs(loopback)
		ap.Client = loopback.HTTPClient(10*time.Second, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool})
		ap.Base = srv.URL
		_, err := ap.Send(context.Background(), pushMsg(c.tokens...), cred)
		se := classify(t, err)
		assert.Equal(t, c.code, se.Code, name)
		assert.Equal(t, c.retryable, se.Retryable, name)
		f.mu.Lock()
		for _, r := range f.reqs {
			assert.True(t, strings.HasPrefix(r.URL.Path, "/3/device/"), "%s: no path traversal", name)
		}
		f.mu.Unlock()
	}

	// An expired provider token is dropped: the next send signs a new one.
	f := &apnsFake{perToken: map[string]func(http.ResponseWriter){tokA: apnsReason(403, "ExpiredProviderToken")}}
	srv, pool := f.server(t)
	now := time.Now()
	ap := vendor.NewAPNs(loopback)
	ap.Client = loopback.HTTPClient(10*time.Second, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool})
	ap.Base = srv.URL
	ap.Now = func() time.Time { return now }
	_, _ = ap.Send(context.Background(), pushMsg(tokA), cred)
	now = now.Add(time.Second)
	_, _ = ap.Send(context.Background(), pushMsg(tokA), cred)
	f.mu.Lock()
	require.Len(t, f.reqs, 2)
	assert.NotEqual(t, f.reqs[0].Header.Get("Authorization"), f.reqs[1].Header.Get("Authorization"))
	f.mu.Unlock()
}
