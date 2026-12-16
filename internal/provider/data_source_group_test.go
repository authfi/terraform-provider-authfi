package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func readGroup(t *testing.T, f *fakeProject, name string) (types.String, string) {
	t.Helper()
	ctx := context.Background()
	d := &GroupDataSource{client: f.client(t)}
	var sr datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &sr)
	typ := sr.Schema.Type().TerraformType(ctx)
	cfg := tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(typ, map[string]tftypes.Value{
		"id": tftypes.NewValue(tftypes.String, nil), "name": tftypes.NewValue(tftypes.String, name),
	})}
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(typ, nil)}}
	d.Read(ctx, datasource.ReadRequest{Config: cfg}, &resp)
	var m GroupDataSourceModel
	if !resp.Diagnostics.HasError() {
		resp.State.Get(ctx, &m)
	}
	return m.ID, text(resp.Diagnostics)
}

func TestGroupDataSource(t *testing.T) {
	f := newFakeProject(t)
	f.groupList = []map[string]string{{"id": "g-1", "name": "staff-eu"}, {"id": "g-2", "name": "staff"}, {"id": "g-3", "name": "Super Admins"}, {"id": "g-4", "name": "Super Admins"}}
	if id, diags := readGroup(t, f, "staff"); id.ValueString() != "g-2" {
		t.Fatalf("id = %q (%s)", id.ValueString(), diags)
	}
	if _, diags := readGroup(t, f, "nobody"); !strings.Contains(diags, "no group is named") {
		t.Fatalf("missing name: %q", diags)
	}
	if _, diags := readGroup(t, f, "Super Admins"); !strings.Contains(diags, "more than one") {
		t.Fatalf("ambiguous name: %q", diags)
	}
}

func TestGroupDataSourceExplainsARefusedLookup(t *testing.T) {
	f := newFakeProject(t)
	f.groupsStatus = 403
	_, diags := readGroup(t, f, "staff")
	if !strings.Contains(diags, "may not read groups") || !strings.Contains(diags, "permission to read groups") {
		t.Fatalf("got %q", diags)
	}
}
