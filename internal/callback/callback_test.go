package callback_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ticatwolves/notifex/internal/callback"
	"github.com/ticatwolves/notifex/internal/credential"
	nfxcrypto "github.com/ticatwolves/notifex/internal/crypto"
	"github.com/ticatwolves/notifex/internal/ids"
	"github.com/ticatwolves/notifex/internal/mail"
	"github.com/ticatwolves/notifex/internal/receipt"
	"github.com/ticatwolves/notifex/internal/store"
	"github.com/ticatwolves/notifex/internal/store/entstore"
	"github.com/ticatwolves/notifex/internal/store/storetest"
	"github.com/ticatwolves/notifex/internal/tenant"
)

const publicURL = "https://api.notifex.test"

var (
	quiet   = slog.New(slog.NewTextHandler(io.Discard, nil))
	sgKey   = "SG." + strings.Repeat("a", 16) + "." + strings.Repeat("b", 20) + "K1K1"
	twToken = strings.Repeat("ab", 16)
	twSID   = "AC" + strings.Repeat("cd", 16)
)

type env struct {
	st    *entstore.Store
	db    *sql.DB
	creds *credential.Service
	ten   *tenant.Service
	svc   *callback.Service
}

func newEnv(t *testing.T) env {
	t.Helper()
	mk := make([]byte, 32)
	_, _ = rand.Read(mk)
	kp, err := nfxcrypto.NewLocal(mk)
	require.NoError(t, err)
	db := storetest.DB(t)
	st := entstore.New(storetest.Pools(t))
	c := nfxcrypto.NewCipher(kp, st.Tenants(), nfxcrypto.CipherOptions{})
	cs := credential.NewService(st, c)
	ts := tenant.NewService(st, kp, &mail.Recorder{}, quiet, "https://console.test", tenant.DefaultPolicy)
	svc := callback.New(st, cs, receipt.New(st, quiet, nil), publicURL, quiet, nil)
	return env{st: st, db: db, creds: cs, ten: ts, svc: svc}
}

func (e env) actor(t *testing.T) tenant.Actor {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	u, err := e.st.Users().Create(ctx, store.NewUser{Email: "u" + strings.ReplaceAll(uuid.NewString()[:12], "-", "") + "@example.com", EmailVerifiedAt: &now})
	require.NoError(t, err)
	user := tenant.User{ID: u.ID, Email: u.Email, EmailVerified: true, ReauthenticatedAt: now}
	ten, err := e.ten.Create(ctx, user, "Acme", "t-"+strings.ReplaceAll(uuid.NewString()[:10], "-", ""))
	require.NoError(t, err)
	a, _, err := e.ten.Access(ctx, user, ten.ID)
	require.NoError(t, err)
	return a
}

func (e env) cred(t *testing.T, a tenant.Actor, in credential.CreateInput) uuid.UUID {
	t.Helper()
	c, _, err := e.creds.Create(context.Background(), a, in)
	require.NoError(t, err)
	return c.ID
}

func (e env) notif(t *testing.T, tid store.TenantID, channel, status string) store.Notification {
	t.Helper()
	ctx := context.Background()
	hash := sha256.Sum256([]byte(uuid.NewString()))
	require.NoError(t, e.st.Snapshots().Put(ctx, tid, hash[:], map[string]any{"workflow": "k"}, time.Now()))
	r, err := e.st.Runs().Create(ctx, tid, store.Run{ID: uuid.Must(uuid.NewV7()), ApplicationID: uuid.Must(uuid.NewV7()),
		EnvironmentID: uuid.Must(uuid.NewV7()), WorkflowID: uuid.Must(uuid.NewV7()), WorkflowKey: "k", SnapshotHash: hash[:],
		Payload: []byte("ct"), Source: "rest", ActorType: "api_key", ActorID: "k"})
	require.NoError(t, err)
	n := store.Notification{ID: uuid.Must(uuid.NewV7()), RunID: r.ID, ApplicationID: r.ApplicationID, EnvironmentID: r.EnvironmentID,
		ActionID: uuid.Must(uuid.NewV7()), Channel: channel, Status: status, Recipient: []byte("enc"), RecipientMasked: "a***@b***.test",
		CredentialMode: "byo", Provider: "x", BillingBasis: "delivered"}
	require.NoError(t, e.st.Notifications().CreateBatch(ctx, tid, []store.Notification{n}))
	return n
}

func (e env) status(t *testing.T, tid store.TenantID, id uuid.UUID) string {
	t.Helper()
	n, err := e.st.Notifications().Get(context.Background(), tid, id)
	require.NoError(t, err)
	return n.Status
}

func (e env) usage(t *testing.T, id uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, e.db.QueryRowContext(context.Background(), `SELECT count(*) FROM usage_records WHERE notification_id = $1`, id).Scan(&n))
	return n
}

// ---- SendGrid

type sgSigner struct {
	key *ecdsa.PrivateKey
	pub string
}

func newSGSigner(t *testing.T) sgSigner {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	require.NoError(t, err)
	return sgSigner{key: k, pub: base64.StdEncoding.EncodeToString(der)}
}

func (s sgSigner) sign(t *testing.T, ts string, body []byte) string {
	t.Helper()
	h := sha256.Sum256(append([]byte(ts), body...))
	sig, err := ecdsa.SignASN1(rand.Reader, s.key, h[:])
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(sig)
}

func sgRequest(t *testing.T, s sgSigner, credID uuid.UUID, body []byte, at time.Time) callback.Request {
	t.Helper()
	ts := strconv.FormatInt(at.Unix(), 10)
	h := http.Header{}
	h.Set("X-Twilio-Email-Event-Webhook-Signature", s.sign(t, ts, body))
	h.Set("X-Twilio-Email-Event-Webhook-Timestamp", ts)
	return callback.Request{Provider: "sendgrid", CredentialID: credID, RequestURI: "/v1/callbacks/sendgrid/" + ids.Format(ids.Credential, credID), Header: h, Body: body}
}

func TestSendGridCallbacks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	a, other := e.actor(t), e.actor(t)
	s := newSGSigner(t)
	credID := e.cred(t, a, credential.CreateInput{Channel: "email", Provider: "sendgrid", Name: "SG",
		Config: map[string]any{"from_email": "ops@acme.test", "event_webhook_public_key": s.pub}, Secret: map[string]any{"api_key": sgKey}})
	delivered, bounced := e.notif(t, a.TenantID, "email", store.NotifSent), e.notif(t, a.TenantID, "email", store.NotifSent)
	foreign := e.notif(t, other.TenantID, "email", store.NotifSent)
	body, _ := json.Marshal([]map[string]any{
		{"event": "processed", "sg_event_id": "e0-" + uuid.NewString(), "notification_id": delivered.ID.String(), "timestamp": time.Now().Unix()},
		{"event": "delivered", "sg_event_id": "e1-" + uuid.NewString(), "notification_id": delivered.ID.String(), "timestamp": time.Now().Unix()},
		{"event": "bounce", "type": "bounce", "sg_event_id": "e2-" + uuid.NewString(), "notification_id": bounced.ID.String(), "timestamp": time.Now().Unix(), "reason": "550 user@example.com unknown"},
		{"event": "click", "sg_event_id": "e3-" + uuid.NewString(), "notification_id": delivered.ID.String(), "timestamp": time.Now().Unix()},
		{"event": "delivered", "sg_event_id": "e4-" + uuid.NewString(), "notification_id": foreign.ID.String(), "timestamp": time.Now().Unix()},
		{"event": "delivered", "sg_event_id": "e5-" + uuid.NewString(), "timestamp": time.Now().Unix()}, // not ours
	})
	req := sgRequest(t, s, credID, body, time.Now())
	require.NoError(t, e.svc.Handle(ctx, req))
	assert.Equal(t, store.NotifDelivered, e.status(t, a.TenantID, delivered.ID))
	assert.Equal(t, 1, e.usage(t, delivered.ID), "BYO email bills on delivery")
	assert.Equal(t, store.NotifFailed, e.status(t, a.TenantID, bounced.ID))
	assert.Equal(t, store.NotifSent, e.status(t, other.TenantID, foreign.ID), "a credential can't report on another tenant's notification")

	// SendGrid retries the whole batch: nothing is applied twice.
	require.NoError(t, e.svc.Handle(ctx, req))
	assert.Equal(t, 1, e.usage(t, delivered.ID))

	bad := func(name string, r callback.Request, want error) {
		t.Helper()
		assert.ErrorIs(t, e.svc.Handle(ctx, r), want, name)
	}
	tampered := req
	tampered.Body = []byte(strings.Replace(string(body), "bounce", "delivered", 1))
	bad("tampered body", tampered, callback.ErrUnauthorized)
	bad("stale timestamp", sgRequest(t, s, credID, body, time.Now().Add(-10*time.Minute)), callback.ErrUnauthorized)
	bad("future timestamp", sgRequest(t, s, credID, body, time.Now().Add(10*time.Minute)), callback.ErrUnauthorized)
	bad("another key", sgRequest(t, newSGSigner(t), credID, body, time.Now()), callback.ErrUnauthorized)
	noSig := req
	noSig.Header = http.Header{}
	bad("no signature", noSig, callback.ErrUnauthorized)
	wrongPath := req
	wrongPath.Provider = "twilio"
	bad("provider doesn't match the credential", wrongPath, callback.ErrNotFound)
	unknown := req
	unknown.CredentialID = uuid.Must(uuid.NewV7())
	bad("unknown credential", unknown, callback.ErrNotFound)

	// Without a verification key, receipts are refused.
	noKey := e.cred(t, other, credential.CreateInput{Channel: "email", Provider: "sendgrid", Name: "SG",
		Config: map[string]any{"from_email": "ops@acme.test"}, Secret: map[string]any{"api_key": sgKey}})
	bad("no verification key configured", sgRequest(t, s, noKey, body, time.Now()), callback.ErrNotFound)

	// A disabled credential stops receiving.
	off := false
	_, err := e.creds.Update(ctx, a, credID, credential.Patch{Enabled: &off})
	require.NoError(t, err)
	bad("disabled credential", sgRequest(t, s, credID, body, time.Now()), callback.ErrNotFound)
}

// ---- Twilio

func twRequest(credID, nid uuid.UUID, form url.Values, token, signedBase string) callback.Request {
	uri := "/v1/callbacks/twilio/" + ids.Format(ids.Credential, credID) + "?n=" + nid.String()
	h := http.Header{}
	h.Set("X-Twilio-Signature", callback.SignTwilio(token, signedBase+uri, form))
	return callback.Request{Provider: "twilio", CredentialID: credID, RequestURI: uri, Header: h, Body: []byte(form.Encode())}
}

func TestTwilioCallbacks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	a := e.actor(t)
	credID := e.cred(t, a, credential.CreateInput{Channel: "sms", Provider: "twilio", Name: "TW",
		Config: map[string]any{"account_sid": twSID, "from": "+14155550100"}, Secret: map[string]any{"auth_token": twToken}})
	n := e.notif(t, a.TenantID, "sms", store.NotifSent)
	form := url.Values{"MessageSid": {"SM" + strings.Repeat("ef", 16)}, "MessageStatus": {"delivered"}, "AccountSid": {twSID}, "To": {"+919876543210"}}

	require.NoError(t, e.svc.Handle(ctx, twRequest(credID, n.ID, form, twToken, publicURL)))
	assert.Equal(t, store.NotifDelivered, e.status(t, a.TenantID, n.ID))
	assert.Equal(t, 1, e.usage(t, n.ID), "BYO SMS bills on delivery")

	n2 := e.notif(t, a.TenantID, "sms", store.NotifSent)
	failed := url.Values{"MessageSid": {"SM" + strings.Repeat("12", 16)}, "MessageStatus": {"undelivered"}, "ErrorCode": {"30003"}}
	require.NoError(t, e.svc.Handle(ctx, twRequest(credID, n2.ID, failed, twToken, publicURL)))
	assert.Equal(t, store.NotifFailed, e.status(t, a.TenantID, n2.ID))

	n3 := e.notif(t, a.TenantID, "sms", store.NotifSent)
	for name, r := range map[string]callback.Request{
		"wrong token":                       twRequest(credID, n3.ID, form, strings.Repeat("00", 16), publicURL),
		"signed for another host (spoofed)": twRequest(credID, n3.ID, form, "https://evil.test", "https://evil.test"),
	} {
		assert.ErrorIs(t, e.svc.Handle(ctx, r), callback.ErrUnauthorized, name)
	}
	// Changing the notification in the URL breaks the signature.
	r := twRequest(credID, n3.ID, form, twToken, publicURL)
	r.RequestURI = strings.Replace(r.RequestURI, n3.ID.String(), n2.ID.String(), 1)
	assert.ErrorIs(t, e.svc.Handle(ctx, r), callback.ErrUnauthorized, "notification id is covered by the signature")
	// So does changing a parameter.
	r = twRequest(credID, n3.ID, form, twToken, publicURL)
	r.Body = []byte(strings.Replace(string(r.Body), "delivered", "failed", 1))
	assert.ErrorIs(t, e.svc.Handle(ctx, r), callback.ErrUnauthorized)
	assert.Equal(t, store.NotifSent, e.status(t, a.TenantID, n3.ID))
}

// ---- BYO SES over SNS

type snsSigner struct {
	key  *rsa.PrivateKey
	cert *x509.Certificate
}

func newSNSSigner(t *testing.T) snsSigner {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "sns.amazonaws.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	require.NoError(t, err)
	c, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return snsSigner{key: k, cert: c}
}

const certURL = "https://sns.eu-west-1.amazonaws.com/SimpleNotificationService-abc.pem"

func (s snsSigner) message(t *testing.T, m map[string]string) []byte {
	t.Helper()
	keys := []string{"Message", "MessageId"}
	if m["Type"] == "Notification" {
		if m["Subject"] != "" {
			keys = append(keys, "Subject")
		}
		keys = append(keys, "Timestamp", "TopicArn", "Type")
	} else {
		keys = append(keys, "SubscribeURL", "Timestamp", "Token", "TopicArn", "Type")
	}
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "\n" + m[k] + "\n")
	}
	h := sha256.Sum256([]byte(b.String()))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, h[:])
	require.NoError(t, err)
	if _, ok := m["SignatureVersion"]; !ok {
		m["SignatureVersion"] = "2"
	}
	if _, ok := m["SigningCertURL"]; !ok {
		m["SigningCertURL"] = certURL
	}
	m["Signature"] = base64.StdEncoding.EncodeToString(sig)
	out, _ := json.Marshal(m)
	return out
}

func sesDelivery(tid store.TenantID, nid uuid.UUID) string {
	return fmt.Sprintf(`{"eventType":"Delivery","mail":{"messageId":"m-%s","timestamp":"2026-11-28T10:00:00Z","tags":{"notification_id":[%q],"tenant_id":[%q]}},"delivery":{"timestamp":"2026-11-28T10:00:01Z"}}`,
		nid, nid, tid)
}

func TestSESOverSNSCallbacks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	a, other := e.actor(t), e.actor(t)
	signer := newSNSSigner(t)
	var mu sync.Mutex
	var fetched, confirmed []string
	e.svc.CertSource = func(_ context.Context, u string) (*x509.Certificate, error) {
		mu.Lock()
		defer mu.Unlock()
		fetched = append(fetched, u)
		return signer.cert, nil
	}
	e.svc.Confirm = func(_ context.Context, u string) error {
		mu.Lock()
		defer mu.Unlock()
		confirmed = append(confirmed, u)
		return nil
	}
	topic := "arn:aws:sns:eu-west-1:123456789012:notifex-events"
	credID := e.cred(t, a, credential.CreateInput{Channel: "email", Provider: "ses", Name: "SES",
		Config: map[string]any{"role_arn": "arn:aws:iam::123456789012:role/notifex", "region": "eu-west-1", "from_email": "o@acme.test", "events_topic_arn": topic}})
	n := e.notif(t, a.TenantID, "email", store.NotifSent)
	now := time.Now().UTC().Format(time.RFC3339)
	req := func(body []byte) callback.Request {
		return callback.Request{Provider: "ses", CredentialID: credID, RequestURI: "/v1/callbacks/ses/" + ids.Format(ids.Credential, credID), Header: http.Header{}, Body: body}
	}
	note := func(msg string, mut func(map[string]string)) []byte {
		m := map[string]string{"Type": "Notification", "MessageId": uuid.NewString(), "TopicArn": topic, "Message": msg, "Timestamp": now}
		if mut != nil {
			mut(m)
		}
		return signer.message(t, m)
	}

	// Subscription confirmation for the configured topic.
	sub := signer.message(t, map[string]string{"Type": "SubscriptionConfirmation", "MessageId": uuid.NewString(), "Token": "tok",
		"TopicArn": topic, "Message": "confirm", "SubscribeURL": "https://sns.eu-west-1.amazonaws.com/?Action=ConfirmSubscription&Token=tok", "Timestamp": now})
	require.NoError(t, e.svc.Handle(ctx, req(sub)))
	assert.Equal(t, []string{"https://sns.eu-west-1.amazonaws.com/?Action=ConfirmSubscription&Token=tok"}, confirmed)

	require.NoError(t, e.svc.Handle(ctx, req(note(sesDelivery(a.TenantID, n.ID), nil))))
	assert.Equal(t, store.NotifDelivered, e.status(t, a.TenantID, n.ID))
	assert.Equal(t, 1, e.usage(t, n.ID))

	// Tags naming another tenant's notification: accepted (signed) but never applied.
	foreign := e.notif(t, other.TenantID, "email", store.NotifSent)
	require.NoError(t, e.svc.Handle(ctx, req(note(sesDelivery(other.TenantID, foreign.ID), nil))))
	assert.Equal(t, store.NotifSent, e.status(t, other.TenantID, foreign.ID))

	// Tags whose tenant doesn't match the credential, even naming this
	// tenant's own notification: the dispatcher never sends that, so refuse it.
	mixed := e.notif(t, a.TenantID, "email", store.NotifSent)
	require.NoError(t, e.svc.Handle(ctx, req(note(sesDelivery(other.TenantID, mixed.ID), nil))))
	assert.Equal(t, store.NotifSent, e.status(t, a.TenantID, mixed.ID), "tag tenant must match the credential's tenant")

	n2 := e.notif(t, a.TenantID, "email", store.NotifSent)
	for name, body := range map[string][]byte{
		"another topic":       note(sesDelivery(a.TenantID, n2.ID), func(m map[string]string) { m["TopicArn"] = "arn:aws:sns:eu-west-1:999999999999:evil" }),
		"signature version 1": note(sesDelivery(a.TenantID, n2.ID), func(m map[string]string) { m["SignatureVersion"] = "1" }),
		"cert off SNS":        note(sesDelivery(a.TenantID, n2.ID), func(m map[string]string) { m["SigningCertURL"] = "https://evil.test/cert.pem" }),
		"cert over http":      note(sesDelivery(a.TenantID, n2.ID), func(m map[string]string) { m["SigningCertURL"] = "http://sns.eu-west-1.amazonaws.com/c.pem" }),
		"cert host lookalike": note(sesDelivery(a.TenantID, n2.ID), func(m map[string]string) { m["SigningCertURL"] = "https://sns.eu-west-1.amazonaws.com.evil.test/c.pem" }),
		"stale":               note(sesDelivery(a.TenantID, n2.ID), func(m map[string]string) { m["Timestamp"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339) }),
		"signed by someone else": func() []byte {
			m := map[string]string{"Type": "Notification", "MessageId": uuid.NewString(), "TopicArn": topic, "Message": sesDelivery(a.TenantID, n2.ID), "Timestamp": now}
			return newSNSSigner(t).message(t, m)
		}(),
		"subscribe URL off SNS": signer.message(t, map[string]string{"Type": "SubscriptionConfirmation", "MessageId": uuid.NewString(), "Token": "tok",
			"TopicArn": topic, "Message": "confirm", "SubscribeURL": "https://169.254.169.254/latest/meta-data", "Timestamp": now}),
	} {
		assert.ErrorIs(t, e.svc.Handle(ctx, req(body)), callback.ErrUnauthorized, name)
	}
	// A tampered message after signing.
	var m map[string]string
	require.NoError(t, json.Unmarshal(note(sesDelivery(a.TenantID, n2.ID), nil), &m))
	m["Message"] = strings.Replace(m["Message"], "Delivery", "Bounce", 1)
	tampered, _ := json.Marshal(m)
	assert.ErrorIs(t, e.svc.Handle(ctx, req(tampered)), callback.ErrUnauthorized)

	assert.Equal(t, store.NotifSent, e.status(t, a.TenantID, n2.ID))
	assert.Len(t, confirmed, 1, "only the configured topic's subscription was confirmed")
	for _, u := range fetched {
		assert.Equal(t, certURL, u, "certificates are only fetched from SNS")
	}
}

func TestSignTwilioKnownVector(t *testing.T) {
	t.Parallel()
	// Twilio's documented example (security docs): token 12345, this URL and params.
	form := url.Values{"CallSid": {"CA1234567890ABCDE"}, "Caller": {"+12349013030"}, "Digits": {"1234"}, "From": {"+12349013030"}, "To": {"+18005551212"}}
	assert.Equal(t, "0/KCTR6DLpKmkAf8muzZqo1nDgQ=", callback.SignTwilio("12345", "https://mycompany.com/myapp.php?foo=1&bar=2", form))
}

// ---- WhatsApp

// A fake 32-hex Meta app secret, built at run time (no key-shaped literals in tests).
var waAppSecret = strings.Repeat("ab", 16)

func waHook(phoneID string, statuses ...map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"object": "whatsapp_business_account", "entry": []any{map[string]any{
		"id": "102290129340398", "changes": []any{map[string]any{"field": "messages", "value": map[string]any{
			"messaging_product": "whatsapp", "metadata": map[string]any{"display_phone_number": "15550783881", "phone_number_id": phoneID},
			"statuses": statuses,
		}}},
	}}})
	return b
}

func waStatus(id, status string, nid uuid.UUID, extra map[string]any) map[string]any {
	m := map[string]any{"id": id, "status": status, "timestamp": strconv.FormatInt(time.Now().Unix(), 10), "recipient_id": "919876543210",
		"biz_opaque_callback_data": nid.String()}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestWhatsAppCallbacks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	a, other := e.actor(t), e.actor(t)
	c, verifyToken, err := e.creds.Create(ctx, a, credential.CreateInput{Channel: "whatsapp", Provider: "cloud_api", Name: "WA",
		Config: map[string]any{"phone_number_id": "106540352242922", "waba_id": "102290129340398"},
		Secret: map[string]any{"access_token": "test-access-token", "app_secret": waAppSecret}})
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(verifyToken, "nfxv_"), "the verify token is generated and shown once")

	// Meta's verification handshake.
	got, err := e.svc.VerifyWhatsApp(ctx, c.ID, "subscribe", verifyToken, "1158201444")
	require.NoError(t, err)
	assert.Equal(t, "1158201444", got)
	for name, args := range map[string][3]string{
		"wrong token":       {"subscribe", "nfxv_wrong", "1"},
		"wrong mode":        {"unsubscribe", verifyToken, "1"},
		"html in challenge": {"subscribe", verifyToken, "<script>alert(1)</script>"},
	} {
		_, err := e.svc.VerifyWhatsApp(ctx, c.ID, args[0], args[1], args[2])
		assert.ErrorIs(t, err, callback.ErrUnauthorized, name)
	}
	_, err = e.svc.VerifyWhatsApp(ctx, uuid.Must(uuid.NewV7()), "subscribe", verifyToken, "1")
	assert.ErrorIs(t, err, callback.ErrNotFound)

	delivered, failed, read := e.notif(t, a.TenantID, "whatsapp", store.NotifSent), e.notif(t, a.TenantID, "whatsapp", store.NotifSent), e.notif(t, a.TenantID, "whatsapp", store.NotifDelivered)
	foreign := e.notif(t, other.TenantID, "whatsapp", store.NotifSent)
	body := waHook("106540352242922",
		waStatus("wamid.1", "sent", delivered.ID, nil),
		waStatus("wamid.1", "delivered", delivered.ID, nil),
		waStatus("wamid.2", "failed", failed.ID, map[string]any{"errors": []any{map[string]any{"code": 131026, "title": "Message undeliverable"}}}),
		waStatus("wamid.3", "read", read.ID, nil),
		waStatus("wamid.4", "delivered", foreign.ID, nil),
	)
	req := func(b []byte, secret string) callback.Request {
		h := http.Header{}
		h.Set("X-Hub-Signature-256", callback.SignWhatsApp(secret, b))
		return callback.Request{Provider: "whatsapp", CredentialID: c.ID, RequestURI: "/v1/callbacks/whatsapp/" + ids.Format(ids.Credential, c.ID), Header: h, Body: b}
	}
	require.NoError(t, e.svc.Handle(ctx, req(body, waAppSecret)))
	assert.Equal(t, store.NotifDelivered, e.status(t, a.TenantID, delivered.ID))
	assert.Equal(t, 1, e.usage(t, delivered.ID), "BYO WhatsApp bills on delivery")
	assert.Equal(t, store.NotifFailed, e.status(t, a.TenantID, failed.ID))
	n, err := e.st.Notifications().Get(ctx, a.TenantID, failed.ID)
	require.NoError(t, err)
	assert.Equal(t, "recipient_unreachable", n.LastErrorCode)
	assert.Equal(t, store.NotifDelivered, e.status(t, a.TenantID, read.ID), "read is timeline only")
	assert.Equal(t, store.NotifSent, e.status(t, other.TenantID, foreign.ID))

	// Meta retries: applied once.
	require.NoError(t, e.svc.Handle(ctx, req(body, waAppSecret)))
	assert.Equal(t, 1, e.usage(t, delivered.ID))

	// Another phone number on the same Meta app isn't this credential's.
	n2 := e.notif(t, a.TenantID, "whatsapp", store.NotifSent)
	require.NoError(t, e.svc.Handle(ctx, req(waHook("999999999999", waStatus("wamid.5", "delivered", n2.ID, nil)), waAppSecret)))
	assert.Equal(t, store.NotifSent, e.status(t, a.TenantID, n2.ID))

	ok := req(waHook("106540352242922", waStatus("wamid.6", "delivered", n2.ID, nil)), waAppSecret)
	tampered := ok
	tampered.Body = []byte(strings.Replace(string(ok.Body), "delivered", "read", 1))
	for name, r := range map[string]callback.Request{
		"another app secret": req(ok.Body, strings.Repeat("f", 32)),
		"tampered body":      tampered,
		"no signature":       {Provider: "whatsapp", CredentialID: c.ID, Header: http.Header{}, Body: ok.Body},
	} {
		assert.ErrorIs(t, e.svc.Handle(ctx, r), callback.ErrUnauthorized, name)
	}
	assert.Equal(t, store.NotifSent, e.status(t, a.TenantID, n2.ID))

	// Rotation regenerates the verify token: the old one stops working.
	_, newToken, err := e.creds.Rotate(ctx, a, c.ID, map[string]any{"access_token": "rotated-token", "app_secret": waAppSecret})
	require.NoError(t, err)
	assert.NotEqual(t, verifyToken, newToken)
	_, err = e.svc.VerifyWhatsApp(ctx, c.ID, "subscribe", verifyToken, "1")
	assert.ErrorIs(t, err, callback.ErrUnauthorized)

	// Callers can't choose the verify token.
	_, _, err = e.creds.Create(ctx, other, credential.CreateInput{Channel: "whatsapp", Provider: "cloud_api", Name: "WA",
		Config: map[string]any{"phone_number_id": "106540352242922", "waba_id": "102290129340398"},
		Secret: map[string]any{"access_token": "t", "app_secret": waAppSecret, "verify_token": "mine"}})
	require.ErrorIs(t, err, store.ErrInvalid)
}
