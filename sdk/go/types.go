package notifex

import (
	"time"

	"github.com/ticatwolves/notifex/sdk/go/internal/wire"
)

// Recipient is one addressee. Give the fields the workflow's channels need;
// a notification for a channel with no address fails as recipient_missing.
type Recipient struct {
	ID         string   // your reference for this recipient, echoed back
	Email      string   // email and Outlook
	Phone      string   // SMS, E.164
	WhatsApp   string   // WhatsApp, E.164
	PushTokens []string // push, up to 10
	SlackUser  string   // Slack user id
	Locale     string   // template locale, e.g. "en-IN"
	Timezone   string   // IANA zone for quiet hours
}

// TriggerInput is one trigger of a workflow.
type TriggerInput struct {
	Workflow   string
	Recipients []Recipient
	Payload    map[string]any // validated against the workflow's payload schema
	Context    map[string]any // your metadata, never rendered
	Channels   []string       // narrows the workflow's channels; empty means all
	ScheduleAt *time.Time     // at most 7 days ahead; past means now
	// IdempotencyKey makes retries safe. Left empty, the client generates one
	// and returns it in TriggerResult.
	IdempotencyKey string
}

// ErrorDetail is why one notification was not accepted, or why it failed.
type ErrorDetail struct {
	Code    string
	Message string
	// RetryAt is when a limit resets (platform_sms_daily_limit).
	RetryAt *time.Time
}

// NotificationResult is one notification of a trigger or run.
type NotificationResult struct {
	ID           string
	Channel      string
	RecipientRef string
	Status       string
	Error        *ErrorDetail // set when it was rejected at accept or failed
}

// TriggerResult is the accepted run. A trigger is accepted as a whole; each
// notification is decided on its own, so check Rejected().
type TriggerResult struct {
	RunID          string
	Status         string
	Notifications  []NotificationResult
	IdempotencyKey string // the key sent, generated if you gave none
}

// Rejected lists the notifications refused at accept (no address, channel
// not allowed, no template, no credential, a daily limit).
func (r *TriggerResult) Rejected() []NotificationResult {
	var out []NotificationResult
	for _, n := range r.Notifications {
		if n.Error != nil {
			out = append(out, n)
		}
	}
	return out
}

// Counts are a run's notifications by status group.
type Counts struct {
	Total, Pending, Sent, Delivered, Failed, Canceled, Other int
}

// Run is a run with its notifications.
type Run struct {
	ID            string
	Workflow      string
	Status        string // accepted, processing, completed, partially_failed, failed, canceled
	Source        string
	CreatedAt     time.Time
	ScheduleAt    *time.Time
	TerminalAt    *time.Time
	Counts        *Counts
	Notifications []NotificationResult
}

// RunSummary is a run in a list.
type RunSummary struct {
	ID, Workflow, Status, Source, Environment string
	CreatedAt                                 time.Time
	ScheduleAt, TerminalAt                    *time.Time
	Counts                                    Counts
}

// RunPage is one page of runs, newest first. NextCursor is empty on the last page.
type RunPage struct {
	Runs       []RunSummary
	NextCursor string
}

// Event is one entry of a notification's timeline.
type Event struct {
	Type   string
	At     time.Time
	Detail map[string]any // redacted; never recipient data
}

// Notification is one notification with its timeline. The recipient is
// masked; payload and rendered content are never returned.
type Notification struct {
	ID, RunID, Channel, Status string
	RecipientMasked            string
	RecipientRef               string
	Attempt                    int
	PayloadExpired             bool // the payload was purged; replay is no longer possible
	ReplayOf                   string
	LastError                  *ErrorDetail
	CreatedAt                  time.Time
	TerminalAt                 *time.Time
	Events                     []Event
}

// Workflow is a workflow as callers see it: no ids, no template content.
type Workflow struct {
	Key, Name, Description string
	Status                 string // draft, active, archived
	PayloadSchema          map[string]any
	Channels               []string // of enabled actions
	ExposedToTerraform     bool
}

// WhoAmI identifies the API key in use.
type WhoAmI struct {
	TenantID, ApplicationID, EnvironmentID, Environment string
	APIKeyID, APIKeyPrefix                              string
	Scopes                                              []string
}

// ---- conversions from wire types

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func opt(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func errorOf(e *wire.ErrorDetail) *ErrorDetail {
	if e == nil {
		return nil
	}
	return &ErrorDetail{Code: string(e.Code), Message: e.Message, RetryAt: e.RetryAfter}
}

func problemOf(w wire.TemplateWarning) Problem {
	p := Problem{Field: w.Field, Message: w.Message}
	if w.Line != nil {
		p.Line = *w.Line
	}
	if w.Column != nil {
		p.Column = *w.Column
	}
	return p
}

func notificationRefs(in []wire.NotificationRef) []NotificationResult {
	out := make([]NotificationResult, len(in))
	for i, n := range in {
		out[i] = NotificationResult{ID: n.ID, Channel: string(n.Channel), RecipientRef: str(n.RecipientRef), Status: string(n.Status), Error: errorOf(n.Error)}
	}
	return out
}

func countsOf(c wire.RunCounts) Counts {
	return Counts{Total: c.Total, Pending: c.Pending, Sent: c.Sent, Delivered: c.Delivered, Failed: c.Failed, Canceled: c.Canceled, Other: c.Other}
}

func runOf(w wire.Run) *Run {
	r := &Run{ID: w.ID, Workflow: w.Workflow, Status: string(w.Status), Source: w.Source, CreatedAt: w.CreatedAt,
		ScheduleAt: w.ScheduleAt, TerminalAt: w.TerminalAt, Notifications: notificationRefs(w.Notifications)}
	if w.Counts != nil {
		c := countsOf(*w.Counts)
		r.Counts = &c
	}
	return r
}

func notificationOf(w wire.Notification) *Notification {
	n := &Notification{ID: w.ID, RunID: w.RunID, Channel: string(w.Channel), Status: string(w.Status), RecipientMasked: w.RecipientMasked,
		RecipientRef: str(w.RecipientRef), Attempt: w.Attempt, PayloadExpired: w.PayloadExpired, ReplayOf: str(w.ReplayOf),
		LastError: errorOf(w.LastError), CreatedAt: w.CreatedAt, TerminalAt: w.TerminalAt, Events: make([]Event, len(w.Events))}
	for i, e := range w.Events {
		n.Events[i] = Event{Type: e.Type, At: e.At}
		if e.Detail != nil {
			n.Events[i].Detail = *e.Detail
		}
	}
	return n
}

func recipientsWire(in []Recipient) []wire.Recipient {
	out := make([]wire.Recipient, len(in))
	for i, r := range in {
		w := wire.Recipient{ID: opt(r.ID), Email: opt(r.Email), Phone: opt(r.Phone), Whatsapp: opt(r.WhatsApp),
			SlackUser: opt(r.SlackUser), Locale: opt(r.Locale), Timezone: opt(r.Timezone)}
		if len(r.PushTokens) > 0 {
			t := r.PushTokens
			w.PushTokens = &t
		}
		out[i] = w
	}
	return out
}
