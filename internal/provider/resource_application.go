package provider

import (
	"context"
	"fmt"
	"regexp"
	"sort"

	"github.com/authfi/terraform-provider-authfi/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/defaults"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = &ApplicationResource{}
	_ resource.ResourceWithConfigure      = &ApplicationResource{}
	_ resource.ResourceWithImportState    = &ApplicationResource{}
	_ resource.ResourceWithValidateConfig = &ApplicationResource{}
	_ resource.ResourceWithModifyPlan     = &ApplicationResource{}
)

const (
	minSecretLen = 43
	maxSecretLen = 128
)

var secretChars = regexp.MustCompile(`^[A-Za-z0-9\-._~]+$`)

// ApplicationResource manages an OAuth application.
type ApplicationResource struct {
	client *client.Client
}

// ApplicationResourceModel is the state of an application. It holds no secret: client_secret_wo is write-only and is never stored.
type ApplicationResourceModel struct {
	ID                           types.String `tfsdk:"id"`
	ClientID                     types.String `tfsdk:"client_id"`
	Name                         types.String `tfsdk:"name"`
	AppType                      types.String `tfsdk:"app_type"`
	CallbackURLs                 types.Set    `tfsdk:"callback_urls"`
	PKCERequired                 types.Bool   `tfsdk:"pkce_required"`
	AllowedScopes                types.Set    `tfsdk:"allowed_scopes"`
	GroupsClaim                  types.Bool   `tfsdk:"groups_claim"`
	IDTokenSignedResponseAlg     types.String `tfsdk:"id_token_signed_response_alg"`
	AccessTokenSignedResponseAlg types.String `tfsdk:"access_token_signed_response_alg"`
	AllowedGroupIDs              types.Set    `tfsdk:"allowed_group_ids"`
	ClientSecretWO               types.String `tfsdk:"client_secret_wo"`
	ClientSecretWOVersion        types.Int64  `tfsdk:"client_secret_wo_version"`
}

// NewApplicationResource returns the application resource.
func NewApplicationResource() resource.Resource { return &ApplicationResource{} }

// Metadata names the resource.
func (r *ApplicationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_application"
}

func emptySet() defaults.Set {
	return setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{}))
}

// Schema describes the resource.
func (r *ApplicationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages an OAuth application of your project. A secret is supplied through the write-only `client_secret_wo`, so it never enters the plan or the state.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "The application's id.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"client_id": schema.StringAttribute{
				Computed:      true,
				Description:   "The OAuth client ID.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{Required: true, Description: "The application's name."},
			"app_type": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString("web"),
				Description:   "`web`, `spa`, `native` or `m2m`. Default `web`. Changing it replaces the application.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"callback_urls": schema.SetAttribute{
				Optional: true, Computed: true, ElementType: types.StringType, Default: emptySet(),
				Description: "The redirect URIs the application may use.",
			},
			"pkce_required": schema.BoolAttribute{
				Optional: true, Computed: true,
				Description: "Require a PKCE challenge on every sign-in. Default `true` for `web`, `spa` and `native`, `false` for `m2m`.",
			},
			"allowed_scopes": schema.SetAttribute{
				Optional: true, Computed: true, ElementType: types.StringType, Default: emptySet(),
				Description: "The most scopes a sign-in may be granted, for example `openid profile email groups`. Empty keeps the project's default.",
			},
			"groups_claim": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(true),
				Description: "Whether the application's tokens carry the person's groups. Default `true`.",
			},
			"id_token_signed_response_alg": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("ES256"),
				Description: "The algorithm the ID token is signed with: `ES256` (default) or `RS256`.",
			},
			"access_token_signed_response_alg": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("ES256"),
				Description: "The algorithm the access token is signed with: `ES256` (default) or `RS256`.",
			},
			"allowed_group_ids": schema.SetAttribute{
				Optional: true, ElementType: types.StringType,
				Description: "The ids of the groups that may sign in to the application, for example from the `authfi_group` data source. " +
					"Left out, who may sign in is not managed by Terraform.",
			},
			"client_secret_wo": schema.StringAttribute{
				Optional: true, WriteOnly: true, Sensitive: true,
				Description: "The application's secret, required for `web` and `m2m`. Write-only: it is sent once and never stored. " +
					"Generate it with an ephemeral `random_password` (43 to 128 characters of letters, digits and `-._~`). Needs Terraform 1.11 or later.",
			},
			"client_secret_wo_version": schema.Int64Attribute{
				Optional:    true,
				Description: "Change this number to rotate the secret to the current value of `client_secret_wo`.",
			},
		},
	}
}

// Configure receives the provider's client.
func (r *ApplicationResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if c, ok := req.ProviderData.(*client.Client); ok {
		r.client = c
	}
}

func isConfidential(appType string) bool { return appType == "web" || appType == "m2m" }

// defaultPKCE is PKCE's default for an application type: on wherever a person signs in.
func defaultPKCE(appType string) bool { return appType != "m2m" }

func validAlg(a string) bool { return a == "ES256" || a == "RS256" }

// checkSecretShape explains why a secret cannot be used, never quoting it.
func checkSecretShape(s string) string {
	switch {
	case len(s) < minSecretLen:
		return fmt.Sprintf("client_secret_wo must be at least %d characters", minSecretLen)
	case len(s) > maxSecretLen:
		return fmt.Sprintf("client_secret_wo must be at most %d characters", maxSecretLen)
	case !secretChars.MatchString(s):
		return "client_secret_wo may hold only letters, digits and the characters - . _ ~"
	}
	return ""
}

// ValidateConfig checks the application before anything is planned.
func (r *ApplicationResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg ApplicationResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, a := range []struct {
		name string
		v    types.String
	}{{"id_token_signed_response_alg", cfg.IDTokenSignedResponseAlg}, {"access_token_signed_response_alg", cfg.AccessTokenSignedResponseAlg}} {
		if !a.v.IsNull() && !a.v.IsUnknown() && !validAlg(a.v.ValueString()) {
			resp.Diagnostics.AddAttributeError(path.Root(a.name), "Unsupported algorithm", a.name+" must be ES256 or RS256")
		}
	}
	appType := "web"
	if !cfg.AppType.IsNull() {
		if cfg.AppType.IsUnknown() {
			return
		}
		appType = cfg.AppType.ValueString()
	}
	if t := appType; t != "web" && t != "spa" && t != "native" && t != "m2m" {
		resp.Diagnostics.AddAttributeError(path.Root("app_type"), "Unsupported application type", "app_type must be web, spa, native or m2m")
		return
	}
	secretPath := path.Root("client_secret_wo")
	switch {
	case cfg.ClientSecretWO.IsNull() && isConfidential(appType):
		resp.Diagnostics.AddAttributeError(secretPath, "A secret is required",
			"A "+appType+" application is confidential and needs client_secret_wo. Generate it with an ephemeral random_password "+
				"and pass it here; it is write-only, so it never enters the plan or the state.")
	case !cfg.ClientSecretWO.IsNull() && !isConfidential(appType):
		resp.Diagnostics.AddAttributeError(secretPath, "A secret is not used", "A "+appType+" application has no secret; remove client_secret_wo.")
	case !cfg.ClientSecretWO.IsNull() && !cfg.ClientSecretWO.IsUnknown():
		if why := checkSecretShape(cfg.ClientSecretWO.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(secretPath, "The secret cannot be used", why)
		}
	}
}

// ModifyPlan resolves the PKCE default from the application type.
func (r *ApplicationResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var cfgPKCE types.Bool
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("pkce_required"), &cfgPKCE)...)
	var appType types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("app_type"), &appType)...)
	if resp.Diagnostics.HasError() || !cfgPKCE.IsNull() || appType.IsUnknown() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("pkce_required"), types.BoolValue(defaultPKCE(appType.ValueString())))...)
}

func setStrings(ctx context.Context, s types.Set) []string {
	out := []string{}
	if s.IsNull() || s.IsUnknown() {
		return out
	}
	s.ElementsAs(ctx, &out, false)
	sort.Strings(out)
	return out
}

func stringsSet(in []string) types.Set {
	vals := make([]attr.Value, 0, len(in))
	for _, s := range in {
		vals = append(vals, types.StringValue(s))
	}
	return types.SetValueMust(types.StringType, vals)
}

// applyServer copies what the server holds into the model. The secret is not among it.
func applyServer(m *ApplicationResourceModel, a *client.Application) {
	m.ID = types.StringValue(a.ID)
	m.ClientID = types.StringValue(a.ClientID)
	m.Name = types.StringValue(a.Name)
	m.AppType = types.StringValue(a.Type)
	m.CallbackURLs = stringsSet(a.RedirectURIs)
	m.PKCERequired = types.BoolValue(a.PKCERequired)
	m.AllowedScopes = stringsSet(a.AllowedScopes)
	m.GroupsClaim = types.BoolValue(a.GroupsClaim)
	m.IDTokenSignedResponseAlg = types.StringValue(a.IDTokenSignedResponseAlg)
	m.AccessTokenSignedResponseAlg = types.StringValue(a.AccessTokenSignedResponseAlg)
}

func (r *ApplicationResource) api() *client.API { return r.client.API }

// Create makes the application, then sets who may sign in. The state is saved as soon as the application exists.
func (r *ApplicationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan ApplicationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	var secret types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("client_secret_wo"), &secret)...)
	if resp.Diagnostics.HasError() {
		return
	}
	in := client.CreateApplicationRequest{
		Name: plan.Name.ValueString(), Type: plan.AppType.ValueString(),
		RedirectURIs: setStrings(ctx, plan.CallbackURLs), AllowedScopes: setStrings(ctx, plan.AllowedScopes),
		PKCERequired: plan.PKCERequired.ValueBool(), GroupsClaim: plan.GroupsClaim.ValueBool(),
		IDTokenSignedResponseAlg: plan.IDTokenSignedResponseAlg.ValueString(), AccessTokenSignedResponseAlg: plan.AccessTokenSignedResponseAlg.ValueString(),
	}
	if isConfidential(in.Type) {
		if secret.IsNull() || secret.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root("client_secret_wo"), "A secret is required", "Set client_secret_wo from an ephemeral random_password.")
			return
		}
		if why := checkSecretShape(secret.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("client_secret_wo"), "The secret cannot be used", why)
			return
		}
		in.ClientSecret = secret.ValueString()
	}
	app, err := r.api().CreateApplication(ctx, in)
	if err != nil {
		resp.Diagnostics.AddError("The application could not be created", err.Error())
		return
	}
	plan.ID = types.StringValue(app.ID)
	plan.ClientID = types.StringValue(app.ClientID)
	plan.ClientSecretWO = types.StringNull()
	if !plan.AllowedGroupIDs.IsNull() {
		r.setFirstAccessGroups(ctx, app.ID, &plan, resp)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// setFirstAccessGroups gives a new application its groups. With no group assignment an application is open to everyone in the
// project, so it is switched off first and on again only once the groups are set. A failure removes it, or leaves it off.
func (r *ApplicationResource) setFirstAccessGroups(ctx context.Context, id string, plan *ApplicationResourceModel, resp *resource.CreateResponse) {
	if err := r.switchApplication(ctx, id, false); err != nil {
		if delErr := r.api().DeleteApplication(ctx, id); delErr != nil {
			resp.Diagnostics.AddError("The groups that may sign in could not be set, and the new application could not be removed",
				fmt.Sprintf("Switching the application off failed: %s\n\nRemoving the application %s then failed: %s\n\n"+
					"The application is open to everyone in your project until you delete it (id %s).", err, id, delErr, id))
			resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
			return
		}
		resp.Diagnostics.AddError("The groups that may sign in could not be set", err.Error()+"\n\nThe new application was removed again.")
		return
	}
	if err := r.api().SetAccessGroups(ctx, id, setStrings(ctx, plan.AllowedGroupIDs)); err != nil {
		if delErr := r.api().DeleteApplication(ctx, id); delErr != nil {
			resp.Diagnostics.AddError("The groups that may sign in could not be set, and the new application could not be removed",
				fmt.Sprintf("Setting the groups failed: %s\n\nRemoving the application %s then failed: %s\n\n"+
					"The application is switched off, so nobody can sign in to it (id %s).", err, id, delErr, id))
			resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
			return
		}
		resp.Diagnostics.AddError("The groups that may sign in could not be set", err.Error()+"\n\nThe new application was removed again.")
		return
	}
	if err := r.switchApplication(ctx, id, true); err != nil {
		resp.Diagnostics.AddError("The application could not be switched on",
			fmt.Sprintf("%s\n\nThe groups are set. The application is switched off, so nobody can sign in to it (id %s).", err, id))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *ApplicationResource) switchApplication(ctx context.Context, id string, on bool) error {
	_, err := r.api().UpdateApplication(ctx, id, client.UpdateApplicationRequest{IsActive: &on})
	return err
}

// Read reconciles every managed field with the server and drops the resource when the application is gone.
func (r *ApplicationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state ApplicationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	app, err := r.api().GetApplication(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("The application could not be read", err.Error())
		return
	}
	if app == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	applyServer(&state, app)
	if !state.AllowedGroupIDs.IsNull() {
		ids, err := r.api().AccessGroups(ctx, app.ID)
		if err != nil {
			resp.Diagnostics.AddError("The groups that may sign in could not be read", err.Error())
			return
		}
		state.AllowedGroupIDs = stringsSet(ids)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update changes only what differs, rotates the secret when its version changed, and reconciles the groups.
func (r *ApplicationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state ApplicationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	var secret types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("client_secret_wo"), &secret)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	plan.ID, plan.ClientID, plan.ClientSecretWO = state.ID, state.ClientID, types.StringNull()

	rotate := !plan.ClientSecretWOVersion.Equal(state.ClientSecretWOVersion)
	if rotate {
		if secret.IsNull() || secret.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root("client_secret_wo"), "A secret is required",
				"client_secret_wo_version changed, so client_secret_wo must hold the new secret.")
			return
		}
		if why := checkSecretShape(secret.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("client_secret_wo"), "The secret cannot be used", why)
			return
		}
	}

	// cur is what the server holds as each step succeeds, so a failure saves the truth and never a half-applied plan.
	cur := state
	fail := func(summary string, err error) {
		resp.Diagnostics.AddError(summary, err.Error())
		resp.Diagnostics.Append(resp.State.Set(ctx, &cur)...)
	}

	if !plan.AllowedGroupIDs.IsNull() && !plan.AllowedGroupIDs.Equal(state.AllowedGroupIDs) {
		if err := r.api().SetAccessGroups(ctx, id, setStrings(ctx, plan.AllowedGroupIDs)); err != nil {
			fail("The groups that may sign in could not be set", err)
			return
		}
		cur.AllowedGroupIDs = plan.AllowedGroupIDs
	}

	var patch client.UpdateApplicationRequest
	changed := false
	if !plan.Name.Equal(state.Name) {
		v := plan.Name.ValueString()
		patch.Name, changed = &v, true
	}
	if !plan.CallbackURLs.Equal(state.CallbackURLs) {
		v := setStrings(ctx, plan.CallbackURLs)
		patch.RedirectURIs, changed = &v, true
	}
	if !plan.AllowedScopes.Equal(state.AllowedScopes) {
		v := setStrings(ctx, plan.AllowedScopes)
		patch.AllowedScopes, changed = &v, true
	}
	if !plan.PKCERequired.Equal(state.PKCERequired) {
		v := plan.PKCERequired.ValueBool()
		patch.PKCERequired, changed = &v, true
	}
	if !plan.GroupsClaim.Equal(state.GroupsClaim) {
		v := plan.GroupsClaim.ValueBool()
		patch.GroupsClaim, changed = &v, true
	}
	if !plan.IDTokenSignedResponseAlg.Equal(state.IDTokenSignedResponseAlg) {
		v := plan.IDTokenSignedResponseAlg.ValueString()
		patch.IDTokenSignedResponseAlg, changed = &v, true
	}
	if !plan.AccessTokenSignedResponseAlg.Equal(state.AccessTokenSignedResponseAlg) {
		v := plan.AccessTokenSignedResponseAlg.ValueString()
		patch.AccessTokenSignedResponseAlg, changed = &v, true
	}
	if changed {
		if _, err := r.api().UpdateApplication(ctx, id, patch); err != nil {
			fail("The application could not be updated", err)
			return
		}
		cur.Name, cur.CallbackURLs, cur.AllowedScopes, cur.PKCERequired, cur.GroupsClaim =
			plan.Name, plan.CallbackURLs, plan.AllowedScopes, plan.PKCERequired, plan.GroupsClaim
		cur.IDTokenSignedResponseAlg, cur.AccessTokenSignedResponseAlg = plan.IDTokenSignedResponseAlg, plan.AccessTokenSignedResponseAlg
	}
	if rotate {
		if err := r.api().RotateSecret(ctx, id, secret.ValueString()); err != nil {
			fail("The secret could not be rotated", err)
			return
		}
		cur.ClientSecretWOVersion = plan.ClientSecretWOVersion
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete removes the application.
func (r *ApplicationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.api().DeleteApplication(ctx, id.ValueString()); err != nil {
		resp.Diagnostics.AddError("The application could not be deleted", err.Error())
	}
}

// ImportState imports an application by its id.
func (r *ApplicationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
