// Package callback receives BYO vendor delivery receipts (ADR-015 §2, §3).
// The provider's signature, checked with the credential the URL names, is
// the only authentication; the tenant is that credential's tenant, never
// anything in the body. Verified events go to receipt.Service.
package callback

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // G505: Twilio signs with HMAC-SHA1; we only verify
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/ticatwolves/notifex/internal/receipt"
	"github.com/ticatwolves/notifex/internal/store"
)

// Errors map to fixed HTTP responses with no detail.
var (
	// ErrNotFound: unknown or disabled credential, a provider that doesn't
	// match it, or receipts not configured on it (404).
	ErrNotFound = errors.New("callback: not found")
	// ErrUnauthorized: missing or bad signature, or a stale timestamp (401).
	ErrUnauthorized = errors.New("callback: unauthorized")
)

// ReplayWindow bounds signed timestamps (SendGrid, SNS).
const ReplayWindow = 5 * time.Minute

// MaxEvents caps the events in one SendGrid batch.
const MaxEvents = 1000

// providers maps the URL's provider to the credential it must name.
var providers = map[string][2]string{
	"sendgrid": {"email", "sendgrid"},
	"twilio":   {"sms", "twilio"},
	"ses":      {"email", "ses"},
	"whatsapp": {"whatsapp", "cloud_api"},
}

// Request is one inbound callback, as the transport saw it.
type Request struct {
	Provider     string
	CredentialID uuid.UUID
	// RequestURI is the path and query the vendor called (Twilio signs the
	// full URL: PublicURL + RequestURI).
	RequestURI string
	Header     http.Header
	Body       []byte
}

// Ingester applies receipts (receipt.Service).
type Ingester interface {
	Ingest(ctx context.Context, tid store.TenantID, e receipt.Event) (string, error)
}

// SecretSource decrypts BYO secrets (credential.Service).
type SecretSource interface {
	Secret(ctx context.Context, tid store.TenantID, id uuid.UUID) (map[string]any, error)
}

// Service handles callbacks.
type Service struct {
	st        store.Store
	secrets   SecretSource
	receipts  Ingester
	publicURL string
	log       *slog.Logger
	now       func() time.Time

	// CertSource fetches an SNS signing certificate; Confirm visits an SNS
	// SubscribeURL. Both only ever see URLs that passed snsURL. Tests
	// replace them; production uses a netguard client (NewSNSFetcher).
	CertSource func(ctx context.Context, url string) (*x509.Certificate, error)
	Confirm    func(ctx context.Context, url string) error

	certMu sync.Mutex
	certs  map[string]*x509.Certificate

	mResults *prometheus.CounterVec
}

// New builds the service. publicURL is PUBLIC_API_URL without a trailing
// slash.
func New(st store.Store, secrets SecretSource, receipts Ingester, publicURL string, log *slog.Logger, reg prometheus.Registerer) *Service {
	s := &Service{st: st, secrets: secrets, receipts: receipts, publicURL: strings.TrimRight(publicURL, "/"), log: log, now: time.Now,
		certs: map[string]*x509.Certificate{},
		mResults: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "notifex_callbacks_total", Help: "Vendor callbacks by provider and result.",
		}, []string{"provider", "result"}),
	}
	if reg != nil {
		reg.MustRegister(s.mResults)
	}
	return s
}

// SetClock overrides the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// Handle verifies and applies one callback. nil means 204.
func (s *Service) Handle(ctx context.Context, r Request) error {
	err := s.handle(ctx, r)
	result := "ok"
	switch {
	case errors.Is(err, ErrNotFound):
		result = "not_found"
	case errors.Is(err, ErrUnauthorized):
		result = "unauthorized"
	case err != nil:
		result = "error"
	}
	s.mResults.WithLabelValues(r.Provider, result).Inc()
	return err
}

func (s *Service) handle(ctx context.Context, r Request) error {
	c, err := s.credential(ctx, r.Provider, r.CredentialID)
	if err != nil {
		return err
	}
	switch r.Provider {
	case "sendgrid":
		return s.sendgrid(ctx, c, r)
	case "twilio":
		return s.twilio(ctx, c, r)
	case "whatsapp":
		return s.whatsapp(ctx, c, r)
	default:
		return s.ses(ctx, c, r)
	}
}

func (s *Service) credential(ctx context.Context, provider string, id uuid.UUID) (store.ChannelCredential, error) {
	want, ok := providers[provider]
	if !ok {
		return store.ChannelCredential{}, ErrNotFound
	}
	c, err := s.st.Credentials().Lookup(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, fmt.Errorf("callback: credential: %w", err)
	}
	if c.Channel != want[0] || c.Provider != want[1] || c.Mode != "byo" || c.Status == store.CredentialDisabled {
		return c, ErrNotFound
	}
	return c, nil
}

// ---- WhatsApp: X-Hub-Signature-256 (HMAC-SHA256 with the app secret)

var challengeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

// VerifyWhatsApp answers Meta's webhook verification handshake: it returns
// the challenge to echo when mode is subscribe and the verify token matches
// the credential's generated one.
func (s *Service) VerifyWhatsApp(ctx context.Context, credID uuid.UUID, mode, token, challenge string) (string, error) {
	c, err := s.credential(ctx, "whatsapp", credID)
	if err != nil {
		s.mResults.WithLabelValues("whatsapp", "verify_not_found").Inc()
		return "", err
	}
	sec, err := s.secrets.Secret(ctx, c.TenantID, c.ID)
	if err != nil {
		return "", fmt.Errorf("callback: whatsapp secret: %w", err)
	}
	want, _ := sec["verify_token"].(string)
	clear(sec)
	// Echo only a plain token, never arbitrary text (no reflected content).
	if mode != "subscribe" || want == "" || !hmac.Equal([]byte(token), []byte(want)) || !challengeRE.MatchString(challenge) {
		s.mResults.WithLabelValues("whatsapp", "verify_unauthorized").Inc()
		return "", ErrUnauthorized
	}
	s.mResults.WithLabelValues("whatsapp", "verified").Inc()
	return challenge, nil
}

// SignWhatsApp computes X-Hub-Signature-256 for body.
func SignWhatsApp(appSecret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(appSecret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

type waWebhook struct {
	Entry []struct {
		Changes []struct {
			Field string `json:"field"`
			Value struct {
				Metadata struct {
					PhoneNumberID string `json:"phone_number_id"`
				} `json:"metadata"`
				Statuses []struct {
					ID        string `json:"id"`
					Status    string `json:"status"`
					Timestamp string `json:"timestamp"`
					Opaque    string `json:"biz_opaque_callback_data"`
					Errors    []struct {
						Code int `json:"code"`
					} `json:"errors"`
				} `json:"statuses"`
			} `json:"value"`
		} `json:"changes"`
	} `json:"entry"`
}

func (s *Service) whatsapp(ctx context.Context, c store.ChannelCredential, r Request) error {
	sig := r.Header.Get("X-Hub-Signature-256")
	sec, err := s.secrets.Secret(ctx, c.TenantID, c.ID)
	if err != nil {
		return fmt.Errorf("callback: whatsapp secret: %w", err)
	}
	appSecret, _ := sec["app_secret"].(string)
	clear(sec)
	if sig == "" || appSecret == "" || !hmac.Equal([]byte(sig), []byte(SignWhatsApp(appSecret, r.Body))) {
		return ErrUnauthorized
	}
	var hook waWebhook
	if err := json.Unmarshal(r.Body, &hook); err != nil {
		s.mResults.WithLabelValues("whatsapp", "malformed").Inc()
		return nil
	}
	phoneID := cfg(c, "phone_number_id")
	n := 0
	for _, en := range hook.Entry {
		for _, ch := range en.Changes {
			if ch.Field != "messages" || ch.Value.Metadata.PhoneNumberID != phoneID {
				continue // another number on the same app: not this credential's
			}
			for _, st := range ch.Value.Statuses {
				if n++; n > MaxEvents {
					return nil
				}
				e, ok := mapWhatsApp(st.ID, st.Status, st.Timestamp, st.Opaque, firstCode(st.Errors))
				if !ok {
					continue
				}
				if err := s.ingest(ctx, c.TenantID, e); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func firstCode(errs []struct {
	Code int `json:"code"`
},
) int {
	if len(errs) == 0 {
		return 0
	}
	return errs[0].Code
}

func mapWhatsApp(id, status, ts, opaque string, errCode int) (receipt.Event, bool) {
	nid, err := uuid.Parse(opaque)
	if err != nil || id == "" || len(id) > 200 {
		return receipt.Event{}, false
	}
	e := receipt.Event{Provider: "whatsapp", VendorEventID: id + ":" + status, NotificationID: nid}
	if sec, err := strconv.ParseInt(ts, 10, 64); err == nil {
		e.OccurredAt = time.Unix(sec, 0).UTC()
	}
	switch status {
	case "delivered":
		e.Type = store.ReceiptDelivered
	case "read":
		e.Type = store.ReceiptRead
	case "sent":
		e.Type = store.ReceiptSent
	case "failed":
		e.Type, e.Code = store.ReceiptBounced, "whatsapp_failed"
		if errCode == 131026 {
			e.Code = "recipient_unreachable"
		} else if errCode != 0 {
			e.Code = "whatsapp_" + strconv.Itoa(errCode)
		}
	default:
		return receipt.Event{}, false
	}
	return e, true
}

func cfg(c store.ChannelCredential, k string) string {
	v, _ := c.Config[k].(string)
	return v
}

func (s *Service) ingest(ctx context.Context, tid store.TenantID, e receipt.Event) error {
	if _, err := s.receipts.Ingest(ctx, tid, e); err != nil {
		if errors.Is(err, receipt.ErrInvalid) {
			s.mResults.WithLabelValues(e.Provider, "invalid_event").Inc()
			return nil // a vendor quirk: retrying won't fix it
		}
		return fmt.Errorf("callback: ingest: %w", err)
	}
	return nil
}

func (s *Service) fresh(ts time.Time) bool {
	d := s.now().Sub(ts)
	return d <= ReplayWindow && d >= -ReplayWindow
}

// ---- SendGrid: ECDSA P-256 over timestamp + body

// VerifySendGrid checks the Event Webhook signature with the base64 DER
// public key from the credential.
func VerifySendGrid(publicKey, signature, timestamp string, body []byte) bool {
	der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(publicKey))
	if err != nil {
		return false
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return false
	}
	k, ok := pub.(*ecdsa.PublicKey)
	if !ok {
		return false
	}
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return false
	}
	h := sha256.New()
	h.Write([]byte(timestamp))
	h.Write(body)
	return ecdsa.VerifyASN1(k, h.Sum(nil), sig)
}

type sgEvent struct {
	Event          string `json:"event"`
	SGEventID      string `json:"sg_event_id"`
	NotificationID string `json:"notification_id"` // our custom_arg
	Type           string `json:"type"`            // bounce type: bounce | blocked
	Timestamp      int64  `json:"timestamp"`
}

func (s *Service) sendgrid(ctx context.Context, c store.ChannelCredential, r Request) error {
	key := cfg(c, "event_webhook_public_key")
	if key == "" {
		return ErrNotFound
	}
	sig := r.Header.Get("X-Twilio-Email-Event-Webhook-Signature")
	ts := r.Header.Get("X-Twilio-Email-Event-Webhook-Timestamp")
	sec, err := strconv.ParseInt(ts, 10, 64)
	if sig == "" || err != nil || !s.fresh(time.Unix(sec, 0)) || !VerifySendGrid(key, sig, ts, r.Body) {
		return ErrUnauthorized
	}
	var events []sgEvent
	if err := json.Unmarshal(r.Body, &events); err != nil || len(events) > MaxEvents {
		s.mResults.WithLabelValues("sendgrid", "malformed").Inc()
		return nil // signed by SendGrid: retrying won't change it
	}
	for _, ev := range events {
		e, ok := mapSendGrid(ev)
		if !ok {
			continue
		}
		if err := s.ingest(ctx, c.TenantID, e); err != nil {
			return err
		}
	}
	return nil
}

func mapSendGrid(ev sgEvent) (receipt.Event, bool) {
	nid, err := uuid.Parse(ev.NotificationID)
	if err != nil || ev.SGEventID == "" {
		return receipt.Event{}, false
	}
	e := receipt.Event{Provider: "sendgrid", VendorEventID: ev.SGEventID, NotificationID: nid, OccurredAt: time.Unix(ev.Timestamp, 0).UTC()}
	switch ev.Event {
	case "delivered":
		e.Type = store.ReceiptDelivered
	case "bounce":
		if ev.Type == "blocked" {
			e.Type = store.ReceiptSoftBounced
		} else {
			e.Type, e.Code = store.ReceiptBounced, "bounced"
		}
	case "dropped":
		e.Type, e.Code = store.ReceiptBounced, "dropped"
	case "deferred":
		e.Type = store.ReceiptDeferred
	case "spamreport":
		e.Type = store.ReceiptComplained
	case "open":
		e.Type = store.ReceiptOpened
	case "processed":
		e.Type = store.ReceiptSent
	default: // click, unsubscribe, group_* …
		return receipt.Event{}, false
	}
	return e, true
}

// ---- Twilio: HMAC-SHA1 over URL + sorted form params

// SignTwilio computes X-Twilio-Signature for a form POST to fullURL.
func SignTwilio(authToken, fullURL string, form url.Values) string {
	keys := make([]string, 0, len(form))
	for k := range form {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(fullURL)
	for _, k := range keys {
		for _, v := range form[k] {
			b.WriteString(k)
			b.WriteString(v)
		}
	}
	mac := hmac.New(sha1.New, []byte(authToken))
	mac.Write([]byte(b.String()))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Service) twilio(ctx context.Context, c store.ChannelCredential, r Request) error {
	if s.publicURL == "" {
		return ErrNotFound
	}
	sig := r.Header.Get("X-Twilio-Signature")
	form, err := url.ParseQuery(string(r.Body))
	if sig == "" || err != nil {
		return ErrUnauthorized
	}
	sec, err := s.secrets.Secret(ctx, c.TenantID, c.ID)
	if err != nil {
		return fmt.Errorf("callback: twilio secret: %w", err)
	}
	token, _ := sec["auth_token"].(string)
	clear(sec)
	want := SignTwilio(token, s.publicURL+r.RequestURI, form)
	if token == "" || !hmac.Equal([]byte(sig), []byte(want)) {
		return ErrUnauthorized
	}
	u, err := url.ParseRequestURI(r.RequestURI)
	if err != nil {
		return ErrUnauthorized
	}
	nid, err := uuid.Parse(u.Query().Get("n"))
	sid, status := form.Get("MessageSid"), form.Get("MessageStatus")
	if err != nil || sid == "" || len(sid) > 64 {
		s.mResults.WithLabelValues("twilio", "malformed").Inc()
		return nil
	}
	e := receipt.Event{Provider: "twilio", VendorEventID: sid + ":" + status, NotificationID: nid, OccurredAt: s.now().UTC()}
	switch status {
	case "delivered":
		e.Type = store.ReceiptDelivered
	case "undelivered":
		e.Type, e.Code = store.ReceiptBounced, "undelivered"
	case "failed":
		e.Type, e.Code = store.ReceiptBounced, "carrier_rejected"
	case "sent":
		e.Type = store.ReceiptSent
	default: // queued, accepted, sending, scheduled, …
		return nil
	}
	return s.ingest(ctx, c.TenantID, e)
}

// ---- BYO SES: SNS message signature v2

var snsHost = regexp.MustCompile(`^sns\.[a-z0-9-]{1,32}\.amazonaws\.com$`)

// snsURL accepts only https URLs on an SNS regional host.
func snsURL(raw string, wantPEM bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !snsHost.MatchString(u.Host) {
		return false
	}
	if wantPEM {
		return strings.HasSuffix(u.Path, ".pem") && u.RawQuery == ""
	}
	return true
}

type snsMessage struct {
	Type             string `json:"Type"`
	MessageID        string `json:"MessageId"`
	Token            string `json:"Token"`
	TopicArn         string `json:"TopicArn"`
	Subject          string `json:"Subject"`
	Message          string `json:"Message"`
	Timestamp        string `json:"Timestamp"`
	SignatureVersion string `json:"SignatureVersion"`
	Signature        string `json:"Signature"`
	SigningCertURL   string `json:"SigningCertURL"`
	SubscribeURL     string `json:"SubscribeURL"`
}

// snsStringToSign is AWS's canonical form ("Key\nValue\n" in fixed order).
func snsStringToSign(m snsMessage) string {
	var b strings.Builder
	add := func(k, v string) { b.WriteString(k + "\n" + v + "\n") }
	add("Message", m.Message)
	add("MessageId", m.MessageID)
	if m.Type == "Notification" {
		if m.Subject != "" {
			add("Subject", m.Subject)
		}
		add("Timestamp", m.Timestamp)
		add("TopicArn", m.TopicArn)
		add("Type", m.Type)
		return b.String()
	}
	add("SubscribeURL", m.SubscribeURL)
	add("Timestamp", m.Timestamp)
	add("Token", m.Token)
	add("TopicArn", m.TopicArn)
	add("Type", m.Type)
	return b.String()
}

func (s *Service) cert(ctx context.Context, u string) (*x509.Certificate, error) {
	s.certMu.Lock()
	c, ok := s.certs[u]
	s.certMu.Unlock()
	if ok && s.now().Before(c.NotAfter) {
		return c, nil
	}
	c, err := s.CertSource(ctx, u)
	if err != nil {
		return nil, err
	}
	s.certMu.Lock()
	if len(s.certs) > 100 {
		s.certs = map[string]*x509.Certificate{}
	}
	s.certs[u] = c
	s.certMu.Unlock()
	return c, nil
}

func (s *Service) ses(ctx context.Context, c store.ChannelCredential, r Request) error {
	topic := cfg(c, "events_topic_arn")
	if topic == "" || s.CertSource == nil {
		return ErrNotFound
	}
	var m snsMessage
	if err := json.Unmarshal(r.Body, &m); err != nil {
		return ErrUnauthorized
	}
	ts, err := time.Parse(time.RFC3339, m.Timestamp)
	if err != nil || m.TopicArn != topic || m.SignatureVersion != "2" || !snsURL(m.SigningCertURL, true) || !s.fresh(ts) {
		return ErrUnauthorized
	}
	sig, err := base64.StdEncoding.DecodeString(m.Signature)
	if err != nil {
		return ErrUnauthorized
	}
	cert, err := s.cert(ctx, m.SigningCertURL)
	if err != nil {
		return fmt.Errorf("callback: sns cert: %w", err) // not the sender's fault: let SNS retry
	}
	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok || s.now().After(cert.NotAfter) {
		return ErrUnauthorized
	}
	h := sha256.Sum256([]byte(snsStringToSign(m)))
	if rsa.VerifyPKCS1v15(pub, crypto.SHA256, h[:], sig) != nil {
		return ErrUnauthorized
	}
	switch m.Type {
	case "SubscriptionConfirmation":
		if !snsURL(m.SubscribeURL, false) || s.Confirm == nil {
			return ErrUnauthorized
		}
		if err := s.Confirm(ctx, m.SubscribeURL); err != nil {
			return fmt.Errorf("callback: sns confirm: %w", err)
		}
		s.log.InfoContext(ctx, "SNS subscription confirmed", slog.String("credential_id", c.ID.String()))
		return nil
	case "Notification":
		tid, e, ok, err := receipt.ParseSES([]byte(m.Message))
		switch {
		case err != nil || !ok:
			s.mResults.WithLabelValues("ses", "ignored").Inc()
			return nil
		case tid != c.TenantID:
			// The tags name another tenant: this credential can't report on it.
			s.mResults.WithLabelValues("ses", "foreign_tenant").Inc()
			return nil
		}
		return s.ingest(ctx, c.TenantID, e)
	default: // UnsubscribeConfirmation
		return nil
	}
}

// NewSNSFetcher returns CertSource and Confirm over client (a netguard
// client, so even a pinned host can't resolve to private space).
func NewSNSFetcher(client *http.Client) (func(context.Context, string) (*x509.Certificate, error), func(context.Context, string) error) {
	get := func(ctx context.Context, u string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, fmt.Errorf("sns: %w", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("sns: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("sns: HTTP %d", resp.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if err != nil {
			return nil, fmt.Errorf("sns: %w", err)
		}
		return b, nil
	}
	certs := func(ctx context.Context, u string) (*x509.Certificate, error) {
		b, err := get(ctx, u)
		if err != nil {
			return nil, err
		}
		blk, _ := pem.Decode(b)
		if blk == nil {
			return nil, errors.New("sns: no PEM certificate")
		}
		c, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			return nil, fmt.Errorf("sns: %w", err)
		}
		return c, nil
	}
	confirm := func(ctx context.Context, u string) error {
		_, err := get(ctx, u)
		return err
	}
	return certs, confirm
}
