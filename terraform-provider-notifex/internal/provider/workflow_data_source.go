package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	notifex "github.com/ticatwolves/notifex/sdk/go"
)

var _ datasource.DataSourceWithConfigure = (*workflowDataSource)(nil)

func newWorkflowDataSource() datasource.DataSource { return &workflowDataSource{} }

type workflowDataSource struct{ client *notifex.Client }

type workflowModel struct {
	Key                types.String `tfsdk:"key"`
	Name               types.String `tfsdk:"name"`
	Description        types.String `tfsdk:"description"`
	Status             types.String `tfsdk:"status"`
	Channels           types.List   `tfsdk:"channels"`
	PayloadSchema      types.String `tfsdk:"payload_schema"`
	ExposedToTerraform types.Bool   `tfsdk:"exposed_to_terraform"`
}

func (d *workflowDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workflow"
}

func (d *workflowDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads a workflow of the API key's application, so a plan fails early on a wrong key, a workflow " +
			"not exposed to Terraform, or one that isn't active.",
		Attributes: map[string]schema.Attribute{
			"key":                  schema.StringAttribute{Required: true, Description: "The workflow's key, as used in triggers."},
			"name":                 schema.StringAttribute{Computed: true},
			"description":          schema.StringAttribute{Computed: true},
			"status":               schema.StringAttribute{Computed: true, Description: "draft, active or archived. Only active workflows accept triggers."},
			"channels":             schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Channels of the workflow's enabled actions."},
			"payload_schema":       schema.StringAttribute{Computed: true, Description: "The payload's JSON Schema as JSON, or empty when the workflow has none."},
			"exposed_to_terraform": schema.BoolAttribute{Computed: true},
		},
	}
}

func (d *workflowDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if c, ok := req.ProviderData.(*notifex.Client); ok {
		d.client = c
	}
}

func (d *workflowDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m workflowModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if d.client == nil {
		resp.Diagnostics.AddError("Notifex provider not configured", "Set base_url and api_key on the provider, or NOTIFEX_API_URL and NOTIFEX_API_KEY.")
		return
	}
	wf, err := d.client.GetWorkflow(ctx, m.Key.ValueString())
	if err != nil {
		apiDiag(&resp.Diagnostics, path.Root("key"), m.Key.ValueString(), err)
		return
	}
	schemaJSON := ""
	if wf.PayloadSchema != nil {
		b, err := json.Marshal(wf.PayloadSchema)
		if err != nil {
			resp.Diagnostics.AddError("Unreadable payload schema", err.Error())
			return
		}
		schemaJSON = string(b)
	}
	channels, diags := types.ListValueFrom(ctx, types.StringType, wf.Channels)
	resp.Diagnostics.Append(diags...)
	m.Name, m.Description, m.Status = types.StringValue(wf.Name), types.StringValue(wf.Description), types.StringValue(wf.Status)
	m.Channels, m.PayloadSchema, m.ExposedToTerraform = channels, types.StringValue(schemaJSON), types.BoolValue(wf.ExposedToTerraform)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// apiDiag turns an SDK error into an actionable diagnostic.
func apiDiag(diags *diag.Diagnostics, at path.Path, workflow string, err error) {
	summary, detail := "Notifex request failed", err.Error() // the SDK's text already names the request id
	var apiErr *notifex.Error
	if errors.As(err, &apiErr) {
		tailored := true
		switch apiErr.Code {
		case notifex.CodeWorkflowNotFound:
			summary, detail = "Workflow not found", fmt.Sprintf("No workflow %q in the API key's application.", workflow)
		case notifex.CodeWorkflowNotExposed:
			summary = "Workflow not exposed to Terraform"
			detail = fmt.Sprintf("Workflow %q isn't exposed to Terraform. Expose it on its page in the Notifex console (Terraform access).", workflow)
		case notifex.CodeForbidden:
			summary = "Not allowed for this API key"
			detail = apiErr.Message
		case notifex.CodeUnauthenticated:
			summary, detail = "Notifex API key rejected", "Check api_key or NOTIFEX_API_KEY: it must be an active key."
		case notifex.CodeWorkflowNotActive:
			summary = "Workflow not active"
			detail = fmt.Sprintf("Workflow %q isn't active (it may have been deactivated since the plan). Activate it in the Notifex console.", workflow)
		default:
			tailored = false
		}
		if tailored && apiErr.RequestID != "" {
			detail += " (request " + apiErr.RequestID + ")"
		}
	}
	diags.AddAttributeError(at, summary, detail)
}
