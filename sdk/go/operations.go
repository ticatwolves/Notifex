package notifex

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ticatwolves/notifex/sdk/go/internal/wire"
)

// ErrInput reports an invalid argument, caught before any request.
var ErrInput = errors.New("notifex: invalid input")

func needID(name, v string) error {
	if v == "" {
		return fmt.Errorf("%w: %s is required", ErrInput, name)
	}
	return nil
}

// WhoAmI identifies the API key: a connectivity and credential check.
func (c *Client) WhoAmI(ctx context.Context) (*WhoAmI, error) {
	var w wire.WhoAmI
	if err := c.do(ctx, request{method: http.MethodGet, path: "/v1/whoami"}, &w); err != nil {
		return nil, err
	}
	return &WhoAmI{TenantID: w.TenantID, ApplicationID: w.ApplicationID, EnvironmentID: w.EnvironmentID, Environment: string(w.Environment),
		APIKeyID: w.APIKeyID, APIKeyPrefix: w.APIKeyPrefix, Scopes: w.Scopes}, nil
}

// Trigger runs a workflow. It always sends an idempotency key (generated
// when in.IdempotencyKey is empty) and reuses it on every retry, so a retried
// trigger never runs twice. The result lists each notification; see Rejected.
func (c *Client) Trigger(ctx context.Context, in TriggerInput) (*TriggerResult, error) {
	if in.Workflow == "" {
		return nil, fmt.Errorf("%w: Workflow is required", ErrInput)
	}
	if len(in.Recipients) == 0 {
		return nil, fmt.Errorf("%w: at least one recipient is required", ErrInput)
	}
	key := in.IdempotencyKey
	if key == "" {
		key = c.newKey()
	}
	body := wire.TriggerRequest{Workflow: in.Workflow, Recipients: recipientsWire(in.Recipients), ScheduleAt: in.ScheduleAt}
	if in.Payload != nil {
		body.Payload = &in.Payload
	}
	if in.Context != nil {
		body.Context = &in.Context
	}
	if len(in.Channels) > 0 {
		ch := make([]wire.Channel, len(in.Channels))
		for i, s := range in.Channels {
			ch[i] = wire.Channel(s)
		}
		body.Channels = &ch
	}
	var w wire.TriggerResponse
	if err := c.do(ctx, request{method: http.MethodPost, path: "/v1/trigger", body: body, idemKey: key}, &w); err != nil {
		return nil, err
	}
	return &TriggerResult{RunID: w.RunID, Status: string(w.Status), Notifications: notificationRefs(w.Notifications), IdempotencyKey: key}, nil
}

// GetWorkflow describes a workflow of the key's application: status,
// payload schema and channels. A terraform key gets workflow_not_exposed
// for a workflow not exposed to Terraform.
func (c *Client) GetWorkflow(ctx context.Context, key string) (*Workflow, error) {
	if err := needID("workflow key", key); err != nil {
		return nil, err
	}
	var w wire.DataPlaneWorkflow
	if err := c.do(ctx, request{method: http.MethodGet, path: "/v1/workflows/" + url.PathEscape(key)}, &w); err != nil {
		return nil, err
	}
	out := &Workflow{Key: w.Key, Name: w.Name, Description: str(w.Description), Status: string(w.Status),
		ExposedToTerraform: w.ExposedToTerraform, Channels: make([]string, len(w.Channels))}
	if w.PayloadSchema != nil {
		out.PayloadSchema = *w.PayloadSchema
	}
	for i, ch := range w.Channels {
		out.Channels[i] = string(ch)
	}
	return out, nil
}

// ListRunsParams filters ListRuns. Zero values mean "any".
type ListRunsParams struct {
	Workflow string
	Status   string
	From, To *time.Time
	Limit    int    // 1-200, default 50
	After    string // RunPage.NextCursor of the previous page
}

// ListRuns lists the key's environment's runs, newest first.
func (c *Client) ListRuns(ctx context.Context, p ListRunsParams) (*RunPage, error) {
	q := url.Values{}
	if p.Workflow != "" {
		q.Set("workflow", p.Workflow)
	}
	if p.Status != "" {
		q.Set("status", p.Status)
	}
	if p.From != nil {
		q.Set("from", p.From.UTC().Format(time.RFC3339))
	}
	if p.To != nil {
		q.Set("to", p.To.UTC().Format(time.RFC3339))
	}
	if p.Limit > 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	if p.After != "" {
		q.Set("after", p.After)
	}
	var w wire.RunList
	if err := c.do(ctx, request{method: http.MethodGet, path: "/v1/runs", query: q}, &w); err != nil {
		return nil, err
	}
	page := &RunPage{NextCursor: str(w.NextCursor), Runs: make([]RunSummary, len(w.Data))}
	for i, r := range w.Data {
		s := RunSummary{ID: r.ID, Workflow: r.Workflow, Status: string(r.Status), Source: r.Source, CreatedAt: r.CreatedAt,
			ScheduleAt: r.ScheduleAt, TerminalAt: r.TerminalAt, Counts: countsOf(r.Counts)}
		if r.Environment != nil {
			s.Environment = string(*r.Environment)
		}
		page.Runs[i] = s
	}
	return page, nil
}

// GetRun returns a run of the key's environment with its notifications.
func (c *Client) GetRun(ctx context.Context, id string) (*Run, error) {
	if err := needID("run id", id); err != nil {
		return nil, err
	}
	var w wire.Run
	if err := c.do(ctx, request{method: http.MethodGet, path: "/v1/runs/" + url.PathEscape(id)}, &w); err != nil {
		return nil, err
	}
	return runOf(w), nil
}

// CancelRun cancels a run's pending notifications. Idempotent: a settled
// run is returned unchanged. Terraform keys can't cancel.
func (c *Client) CancelRun(ctx context.Context, id string) (*Run, error) {
	if err := needID("run id", id); err != nil {
		return nil, err
	}
	var w wire.Run
	if err := c.do(ctx, request{method: http.MethodPost, path: "/v1/runs/" + url.PathEscape(id) + "/cancel"}, &w); err != nil {
		return nil, err
	}
	return runOf(w), nil
}

// GetNotification returns a notification with its timeline.
func (c *Client) GetNotification(ctx context.Context, id string) (*Notification, error) {
	if err := needID("notification id", id); err != nil {
		return nil, err
	}
	var w wire.Notification
	if err := c.do(ctx, request{method: http.MethodGet, path: "/v1/notifications/" + url.PathEscape(id)}, &w); err != nil {
		return nil, err
	}
	return notificationOf(w), nil
}

// ReplayNotification re-sends a failed, expired or sent_unconfirmed
// notification as a new one in the same run. It has no idempotency key, so
// it is retried only when the request provably wasn't processed (429, or a
// connection that never opened); after a timeout, check with GetRun before
// replaying again. Terraform keys can't replay.
func (c *Client) ReplayNotification(ctx context.Context, id string) (*Notification, error) {
	if err := needID("notification id", id); err != nil {
		return nil, err
	}
	var w wire.Notification
	if err := c.do(ctx, request{method: http.MethodPost, path: "/v1/notifications/" + url.PathEscape(id) + "/replay", mode: retryUnsent}, &w); err != nil {
		return nil, err
	}
	return notificationOf(w), nil
}
