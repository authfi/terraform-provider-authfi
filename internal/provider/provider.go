package provider

import (
	"context"
	"errors"
	"os"

	"github.com/authfi/terraform-provider-authfi/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ provider.Provider = &AuthFIProvider{}

// AuthFIProvider is the AuthFI Terraform provider.
type AuthFIProvider struct {
	version string
}

// AuthFIProviderModel is the provider block. It holds no credential: the provider signs in with the CI job's own token.
type AuthFIProviderModel struct {
	Project       types.String `tfsdk:"project"`
	Environment   types.String `tfsdk:"environment"`
	Endpoint      types.String `tfsdk:"endpoint"`
	ClientID      types.String `tfsdk:"client_id"`
	Auth          types.String `tfsdk:"auth"`
	OIDCTokenFile types.String `tfsdk:"oidc_token_file"`
}

// New returns the provider factory.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &AuthFIProvider{version: version}
	}
}

// Metadata names the provider.
func (p *AuthFIProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "authfi"
	resp.Version = p.version
}

// Schema describes the provider block.
func (p *AuthFIProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The AuthFI provider manages your project's applications and who may sign in to them. It signs in without a key: " +
			"run Terraform in GitHub Actions with `permissions: id-token: write`.",
		Attributes: map[string]schema.Attribute{
			"project": schema.StringAttribute{
				Optional:    true,
				Description: "Your project's slug, for example `acme`. Can also be set with AUTHFI_PROJECT.",
			},
			"environment": schema.StringAttribute{
				Optional:    true,
				Description: "`prod` (https://<project>.authfi.io) or `np` (https://<project>.np.authfi.io). Default `prod`. Can also be set with AUTHFI_ENVIRONMENT.",
			},
			"endpoint": schema.StringAttribute{
				Optional:    true,
				Description: "The https origin of your project, used instead of project and environment, for example a custom domain. Can also be set with AUTHFI_ENDPOINT.",
			},
			"client_id": schema.StringAttribute{
				Optional:    true,
				Description: "The client ID of the application your CI job signs in as. It is an identifier, not a secret. Can also be set with AUTHFI_CLIENT_ID.",
			},
			"auth": schema.StringAttribute{
				Optional:    true,
				Description: "`auto` (default) or `oidc`: sign in with the CI job's OIDC token.",
			},
			"oidc_token_file": schema.StringAttribute{
				Optional: true,
				Description: "Path of a file holding the CI job's OIDC token. Can also be set with AUTHFI_OIDC_TOKEN_FILE. " +
					"Without it the token is read from AUTHFI_OIDC_TOKEN or requested from GitHub Actions.",
			},
		},
	}
}

// keyEnvError refuses the old key-based variables with the way to sign in instead.
func keyEnvError(getenv func(string) string) error {
	if getenv("AUTHFI_API_KEY") != "" || getenv("AUTHFI_TENANT") != "" {
		return errors.New("API keys are not used. " + client.KeylessGuidance +
			" Remove AUTHFI_API_KEY and AUTHFI_TENANT, and set the project with AUTHFI_PROJECT.")
	}
	return nil
}

func pick(v types.String, getenv func(string) string, env string) string {
	if !v.IsNull() && !v.IsUnknown() {
		return v.ValueString()
	}
	return getenv(env)
}

// buildClient turns the provider block and the environment into the client every resource uses.
func buildClient(cfg AuthFIProviderModel, getenv func(string) string, version string) (*client.Client, error) {
	if err := keyEnvError(getenv); err != nil {
		return nil, err
	}
	for _, v := range []types.String{cfg.Project, cfg.Environment, cfg.Endpoint, cfg.ClientID, cfg.Auth, cfg.OIDCTokenFile} {
		if v.IsUnknown() {
			return nil, errors.New("the provider settings must be known when Terraform starts; set them from variables or the environment")
		}
	}
	project := pick(cfg.Project, getenv, "AUTHFI_PROJECT")
	origin, err := client.ResolveOrigin(project, pick(cfg.Environment, getenv, "AUTHFI_ENVIRONMENT"), pick(cfg.Endpoint, getenv, "AUTHFI_ENDPOINT"))
	if err != nil {
		return nil, err
	}
	clientID := pick(cfg.ClientID, getenv, "AUTHFI_CLIENT_ID")
	if clientID == "" {
		return nil, errors.New("set client_id (or AUTHFI_CLIENT_ID) to the client ID of the application your CI job signs in as")
	}
	if a := cfg.Auth.ValueString(); a != "" && a != "auto" && a != "oidc" {
		return nil, errors.New(`auth must be "auto" or "oidc"`)
	}
	hc := client.NewHTTPClient()
	src, err := client.NewOIDCSource(cfg.OIDCTokenFile.ValueString(), origin, getenv, hc)
	if err != nil {
		return nil, err
	}
	api := client.NewAPI(client.Config{Origin: origin, Project: project, ClientID: clientID, Version: version, OIDC: src, HTTP: hc})
	return client.NewManagement(api), nil
}

// Configure signs the provider in lazily: nothing is exchanged until the first call that needs the API.
func (p *AuthFIProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config AuthFIProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	c, err := buildClient(config, os.Getenv, p.version)
	if err != nil {
		resp.Diagnostics.AddError("The AuthFI provider could not be configured", err.Error())
		return
	}
	resp.DataSourceData = c
	resp.ResourceData = c
}

// Resources lists the resources.
func (p *AuthFIProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewProjectResource,
		NewOrganizationResource,
		NewApplicationResource,
		NewAgentResource,
		NewConnectionResource,
		NewRoleResource,
		NewUserResource,
		NewGroupResource,
		NewGroupMemberResource,
		NewUserRoleResource,
		NewGroupRoleResource,
		NewPermissionResource,
		NewRolePermissionResource,
		NewBrandingResource,
		NewCloudAccountResource,
		NewCloudMappingResource,
		NewSCIMTargetResource,
		NewDomainResource,
	}
}

// DataSources lists the data sources.
func (p *AuthFIProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{NewGroupDataSource, NewAgentDataSource}
}
