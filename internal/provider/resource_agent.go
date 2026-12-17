package provider

import (
	"context"
	"strings"

	"github.com/authfi/terraform-provider-authfi/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = &AgentResource{}
	_ resource.ResourceWithConfigure      = &AgentResource{}
	_ resource.ResourceWithImportState    = &AgentResource{}
	_ resource.ResourceWithValidateConfig = &AgentResource{}
)

const (
	agentTypeAutonomous = "autonomous"
	bindingKindOIDC     = "oidc"

	codeForbidden        = "forbidden"
	codeNeedsApproval    = "plan_approval_required"
	codeNotCreator       = "automation_not_creator"
	messageNeedsApproval = "This project holds changes from Terraform until its 'Changes from Terraform' setting is on. " +
		"Ask a project admin to enable it, or make this change in the console."
	deleteNeedsApproval = "This project does not let Terraform delete agents. Ask a project admin to enable 'Changes from Terraform', " +
		"or remove the agent in the console."
	deleteNotCreatorMessage = "Terraform can delete only agents that Terraform registered. Remove this agent in the console."
)

// refusalMessage words a 403 for a customer, by the code the server answers with. It returns "" for an answer it has no words for.
func refusalMessage(err error, verb string) string {
	code, forbidden := client.Forbidden(err)
	if !forbidden {
		return ""
	}
	switch strings.ToLower(code) {
	case codeForbidden:
		return "The identity Terraform signs in as may not " + verb + " agents. Give it permission to manage agents, then run Terraform again."
	case codeNeedsApproval:
		if verb == "delete" {
			return deleteNeedsApproval
		}
		return messageNeedsApproval
	case codeNotCreator:
		return deleteNotCreatorMessage
	}
	return ""
}

var bindingAttrTypes = map[string]attr.Type{
	"kind":           types.StringType,
	"oidc_issuer_id": types.StringType,
	"oidc_subject":   types.StringType,
	"oidc_claims":    types.MapType{ElemType: types.StringType},
}

// bindingModel is the configuration of the binding block.
type bindingModel struct {
	Kind         types.String `tfsdk:"kind"`
	OIDCIssuerID types.String `tfsdk:"oidc_issuer_id"`
	OIDCSubject  types.String `tfsdk:"oidc_subject"`
	OIDCClaims   types.Map    `tfsdk:"oidc_claims"`
}

// AgentResource manages an agent.
type AgentResource struct {
	client *client.Client
}

// AgentResourceModel is the state of an agent. It holds no secret and no key: the agent signs in as the workload its binding names.
type AgentResourceModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	Type             types.String `tfsdk:"type"`
	ApprovalGroupID  types.String `tfsdk:"approval_group_id"`
	Framework        types.String `tfsdk:"framework"`
	FrameworkVersion types.String `tfsdk:"framework_version"`
	Description      types.String `tfsdk:"description"`
	Binding          types.Object `tfsdk:"binding"`
	CreatedBy        types.String `tfsdk:"created_by"`
}

// NewAgentResource returns the agent resource.
func NewAgentResource() resource.Resource { return &AgentResource{} }

// Metadata names the resource.
func (r *AgentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_agent"
}

func replaceString() []planmodifier.String {
	return []planmodifier.String{stringplanmodifier.RequiresReplace()}
}

// Schema describes the resource.
func (r *AgentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Registers an agent in your project. An agent bound to a workload signs in as that workload, so it has no secret and no key to manage. " +
			"Changing any setting replaces the agent.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, Description: "The agent's id, beginning `agt_`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required: true, Description: "The agent's name. Changing it replaces the agent.", PlanModifiers: replaceString(),
			},
			"type": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString(agentTypeAutonomous),
				Description:   "The kind of agent: `autonomous`, the default.",
				PlanModifiers: replaceString(),
			},
			"approval_group_id": schema.StringAttribute{
				Required: true, PlanModifiers: replaceString(),
				Description: "The id of the group accountable for the agent and answerable for its approvals, for example from the `authfi_group` data source. " +
					"Changing it replaces the agent.",
			},
			"framework": schema.StringAttribute{
				Optional: true, PlanModifiers: replaceString(),
				Description: "The framework the agent is built with, for example `langgraph`.",
			},
			"framework_version": schema.StringAttribute{
				Optional: true, PlanModifiers: replaceString(),
				Description: "The version of the framework.",
			},
			"description": schema.StringAttribute{
				Optional: true, PlanModifiers: replaceString(),
				Description: "What the agent does, at most 500 characters.",
			},
			"created_by": schema.StringAttribute{
				Computed: true, Description: "Who registered the agent.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
		Blocks: map[string]schema.Block{
			"binding": schema.SingleNestedBlock{
				Description: "Binds the agent to the workload it runs as. The agent signs in by proving that workload.",
				PlanModifiers: []planmodifier.Object{objectplanmodifier.RequiresReplaceIf(
					func(_ context.Context, req planmodifier.ObjectRequest, resp *objectplanmodifier.RequiresReplaceIfFuncResponse) {
						// An imported agent has no binding in state: the first one in the configuration is recorded, not a change to replace.
						resp.RequiresReplace = !req.StateValue.IsNull()
					}, "Changing the binding replaces the agent.", "Changing the binding replaces the agent.")},
				Attributes: map[string]schema.Attribute{
					"kind": schema.StringAttribute{Required: true, Description: "The kind of workload identity: `oidc`."},
					"oidc_issuer_id": schema.StringAttribute{
						Required:    true,
						Description: "The id of a trusted OIDC issuer of the project, for example the one for GitHub Actions. Find it among the trusted sign-in sources of your project in the console.",
					},
					"oidc_subject": schema.StringAttribute{
						Required: true,
						Description: "The exact subject the workload's token carries, for example `repo:acme/deploy:ref:refs/heads/main`. " +
							"It may end in one `*` to match a prefix.",
					},
					"oidc_claims": schema.MapAttribute{
						Optional: true, ElementType: types.StringType,
						Description: "Further claims the workload's token must carry, each matched exactly.",
					},
				},
			},
		},
	}
}

// Configure receives the provider's client.
func (r *AgentResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if c, ok := req.ProviderData.(*client.Client); ok {
		r.client = c
	}
}

func (r *AgentResource) api() *client.API { return r.client.API }

// ValidateConfig checks the agent before anything is planned.
func (r *AgentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg AgentResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !cfg.Type.IsNull() && !cfg.Type.IsUnknown() && cfg.Type.ValueString() != agentTypeAutonomous {
		resp.Diagnostics.AddAttributeError(path.Root("type"), "Unsupported agent type", "type must be autonomous")
	}
	if !cfg.Description.IsNull() && !cfg.Description.IsUnknown() && len([]rune(cfg.Description.ValueString())) > 500 {
		resp.Diagnostics.AddAttributeError(path.Root("description"), "The description is too long", "description may be at most 500 characters")
	}
	if cfg.Binding.IsNull() || cfg.Binding.IsUnknown() {
		return
	}
	var b bindingModel
	resp.Diagnostics.Append(cfg.Binding.As(ctx, &b, objectAsOptions)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !b.Kind.IsUnknown() && b.Kind.ValueString() != bindingKindOIDC {
		resp.Diagnostics.AddAttributeError(path.Root("binding").AtName("kind"), "Unsupported binding kind", "kind must be oidc")
	}
}

func (m AgentResourceModel) bindingRequest(ctx context.Context) (*client.AgentBinding, error) {
	if m.Binding.IsNull() || m.Binding.IsUnknown() {
		return nil, nil
	}
	var b bindingModel
	if d := m.Binding.As(ctx, &b, objectAsOptions); d.HasError() {
		return nil, errBinding
	}
	out := &client.AgentBinding{Kind: b.Kind.ValueString(), OIDCIssuerID: b.OIDCIssuerID.ValueString(), OIDCSubject: b.OIDCSubject.ValueString()}
	if !b.OIDCClaims.IsNull() && !b.OIDCClaims.IsUnknown() {
		out.OIDCClaims = map[string]string{}
		b.OIDCClaims.ElementsAs(ctx, &out.OIDCClaims, false)
	}
	return out, nil
}

func nullIfEmpty(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

// applyAgent copies what the server holds into the model. The binding is kept as configured: the server answers with the workload, not the rule.
func applyAgent(m *AgentResourceModel, a *client.Agent) {
	m.ID = types.StringValue(a.AgentID)
	m.Name = types.StringValue(a.Name)
	m.Type = types.StringValue(a.Type)
	m.ApprovalGroupID = types.StringValue(a.ApprovalGroupID)
	m.Framework = nullIfEmpty(a.Framework)
	m.FrameworkVersion = nullIfEmpty(a.FrameworkVersion)
	m.Description = nullIfEmpty(a.Description)
	m.CreatedBy = types.StringValue(a.CreatedBy)
}

// Create registers the agent and records who registered it.
func (r *AgentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan AgentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	binding, err := plan.bindingRequest(ctx)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("binding"), "The binding could not be read", err.Error())
		return
	}
	id, err := r.api().RegisterAgent(ctx, client.RegisterAgentRequest{
		Name: plan.Name.ValueString(), Type: plan.Type.ValueString(), ApprovalGroupID: plan.ApprovalGroupID.ValueString(),
		Framework: plan.Framework.ValueString(), FrameworkVersion: plan.FrameworkVersion.ValueString(),
		Description: plan.Description.ValueString(), Binding: binding,
	})
	if err != nil {
		msg := err.Error()
		if m := refusalMessage(err, "register"); m != "" {
			msg = m
		}
		resp.Diagnostics.AddError("The agent could not be registered", msg)
		return
	}
	plan.ID = types.StringValue(id)
	plan.CreatedBy = types.StringValue("")
	if a, err := r.api().GetAgent(ctx, id); err != nil || a == nil {
		resp.Diagnostics.AddWarning("The new agent could not be read back",
			"The agent "+id+" was registered. Who registered it is filled in at the next refresh.")
	} else {
		plan.CreatedBy = types.StringValue(a.CreatedBy)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Read reconciles the agent with the server and drops it from the state when it is gone.
func (r *AgentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state AgentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.api().GetAgent(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("The agent could not be read", err.Error())
		return
	}
	if a == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	applyAgent(&state, a)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update records the binding of an imported agent. Every other change replaces the agent, so nothing is sent to the server.
func (r *AgentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan AgentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete removes the agent.
func (r *AgentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.api().DeleteAgent(ctx, id.ValueString())
	if err == nil {
		return
	}
	if m := refusalMessage(err, "delete"); m != "" {
		resp.Diagnostics.AddError("The agent could not be deleted", m)
		return
	}
	resp.Diagnostics.AddError("The agent could not be deleted", err.Error())
}

// ImportState imports an agent by its id.
func (r *AgentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
