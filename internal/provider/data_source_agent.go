package provider

import (
	"context"

	"github.com/authfi/terraform-provider-authfi/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &AgentDataSource{}

// AgentDataSource reads an agent of the project by its id.
type AgentDataSource struct {
	client *client.Client
}

// AgentDataSourceModel is the data source's configuration and result.
type AgentDataSourceModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	Type             types.String `tfsdk:"type"`
	Status           types.String `tfsdk:"status"`
	ApprovalGroupID  types.String `tfsdk:"approval_group_id"`
	Framework        types.String `tfsdk:"framework"`
	FrameworkVersion types.String `tfsdk:"framework_version"`
	Description      types.String `tfsdk:"description"`
	CreatedBy        types.String `tfsdk:"created_by"`
}

// NewAgentDataSource returns the agent data source.
func NewAgentDataSource() datasource.DataSource { return &AgentDataSource{} }

// Metadata names the data source.
func (d *AgentDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_agent"
}

// Schema describes the data source.
func (d *AgentDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	ro := func(desc string) schema.Attribute { return schema.StringAttribute{Computed: true, Description: desc} }
	resp.Schema = schema.Schema{
		Description: "Reads an agent of your project by its id.",
		Attributes: map[string]schema.Attribute{
			"id":                schema.StringAttribute{Required: true, Description: "The agent's id, beginning `agt_`."},
			"name":              ro("The agent's name."),
			"type":              ro("The kind of agent."),
			"status":            ro("Whether the agent may sign in: `active`, `stopped`, `suspended` or `revoked`."),
			"approval_group_id": ro("The id of the group accountable for the agent."),
			"framework":         ro("The framework the agent is built with."),
			"framework_version": ro("The version of the framework."),
			"description":       ro("What the agent does."),
			"created_by":        ro("Who registered the agent."),
		},
	}
}

// Configure receives the provider's client.
func (d *AgentDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if c, ok := req.ProviderData.(*client.Client); ok {
		d.client = c
	}
}

// Read finds the agent; a missing one fails.
func (d *AgentDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg AgentDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := d.client.API.GetAgent(ctx, cfg.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("The agent could not be read", err.Error())
		return
	}
	if a == nil {
		resp.Diagnostics.AddError("The agent was not found", "No agent has the id "+cfg.ID.ValueString()+" in this project.")
		return
	}
	cfg.Name, cfg.Type, cfg.Status = types.StringValue(a.Name), types.StringValue(a.Type), types.StringValue(a.Status)
	cfg.ApprovalGroupID = types.StringValue(a.ApprovalGroupID)
	cfg.Framework, cfg.FrameworkVersion, cfg.Description = nullIfEmpty(a.Framework), nullIfEmpty(a.FrameworkVersion), nullIfEmpty(a.Description)
	cfg.CreatedBy = types.StringValue(a.CreatedBy)
	resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
}
