package vendor

import (
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sns"

	"github.com/ticatwolves/notifex/internal/channel"
	"github.com/ticatwolves/notifex/internal/netguard"
)

// LiveConfig configures the real adapters.
type LiveConfig struct {
	AWS              aws.Config // the dispatcher's role and region
	PlatformFrom     string     // platform email sender; empty disables platform email
	ConfigurationSet string     // optional SES configuration set
	EHLOName         string     // SMTP EHLO name
	// CallbackBase is PUBLIC_API_URL when callbacks are enabled (Twilio
	// status callbacks); empty asks for none.
	CallbackBase string
	// EgressProxy is the egress proxy (host:port) every non-AWS connection
	// is tunnelled through (ADR-019 slice 6); empty dials directly.
	EgressProxy string
}

// RegisterLive registers a real sender for every (channel, provider) in
// the credential catalog. Tenant-chosen destinations (webhook URLs, SMTP
// hosts) and vendor APIs all go through the netguard dialer, and through
// the egress proxy when one is set. AWS SDK calls (SES, SNS) don't.
func RegisterLive(r *channel.Registry, c LiveConfig) {
	g := netguard.New().WithProxy(c.EgressProxy)
	var platform SESAPI
	if c.PlatformFrom != "" {
		platform = sesv2.NewFromConfig(c.AWS)
	}
	ses := NewSES(c.AWS, platform, c.PlatformFrom, c.ConfigurationSet)
	slack := NewSlack(g)
	r.Register("email", "platform", ses.PlatformSender())
	r.Register("email", "ses", ses.BYOSender())
	r.Register("email", "sendgrid", NewSendGrid(g))
	r.Register("email", "smtp", NewSMTP(g, c.EHLOName))
	r.Register("sms", "platform", &SNS{API: sns.NewFromConfig(c.AWS)})
	tw := NewTwilio(g)
	tw.CallbackBase = strings.TrimRight(c.CallbackBase, "/")
	r.Register("sms", "twilio", tw)
	r.Register("slack", "incoming_webhook", slack.IncomingWebhook())
	r.Register("slack", "bot_token", slack.Bot())
	r.Register("webhook", "signing", NewWebhook(g))
	r.Register("push", "fcm", NewFCM(g))
	r.Register("push", "apns", NewAPNs(g))
	r.Register("whatsapp", "cloud_api", NewWhatsApp(g))
	r.Register("outlook", "graph_app", NewOutlook(g))
	r.Register("outlook", "teams_workflow", NewTeams(g))
}
