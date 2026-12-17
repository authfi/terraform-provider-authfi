package provider

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/authfi/terraform-provider-authfi/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &GroupDataSource{}

// GroupDataSource looks a group up by its exact name.
type GroupDataSource struct {
	client *client.Client
}

// GroupDataSourceModel is the data source's configuration and result.
type GroupDataSourceModel struct {
	ID   types.String `tfsdk:"id"`
	Name types.String `tfsdk:"name"`
}

// NewGroupDataSource returns the group data source.
func NewGroupDataSource() datasource.DataSource { return &GroupDataSource{} }

// Metadata names the data source.
func (d *GroupDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

// Schema describes the data source.
func (d *GroupDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Looks up a group of your project by its exact name and returns its id.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{Required: true, Description: "The group's exact name."},
			"id":   schema.StringAttribute{Computed: true, Description: "The group's id."},
		},
	}
}

// Configure receives the provider's client.
func (d *GroupDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if c, ok := req.ProviderData.(*client.Client); ok {
		d.client = c
	}
}

// Read finds the group; a missing or ambiguous name fails.
func (d *GroupDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg GroupDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	g, err := d.client.API.FindGroup(ctx, cfg.Name.ValueString())
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden {
		resp.Diagnostics.AddError("Your sign-in may not read groups",
			"AuthFI refused the lookup of the group "+strconv.Quote(cfg.Name.ValueString())+". Give the application your CI job signs in as "+
				"permission to read groups, then run Terraform again.")
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("The group could not be found", err.Error())
		return
	}
	cfg.ID = types.StringValue(g.ID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
}
