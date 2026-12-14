package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/santhosh-tekuri/jsonschema/v6"

	notifex "github.com/ticatwolves/notifex/sdk/go"
)

var (
	_ action.ActionWithConfigure      = (*triggerAction)(nil)
	_ action.ActionWithModifyPlan     = (*triggerAction)(nil)
	_ action.ActionWithValidateConfig = (*triggerAction)(nil)
)

const (
	defaultWaitTimeout = 5 * time.Minute
	pollInterval       = 2 * time.Second
)

func newTriggerAction() action.Action { return &triggerAction{poll: pollInterval} }

type triggerAction struct {
	client *notifex.Client
	poll   time.Duration // test seam
}

type recipientModel struct {
	ID         types.String `tfsdk:"id"`
	Email      types.String `tfsdk:"email"`
	Phone      types.String `tfsdk:"phone"`
	WhatsApp   types.String `tfsdk:"whatsapp"`
	PushTokens types.List   `tfsdk:"push_tokens"`
	SlackUser  types.String `tfsdk:"slack_user"`
	Locale     types.String `tfsdk:"locale"`
	Timezone   types.String `tfsdk:"timezone"`
}

type triggerModel struct {
	Workflow       types.String     `tfsdk:"workflow"`
	Recipients     []recipientModel `tfsdk:"recipients"`
	Payload        types.String     `tfsdk:"payload"`
	Channels       types.List       `tfsdk:"channels"`
	IdempotencyKey types.String     `tfsdk:"idempotency_key"`
	FailOnError    types.Bool       `tfsdk:"fail_on_error"`
	WaitFor        types.String     `tfsdk:"wait_for"`
	WaitTimeout    types.String     `tfsdk:"wait_timeout"`
}

func (a *triggerAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_trigger_workflow"
}

func (a *triggerAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Optional: true, Description: desc}
	}
	resp.Schema = schema.Schema{
		Description: "Triggers a Notifex workflow during apply (for example after a deployment). Nothing is sent at plan " +
			"time; the plan checks that the workflow exists, is exposed to Terraform and is active, and that the payload " +
			"matches its schema.",
		Attributes: map[string]schema.Attribute{
			"workflow": schema.StringAttribute{Required: true, Description: "The workflow's key."},
			"recipients": schema.ListNestedAttribute{
				Required:    true,
				Description: "Who to notify. Give the fields the workflow's channels need.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":          str("Your reference for this recipient, echoed in the run."),
					"email":       str("Email and Outlook."),
					"phone":       str("SMS, E.164."),
					"whatsapp":    str("WhatsApp, E.164."),
					"push_tokens": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Push tokens, up to 10."},
					"slack_user":  str("Slack user id."),
					"locale":      str("Template locale, e.g. en-IN."),
					"timezone":    str("IANA time zone for quiet hours."),
				}},
			},
			"payload":  str("The payload as JSON, usually jsonencode({...}). Checked against the workflow's payload schema at plan time."),
			"channels": schema.ListAttribute{Optional: true, ElementType: types.StringType, Description: "Narrows the workflow's channels."},
			"idempotency_key": str("Overrides the derived key. By default the key is derived from workflow, recipients, " +
				"payload and channels, so applying an identical trigger again within 24 hours doesn't send twice."),
			"fail_on_error": schema.BoolAttribute{Optional: true, Description: "Fail the apply when the trigger fails, a " +
				"notification is rejected, or waiting fails. Default false: problems become warnings, so a notification " +
				"never fails an infrastructure change."},
			"wait_for":     str("accepted (default), sent or delivered: how far the notifications must get before the action finishes."),
			"wait_timeout": str("How long to wait for wait_for, as a Go duration (default 5m)."),
		},
	}
}

func (a *triggerAction) Configure(_ context.Context, req action.ConfigureRequest, _ *action.ConfigureResponse) {
	if c, ok := req.ProviderData.(*notifex.Client); ok {
		a.client = c
	}
}

// ValidateConfig checks what needs no API: JSON, enums and durations.
func (a *triggerAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var m triggerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if v := m.Payload; !v.IsNull() && !v.IsUnknown() {
		if _, err := parsePayload(v.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("payload"), "Invalid payload", err.Error())
		}
	}
	if v := m.WaitFor; !v.IsNull() && !v.IsUnknown() && !slices.Contains([]string{"accepted", "sent", "delivered"}, v.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("wait_for"), "Invalid wait_for", "Use accepted, sent or delivered.")
	}
	if v := m.WaitTimeout; !v.IsNull() && !v.IsUnknown() {
		if d, err := time.ParseDuration(v.ValueString()); err != nil || d <= 0 {
			resp.Diagnostics.AddAttributeError(path.Root("wait_timeout"), "Invalid wait_timeout", "Use a positive duration such as 30s or 5m.")
		}
	}
	if m.Recipients != nil && len(m.Recipients) == 0 {
		resp.Diagnostics.AddAttributeError(path.Root("recipients"), "No recipients", "Give at least one recipient.")
	}
}

// ModifyPlan checks the workflow against the API at plan time: it exists, is
// exposed to Terraform, is active, offers the channels, and the payload
// matches its schema. It reads only; nothing is sent.
func (a *triggerAction) ModifyPlan(ctx context.Context, req action.ModifyPlanRequest, resp *action.ModifyPlanResponse) {
	var m triggerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || a.client == nil || m.Workflow.IsUnknown() {
		return
	}
	key := m.Workflow.ValueString()
	wf, err := a.client.GetWorkflow(ctx, key)
	if err != nil {
		apiDiag(&resp.Diagnostics, path.Root("workflow"), key, err)
		return
	}
	if wf.Status != "active" {
		resp.Diagnostics.AddAttributeError(path.Root("workflow"), "Workflow not active",
			fmt.Sprintf("Workflow %q is %s; only active workflows accept triggers. Activate it in the Notifex console.", key, wf.Status))
	}
	if !m.Channels.IsNull() && !m.Channels.IsUnknown() {
		var chans []string
		resp.Diagnostics.Append(m.Channels.ElementsAs(ctx, &chans, false)...)
		for _, ch := range chans {
			if !slices.Contains(wf.Channels, ch) {
				resp.Diagnostics.AddAttributeError(path.Root("channels"), "Channel not in workflow",
					fmt.Sprintf("Workflow %q has no enabled %s action (it has: %s); channels can only narrow them.", key, ch, strings.Join(wf.Channels, ", ")))
			}
		}
	}
	if wf.PayloadSchema != nil && !m.Payload.IsUnknown() {
		raw := "{}"
		if !m.Payload.IsNull() {
			raw = m.Payload.ValueString()
		}
		if err := checkPayload(wf.PayloadSchema, raw); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("payload"), "Payload doesn't match the workflow's schema", err.Error())
		}
	}
}

func (a *triggerAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var m triggerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if a.client == nil {
		resp.Diagnostics.AddError("Notifex provider not configured", "Set base_url and api_key on the provider, or NOTIFEX_API_URL and NOTIFEX_API_KEY.")
		return
	}
	failOnError := m.FailOnError.ValueBool()
	problem := func(summary, detail string) {
		if failOnError {
			resp.Diagnostics.AddError(summary, detail)
		} else {
			resp.Diagnostics.AddWarning(summary, detail+" (fail_on_error is false, so the apply continues)")
		}
	}
	progress := func(format string, args ...any) {
		if resp.SendProgress != nil {
			resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf(format, args...)})
		}
	}

	in, diags := triggerInput(ctx, m)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	res, err := a.client.Trigger(ctx, in)
	if err != nil {
		var d diag.Diagnostics
		apiDiag(&d, path.Root("workflow"), in.Workflow, err)
		for _, x := range d {
			problem(x.Summary(), x.Detail())
		}
		return
	}
	rejected := res.Rejected()
	progress("notifex: run %s %s: %d notification(s), %d rejected", res.RunID, res.Status, len(res.Notifications), len(rejected))
	for _, n := range rejected {
		problem("Notification rejected", fmt.Sprintf("%s notification to %q in run %s: %s (%s)", n.Channel, n.RecipientRef, res.RunID, n.Error.Code, n.Error.Message))
	}

	waitFor := m.WaitFor.ValueString()
	if waitFor == "" || waitFor == "accepted" || len(rejected) == len(res.Notifications) {
		return
	}
	timeout := defaultWaitTimeout
	if v := m.WaitTimeout.ValueString(); v != "" {
		timeout, _ = time.ParseDuration(v) // validated in ValidateConfig
	}
	a.wait(ctx, res, waitFor, timeout, problem, progress)
}

// wait polls the run until every accepted notification reached waitFor or
// failed, or the timeout passes.
func (a *triggerAction) wait(ctx context.Context, res *notifex.TriggerResult, waitFor string, timeout time.Duration,
	problem func(string, string), progress func(string, ...any)) {
	reached := map[string][]string{"sent": {"sent", "delivered", "sent_unconfirmed"}, "delivered": {"delivered"}}[waitFor]
	failed := []string{"failed", "expired", "suppressed", "canceled"}
	deadline := time.Now().Add(timeout)
	for {
		run, err := a.client.GetRun(ctx, res.RunID)
		if err != nil {
			problem("Couldn't follow the run", fmt.Sprintf("run %s: %v", res.RunID, err))
			return
		}
		pending := 0
		var bad []string
		for _, n := range run.Notifications {
			switch {
			case slices.Contains(reached, n.Status):
			case slices.Contains(failed, n.Status):
				if n.Error == nil || !isRejectedAtAccept(res, n.ID) {
					bad = append(bad, fmt.Sprintf("%s to %q: %s", n.Channel, n.RecipientRef, n.Status))
				}
			default:
				pending++
			}
		}
		if pending == 0 {
			for _, b := range bad {
				problem("Notification not "+waitFor, fmt.Sprintf("run %s: %s", res.RunID, b))
			}
			progress("notifex: run %s: notifications %s", res.RunID, waitFor)
			return
		}
		if time.Now().After(deadline) {
			problem("Timed out waiting for notifications", fmt.Sprintf("run %s: %d notification(s) not %s after %s", res.RunID, pending, waitFor, timeout))
			return
		}
		progress("notifex: run %s: waiting for %d notification(s) to be %s", res.RunID, pending, waitFor)
		select {
		case <-ctx.Done():
			problem("Stopped waiting for notifications", ctx.Err().Error())
			return
		case <-time.After(a.poll):
		}
	}
}

func isRejectedAtAccept(res *notifex.TriggerResult, id string) bool {
	for _, n := range res.Rejected() {
		if n.ID == id {
			return true
		}
	}
	return false
}

// triggerInput builds the SDK input, with the derived idempotency key.
func triggerInput(ctx context.Context, m triggerModel) (notifex.TriggerInput, diag.Diagnostics) {
	var diags diag.Diagnostics
	in := notifex.TriggerInput{Workflow: m.Workflow.ValueString()}
	for _, r := range m.Recipients {
		rec := notifex.Recipient{ID: r.ID.ValueString(), Email: r.Email.ValueString(), Phone: r.Phone.ValueString(),
			WhatsApp: r.WhatsApp.ValueString(), SlackUser: r.SlackUser.ValueString(), Locale: r.Locale.ValueString(), Timezone: r.Timezone.ValueString()}
		if !r.PushTokens.IsNull() {
			diags.Append(r.PushTokens.ElementsAs(ctx, &rec.PushTokens, false)...)
		}
		in.Recipients = append(in.Recipients, rec)
	}
	if !m.Payload.IsNull() {
		p, err := parsePayload(m.Payload.ValueString())
		if err != nil {
			diags.AddAttributeError(path.Root("payload"), "Invalid payload", err.Error())
			return in, diags
		}
		in.Payload = p
	}
	if !m.Channels.IsNull() {
		diags.Append(m.Channels.ElementsAs(ctx, &in.Channels, false)...)
	}
	in.IdempotencyKey = m.IdempotencyKey.ValueString()
	if in.IdempotencyKey == "" {
		in.IdempotencyKey = deriveKey(in)
	}
	return in, diags
}

// deriveKey is a stable key for a trigger: the same workflow, recipients,
// payload and channels give the same key (channel order doesn't matter), so
// an identical apply within the API's 24-hour window doesn't send twice.
func deriveKey(in notifex.TriggerInput) string {
	chans := slices.Clone(in.Channels)
	slices.Sort(chans)
	canon, _ := json.Marshal(struct { //nolint:errchkjson // plain strings, maps and slices always marshal
		Workflow   string              `json:"w"`
		Recipients []notifex.Recipient `json:"r"`
		Payload    map[string]any      `json:"p"`
		Channels   []string            `json:"c"`
	}{in.Workflow, in.Recipients, in.Payload, chans})
	sum := sha256.Sum256(canon)
	return "tf:" + hex.EncodeToString(sum[:])
}

func parsePayload(raw string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var p map[string]any
	if err := dec.Decode(&p); err != nil || p == nil {
		return nil, fmt.Errorf("payload must be a JSON object, for example jsonencode({ service = \"api\" })")
	}
	if dec.More() {
		return nil, fmt.Errorf("payload must be a single JSON object")
	}
	return p, nil
}

// checkPayload validates the payload against the workflow's JSON Schema,
// as the API does (no remote references).
func checkPayload(schemaDoc map[string]any, raw string) error {
	b, err := json.Marshal(schemaDoc)
	if err != nil {
		return fmt.Errorf("unreadable schema: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("unreadable schema: %w", err)
	}
	c := jsonschema.NewCompiler()
	// A fixed URN, so nothing resolves against the local directory.
	if err := c.AddResource("urn:notifex:payload-schema", doc); err != nil {
		return fmt.Errorf("unreadable schema: %w", err)
	}
	sch, err := c.Compile("urn:notifex:payload-schema")
	if err != nil {
		return fmt.Errorf("unreadable schema: %w", err)
	}
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	if err != nil {
		return fmt.Errorf("payload isn't JSON: %w", err)
	}
	if err := sch.Validate(v); err != nil {
		// Keep the "- at '/path': problem" lines; drop the schema location.
		var lines []string
		for _, l := range strings.Split(err.Error(), "\n") {
			if l = strings.TrimSpace(l); strings.HasPrefix(l, "- at ") {
				lines = append(lines, l)
			}
		}
		if len(lines) == 0 {
			return fmt.Errorf("%w", err)
		}
		return fmt.Errorf("%s", strings.Join(lines, "\n"))
	}
	return nil
}
