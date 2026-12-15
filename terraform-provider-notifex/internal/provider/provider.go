// Package provider implements the Notifex Terraform provider (ADR-018 §1):
// the notifex_workflow data source and the notifex_trigger_workflow action.
// Configuration lives in the Notifex console; nothing here creates or edits it.
package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	notifex "github.com/ticatwolves/notifex/sdk/go"
)

// Version is the provider version, sent as Notifex-Client: terraform/<Version>.
const Version = "0.1.0"

var (
	_ provider.Provider            = (*notifexProvider)(nil)
	_ provider.ProviderWithActions = (*notifexProvider)(nil)
)

type notifexProvider struct{ version string }

// New returns the provider factory.
func New(version string) func() provider.Provider {
	return func() provider.Provider { return &notifexProvider{version: version} }
}

type providerModel struct {
	BaseURL types.String `tfsdk:"base_url"`
	APIKey  types.String `tfsdk:"api_key"`
}

func (p *notifexProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "notifex"
	resp.Version = p.version
}

func (p *notifexProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Trigger Notifex workflows from Terraform and read them. All configuration (workflows, templates, " +
			"credentials, policy) lives in the Notifex console; this provider never changes it.",
		Attributes: map[string]schema.Attribute{
			"base_url": schema.StringAttribute{
				Optional:    true,
				Description: "The Notifex API URL (https; http only for localhost). Default: $NOTIFEX_API_URL.",
			},
			"api_key": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				Description: "A Notifex API key of kind \"terraform\": it reaches only workflows exposed to Terraform in the " +
					"console. Default: $NOTIFEX_API_KEY. Prefer the environment variable over writing the key in configuration.",
			},
		},
	}
}

func (p *notifexProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.BaseURL.IsUnknown() || cfg.APIKey.IsUnknown() {
		resp.Diagnostics.AddError("Notifex provider configured with unknown values",
			"base_url and api_key must be known at plan time.")
		return
	}
	baseURL, key := cfg.BaseURL.ValueString(), cfg.APIKey.ValueString()
	if baseURL == "" {
		baseURL = os.Getenv(notifex.EnvBaseURL)
	}
	if key == "" {
		key = os.Getenv(notifex.EnvAPIKey)
	}
	client, err := notifex.New(notifex.WithBaseURL(baseURL), notifex.WithAPIKey(key), notifex.WithClientName("terraform/"+p.version))
	if err != nil {
		// The SDK's messages never contain the key.
		resp.Diagnostics.AddError("Invalid Notifex provider configuration", err.Error())
		return
	}
	resp.DataSourceData = client
	resp.ActionData = client
}

func (p *notifexProvider) Resources(context.Context) []func() resource.Resource { return nil }

func (p *notifexProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{newWorkflowDataSource}
}

func (p *notifexProvider) Actions(context.Context) []func() action.Action {
	return []func() action.Action{newTriggerAction}
}
