package provider

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tfsdklog"
)

var (
	secretOne = strings.Repeat("Ab3-", 12) + "xyz1"  // 52 chars
	secretTwo = strings.Repeat("Zy9_", 12) + "qrs2~" // 53 chars
)

func appSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewApplicationResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	return resp.Schema
}

func nullRaw(s schema.Schema) tftypes.Value {
	return tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)
}

func rawOf(t *testing.T, s schema.Schema, m ApplicationResourceModel) tftypes.Value {
	t.Helper()
	st := tfsdk.State{Schema: s, Raw: nullRaw(s)}
	if d := st.Set(context.Background(), m); d.HasError() {
		t.Fatalf("building a value: %v", d)
	}
	return st.Raw
}

func strSet(v ...string) types.Set { return stringsSet(v) }

func baseModel() ApplicationResourceModel {
	return ApplicationResourceModel{
		ID: types.StringUnknown(), ClientID: types.StringUnknown(),
		Name: types.StringValue("Argo CD"), AppType: types.StringValue("web"),
		CallbackURLs: strSet("https://argocd.example.com/auth/callback"), PKCERequired: types.BoolValue(true),
		AllowedScopes: strSet("openid", "profile", "email", "groups"), GroupsClaim: types.BoolValue(true),
		IDTokenSignedResponseAlg: types.StringValue("ES256"), AccessTokenSignedResponseAlg: types.StringValue("ES256"),
		AllowedGroupIDs: strSet("g-staff", "g-admins"), ClientSecretWO: types.StringNull(), ClientSecretWOVersion: types.Int64Value(1),
	}
}

func text(d diag.Diagnostics) string {
	var b strings.Builder
	for _, x := range d {
		b.WriteString(x.Summary() + " " + x.Detail() + "\n")
	}
	return b.String()
}

func configWith(secret string) func(ApplicationResourceModel) ApplicationResourceModel {
	return func(m ApplicationResourceModel) ApplicationResourceModel {
		if secret == "" {
			m.ClientSecretWO = types.StringNull()
		} else {
			m.ClientSecretWO = types.StringValue(secret)
		}
		return m
	}
}

func TestApplicationValidateConfig(t *testing.T) {
	s := appSchema(t)
	cases := []struct {
		name    string
		mutate  func(*ApplicationResourceModel)
		wantErr string
	}{
		{"web needs a secret", func(m *ApplicationResourceModel) {}, "client_secret_wo"},
		{"m2m needs a secret", func(m *ApplicationResourceModel) { m.AppType = types.StringValue("m2m") }, "client_secret_wo"},
		{"default type is web", func(m *ApplicationResourceModel) { m.AppType = types.StringNull() }, "client_secret_wo"},
		{"spa needs none", func(m *ApplicationResourceModel) { m.AppType = types.StringValue("spa") }, ""},
		{"native needs none", func(m *ApplicationResourceModel) { m.AppType = types.StringValue("native") }, ""},
		{"spa takes none", func(m *ApplicationResourceModel) {
			m.AppType = types.StringValue("spa")
			m.ClientSecretWO = types.StringValue(secretOne)
		}, "no secret"},
		{"web with a good secret", func(m *ApplicationResourceModel) { m.ClientSecretWO = types.StringValue(secretOne) }, ""},
		{"unknown secret passes", func(m *ApplicationResourceModel) { m.ClientSecretWO = types.StringUnknown() }, ""},
		{"short secret", func(m *ApplicationResourceModel) { m.ClientSecretWO = types.StringValue("short-secret-value") }, "at least 43"},
		{"bad characters", func(m *ApplicationResourceModel) { m.ClientSecretWO = types.StringValue(strings.Repeat("a!", 30)) }, "only letters"},
		{"unknown type is left to apply", func(m *ApplicationResourceModel) { m.AppType = types.StringUnknown() }, ""},
		{"bad type", func(m *ApplicationResourceModel) { m.AppType = types.StringValue("service") }, "web, spa, native or m2m"},
		{"bad id token alg", func(m *ApplicationResourceModel) {
			m.ClientSecretWO = types.StringValue(secretOne)
			m.IDTokenSignedResponseAlg = types.StringValue("HS256")
		}, "ES256 or RS256"},
		{"RS256 allowed", func(m *ApplicationResourceModel) {
			m.ClientSecretWO = types.StringValue(secretOne)
			m.AccessTokenSignedResponseAlg = types.StringValue("RS256")
		}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := baseModel()
			m.ClientSecretWO = types.StringNull()
			c.mutate(&m)
			req := resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: s, Raw: rawOf(t, s, m)}}
			var resp resource.ValidateConfigResponse
			(&ApplicationResource{}).ValidateConfig(context.Background(), req, &resp)
			got := text(resp.Diagnostics)
			if c.wantErr == "" && resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %s", got)
			}
			if c.wantErr != "" && !strings.Contains(got, c.wantErr) {
				t.Fatalf("want %q in %q", c.wantErr, got)
			}
			if strings.Contains(got, secretOne) || strings.Contains(got, "short-secret-value") {
				t.Fatalf("the message quotes the secret: %s", got)
			}
		})
	}
}

func TestDefaultPKCEByType(t *testing.T) {
	for typ, want := range map[string]bool{"web": true, "spa": true, "native": true, "m2m": false} {
		if got := defaultPKCE(typ); got != want {
			t.Errorf("defaultPKCE(%s) = %v, want %v", typ, got, want)
		}
	}
}

func TestModifyPlanAppliesThePKCEDefault(t *testing.T) {
	s := appSchema(t)
	cases := []struct {
		name        string
		appType     string
		configPKCE  types.Bool
		wantPlanned bool
	}{
		{"web default", "web", types.BoolNull(), true},
		{"spa default", "spa", types.BoolNull(), true},
		{"native default", "native", types.BoolNull(), true},
		{"m2m default", "m2m", types.BoolNull(), false},
		{"explicit false is kept", "web", types.BoolValue(false), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			plan := baseModel()
			plan.AppType = types.StringValue(c.appType)
			plan.PKCERequired = types.BoolUnknown()
			if !c.configPKCE.IsNull() {
				plan.PKCERequired = c.configPKCE
			}
			cfg := plan
			cfg.PKCERequired = c.configPKCE
			req := resource.ModifyPlanRequest{
				Plan:   tfsdk.Plan{Schema: s, Raw: rawOf(t, s, plan)},
				Config: tfsdk.Config{Schema: s, Raw: rawOf(t, s, cfg)},
			}
			resp := resource.ModifyPlanResponse{Plan: req.Plan}
			(&ApplicationResource{}).ModifyPlan(context.Background(), req, &resp)
			var got types.Bool
			resp.Plan.GetAttribute(context.Background(), path.Root("pkce_required"), &got)
			if got.IsUnknown() || got.ValueBool() != c.wantPlanned {
				t.Fatalf("planned %v, want %v", got, c.wantPlanned)
			}
		})
	}
}

// providerLogCapture gives the context a provider logger at TRACE whose output is read into buf.
func providerLogCapture(t *testing.T, buf *bytes.Buffer) (context.Context, func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	ctx := tfsdklog.NewRootProviderLogger(context.Background(), tfsdklog.WithLevelFromEnv("TF_LOG_PROVIDER"))
	os.Stderr = old
	var mu sync.Mutex
	done := make(chan struct{})
	go func() {
		defer close(done)
		var tmp bytes.Buffer
		_, _ = io.Copy(&tmp, r)
		mu.Lock()
		buf.Write(tmp.Bytes())
		mu.Unlock()
	}()
	var once sync.Once
	return ctx, func() { once.Do(func() { w.Close(); <-done }) }
}

// harness runs the resource against a fake project and keeps every place a secret could surface.
type harness struct {
	t         *testing.T
	ctx       context.Context
	r         *ApplicationResource
	s         schema.Schema
	f         *fakeProject
	logs      *bytes.Buffer
	closeLogs func()
	seen      []string
	state     ApplicationResourceModel
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	t.Setenv("TF_LOG_PROVIDER", "TRACE")
	f := newFakeProject(t)
	buf := &bytes.Buffer{}
	ctx, closeLogs := providerLogCapture(t, buf)
	std := &bytes.Buffer{}
	log.SetOutput(std)
	t.Cleanup(func() { log.SetOutput(nil) })
	h := &harness{t: t, ctx: ctx, r: &ApplicationResource{client: f.client(t)}, s: appSchema(t), f: f, logs: buf, closeLogs: closeLogs}
	h.seen = append(h.seen, "") // placeholder so index 0 is never a real record
	t.Cleanup(func() { h.seen = append(h.seen, std.String()) })
	return h
}

func (h *harness) note(d diag.Diagnostics, st tfsdk.State) {
	h.seen = append(h.seen, text(d), fmt.Sprint(st.Raw))
}

func (h *harness) create(plan ApplicationResourceModel, secret string) diag.Diagnostics {
	req := resource.CreateRequest{
		Plan:   tfsdk.Plan{Schema: h.s, Raw: rawOf(h.t, h.s, plan)},
		Config: tfsdk.Config{Schema: h.s, Raw: rawOf(h.t, h.s, configWith(secret)(plan))},
	}
	resp := resource.CreateResponse{State: tfsdk.State{Schema: h.s, Raw: nullRaw(h.s)}}
	h.r.Create(h.ctx, req, &resp)
	h.note(resp.Diagnostics, resp.State)
	if !resp.State.Raw.IsNull() {
		resp.State.Get(h.ctx, &h.state)
	}
	return resp.Diagnostics
}

func (h *harness) update(plan ApplicationResourceModel, secret string) diag.Diagnostics {
	resp := h.updateResp(plan, secret)
	if !resp.Diagnostics.HasError() {
		resp.State.Get(h.ctx, &h.state)
	}
	return resp.Diagnostics
}

func (h *harness) updateResp(plan ApplicationResourceModel, secret string) resource.UpdateResponse {
	req := resource.UpdateRequest{
		Plan:   tfsdk.Plan{Schema: h.s, Raw: rawOf(h.t, h.s, plan)},
		State:  tfsdk.State{Schema: h.s, Raw: rawOf(h.t, h.s, h.state)},
		Config: tfsdk.Config{Schema: h.s, Raw: rawOf(h.t, h.s, configWith(secret)(plan))},
	}
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: h.s, Raw: rawOf(h.t, h.s, h.state)}}
	h.r.Update(h.ctx, req, &resp)
	h.note(resp.Diagnostics, resp.State)
	return resp
}

func (h *harness) read() (resource.ReadResponse, ApplicationResourceModel) {
	resp := resource.ReadResponse{State: tfsdk.State{Schema: h.s, Raw: rawOf(h.t, h.s, h.state)}}
	h.r.Read(h.ctx, resource.ReadRequest{State: tfsdk.State{Schema: h.s, Raw: rawOf(h.t, h.s, h.state)}}, &resp)
	h.note(resp.Diagnostics, resp.State)
	var m ApplicationResourceModel
	if !resp.State.Raw.IsNull() {
		resp.State.Get(h.ctx, &m)
	}
	return resp, m
}

func (h *harness) everything() string {
	h.closeLogs()
	return strings.Join(h.seen, "\n") + "\n" + h.logs.String()
}

func TestSecretNeverLeavesTheOneRequestThatSetsIt(t *testing.T) {
	h := newHarness(t)
	if d := h.create(baseModel(), secretOne); d.HasError() {
		t.Fatalf("create: %s", text(d))
	}
	next := h.state
	next.Name = types.StringValue("Argo CD (renamed)")
	if d := h.update(next, secretOne); d.HasError() {
		t.Fatalf("update: %s", text(d))
	}
	rot := h.state
	rot.ClientSecretWOVersion = types.Int64Value(2)
	if d := h.update(rot, secretTwo); d.HasError() {
		t.Fatalf("rotate: %s", text(d))
	}
	h.read()

	all := h.everything()
	if h.logs.Len() == 0 {
		t.Fatal("the log capture recorded nothing, so a clean scan would prove nothing")
	}
	for _, sec := range []string{secretOne, secretTwo} {
		if strings.Contains(all, sec) {
			t.Fatalf("a secret appeared in a diagnostic, a log or the state:\n%s", all)
		}
	}
	// each secret rides one request body and no other.
	for _, r := range h.f.reqs {
		inCreate := r.Method == "POST" && strings.HasSuffix(r.Path, "/applications")
		inRotate := strings.HasSuffix(r.Path, "/rotate-secret")
		if strings.Contains(r.Body, secretOne) && !inCreate {
			t.Errorf("secret one sent in %s %s", r.Method, r.Path)
		}
		if strings.Contains(r.Body, secretTwo) && !inRotate {
			t.Errorf("secret two sent in %s %s", r.Method, r.Path)
		}
	}
	if n := len(h.f.requests("POST", "/rotate-secret")); n != 1 {
		t.Fatalf("rotations = %d, want 1", n)
	}
}

func TestAServerEchoOfTheSecretStaysOutOfTheDiagnostic(t *testing.T) {
	h := newHarness(t)
	h.f.echoError = true
	d := h.create(baseModel(), secretOne)
	if !d.HasError() || !strings.Contains(text(d), "invalid_body") {
		t.Fatalf("want the server's code surfaced, got %s", text(d))
	}
	if strings.Contains(h.everything(), secretOne) {
		t.Fatal("the echoed secret reached a diagnostic")
	}
}

func TestCreateSendsTheFullApplicationAndTheGroups(t *testing.T) {
	h := newHarness(t)
	if d := h.create(baseModel(), secretOne); d.HasError() {
		t.Fatal(text(d))
	}
	body := h.f.requests("POST", "/applications")[0].Body
	for _, want := range []string{`"type":"web"`, `"pkce_required":true`, `"groups_claim":true`, `"id_token_signed_response_alg":"ES256"`,
		`"access_token_signed_response_alg":"ES256"`, `"redirect_uris":["https://argocd.example.com/auth/callback"]`,
		`"allowed_scopes":["email","groups","openid","profile"]`} {
		if !strings.Contains(body, want) {
			t.Errorf("create body lacks %s: %s", want, body)
		}
	}
	put := h.f.requests("PUT", "/access-groups")
	if len(put) != 1 || !strings.Contains(put[0].Body, `"g-admins"`) || !strings.Contains(put[0].Body, `"allow_empty":false`) {
		t.Fatalf("group reconcile: %v", put)
	}
	if h.state.ClientID.ValueString() == "" || h.state.ID.ValueString() == "" {
		t.Fatal("id and client_id must be in the state")
	}
}

func TestCreateWithoutGroupsLeavesThemUnmanaged(t *testing.T) {
	h := newHarness(t)
	m := baseModel()
	m.AllowedGroupIDs = types.SetNull(types.StringType)
	if d := h.create(m, secretOne); d.HasError() {
		t.Fatal(text(d))
	}
	if n := len(h.f.requests("PUT", "/access-groups")); n != 0 {
		t.Fatalf("access groups written %d times with the attribute omitted", n)
	}
	h.read()
	if n := len(h.f.requests("GET", "/access-groups")); n != 0 {
		t.Fatalf("access groups read %d times with the attribute omitted", n)
	}
}

func TestPublicApplicationCreatesNoSecret(t *testing.T) {
	h := newHarness(t)
	m := baseModel()
	m.AppType = types.StringValue("spa")
	if d := h.create(m, ""); d.HasError() {
		t.Fatal(text(d))
	}
	if body := h.f.requests("POST", "/applications")[0].Body; strings.Contains(body, "client_secret") {
		t.Fatalf("a public application sent a secret field: %s", body)
	}
}

func TestUpdateSendsOnlyWhatChangedAndRotatesOnlyOnVersionChange(t *testing.T) {
	h := newHarness(t)
	h.create(baseModel(), secretOne)
	before := len(h.f.requests("PATCH", h.state.ID.ValueString()))
	m := h.state
	m.GroupsClaim = types.BoolValue(false)
	if d := h.update(m, secretOne); d.HasError() {
		t.Fatal(text(d))
	}
	patches := h.f.requests("PATCH", h.state.ID.ValueString())[before:]
	if len(patches) != 1 || patches[0].Body != `{"groups_claim":false}` {
		t.Fatalf("patch = %v", patches)
	}
	if n := len(h.f.requests("POST", "/rotate-secret")); n != 0 {
		t.Fatalf("rotated %d times without a version change", n)
	}
	if n := len(h.f.requests("PUT", "/access-groups")); n != 1 {
		t.Fatalf("groups rewritten without a change: %d", n)
	}
}

func TestVersionChangeWithoutASecretFails(t *testing.T) {
	h := newHarness(t)
	h.create(baseModel(), secretOne)
	m := h.state
	m.ClientSecretWOVersion = types.Int64Value(2)
	d := h.update(m, "")
	if !d.HasError() || !strings.Contains(text(d), "client_secret_wo") {
		t.Fatalf("got %s", text(d))
	}
	if n := len(h.f.requests("POST", "/rotate-secret")); n != 0 {
		t.Fatal("rotated without a secret")
	}
}

func TestGroupSetChangeIsReconciledAndEmptyIsExplicit(t *testing.T) {
	h := newHarness(t)
	h.create(baseModel(), secretOne)
	m := h.state
	m.AllowedGroupIDs = strSet("g-staff")
	if d := h.update(m, secretOne); d.HasError() {
		t.Fatal(text(d))
	}
	m = h.state
	m.AllowedGroupIDs = strSet()
	if d := h.update(m, secretOne); d.HasError() {
		t.Fatal(text(d))
	}
	puts := h.f.requests("PUT", "/access-groups")
	if last := puts[len(puts)-1].Body; !strings.Contains(last, `"group_ids":[]`) || !strings.Contains(last, `"allow_empty":true`) {
		t.Fatalf("last put: %s", last)
	}
}

func TestReadReconcilesDriftAndDropsAGoneApplication(t *testing.T) {
	h := newHarness(t)
	h.create(baseModel(), secretOne)
	id := h.state.ID.ValueString()
	h.f.mu.Lock()
	h.f.apps[id]["name"] = "renamed elsewhere"
	h.f.apps[id]["pkce_required"] = false
	h.f.apps[id]["allowed_scopes"] = []any{"openid"}
	h.f.apps[id]["id_token_signed_response_alg"] = "RS256"
	h.f.groups[id] = []string{"g-other"}
	h.f.mu.Unlock()

	_, m := h.read()
	if m.Name.ValueString() != "renamed elsewhere" || m.PKCERequired.ValueBool() || m.IDTokenSignedResponseAlg.ValueString() != "RS256" ||
		len(m.AllowedScopes.Elements()) != 1 || !m.AllowedGroupIDs.Equal(strSet("g-other")) {
		t.Fatalf("drift not reconciled: %+v", m)
	}

	h.f.mu.Lock()
	delete(h.f.apps, id)
	h.f.mu.Unlock()
	resp, _ := h.read()
	if !resp.State.Raw.IsNull() {
		t.Fatal("a deleted application must be dropped from the state")
	}
}

func TestDeleteAndImport(t *testing.T) {
	h := newHarness(t)
	h.create(baseModel(), secretOne)
	id := h.state.ID.ValueString()
	resp := resource.DeleteResponse{}
	h.r.Delete(h.ctx, resource.DeleteRequest{State: tfsdk.State{Schema: h.s, Raw: rawOf(t, h.s, h.state)}}, &resp)
	if resp.Diagnostics.HasError() || len(h.f.apps) != 0 {
		t.Fatalf("delete: %s", text(resp.Diagnostics))
	}
	imp := resource.ImportStateResponse{State: tfsdk.State{Schema: h.s, Raw: nullRaw(h.s)}}
	h.r.ImportState(h.ctx, resource.ImportStateRequest{ID: id}, &imp)
	var got types.String
	imp.State.GetAttribute(h.ctx, path.Root("id"), &got)
	if got.ValueString() != id {
		t.Fatalf("imported id = %q", got.ValueString())
	}
}

func TestStateSchemaHasNoSecretAttribute(t *testing.T) {
	s := appSchema(t)
	if _, ok := s.Attributes["client_secret"]; ok {
		t.Fatal("the old stored client_secret attribute must not exist")
	}
	a := s.Attributes["client_secret_wo"]
	if a == nil || !a.IsWriteOnly() || !a.IsSensitive() {
		t.Fatal("client_secret_wo must be write-only and sensitive")
	}
	for name, attr := range s.Attributes {
		if attr.IsWriteOnly() && attr.IsComputed() {
			t.Errorf("%s: a write-only attribute cannot be computed", name)
		}
	}
}

func TestCreateRemovesTheApplicationWhenTheGroupsCannotBeSet(t *testing.T) {
	h := newHarness(t)
	h.f.fail["putGroups"] = 500
	d := h.create(baseModel(), secretOne)
	if !d.HasError() || !strings.Contains(text(d), "removed again") {
		t.Fatalf("got %s", text(d))
	}
	if len(h.f.apps) != 0 {
		t.Fatal("the application was left on the server")
	}
	if !h.state.ID.IsNull() {
		t.Fatal("nothing may be saved for an application that was removed")
	}
	if strings.Contains(h.everything(), secretOne) {
		t.Fatal("the secret surfaced")
	}
}

func TestCreateSaysSoWhenTheCompensatingDeleteFails(t *testing.T) {
	h := newHarness(t)
	h.f.fail["putGroups"] = 500
	h.f.fail["delete"] = 500
	d := h.create(baseModel(), secretOne)
	if len(h.f.apps) != 1 {
		t.Fatal("expected the application to remain")
	}
	var id string
	for k := range h.f.apps {
		id = k
	}
	got := text(d)
	if !d.HasError() || !strings.Contains(got, id) || !strings.Contains(got, "switched off") {
		t.Fatalf("the diagnostic must name the application: %s", got)
	}
	if h.state.ID.ValueString() != id {
		t.Fatal("the application that exists must be in the state so it can be removed")
	}
}

// on reports whether the only application on the fake project is switched on.
func (h *harness) on() bool {
	h.t.Helper()
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	if len(h.f.apps) != 1 {
		h.t.Fatalf("want one application, have %d", len(h.f.apps))
	}
	for _, a := range h.f.apps {
		return a["is_active"] == true
	}
	return false
}

func TestCreateWithGroupsSwitchesTheApplicationOnOnlyAfterTheyAreSet(t *testing.T) {
	h := newHarness(t)
	m := baseModel()
	m.AllowedGroupIDs = strSet("g-staff")
	if d := h.create(m, secretOne); d.HasError() {
		t.Fatalf("create: %s", text(d))
	}
	var steps []string
	h.f.mu.Lock()
	for _, r := range h.f.reqs {
		switch {
		case r.Method == "PATCH":
			steps = append(steps, r.Body)
		case r.Method == "PUT":
			steps = append(steps, "groups")
		}
	}
	h.f.mu.Unlock()
	want := []string{`{"is_active":false}`, "groups", `{"is_active":true}`}
	if strings.Join(steps, " ") != strings.Join(want, " ") {
		t.Fatalf("steps = %q, want %q", steps, want)
	}
	if !h.on() {
		t.Fatal("the application must end switched on")
	}
}

func TestCreateLeavesTheApplicationOffWhenTheGroupsCannotBeSetAndItCannotBeRemoved(t *testing.T) {
	h := newHarness(t)
	h.f.fail["putGroups"] = 403
	h.f.fail["delete"] = 403
	m := baseModel()
	m.AllowedGroupIDs = strSet("g-staff")
	d := h.create(m, secretOne)
	if !d.HasError() {
		t.Fatal("want an error")
	}
	if h.on() {
		t.Fatal("the application is switched on with no group assigned")
	}
	if got := text(d); strings.Contains(got, "open to everyone") || !strings.Contains(got, "switched off") {
		t.Fatalf("diagnostic: %s", got)
	}
}

func TestCreateRemovesTheApplicationWhenItCannotBeSwitchedOff(t *testing.T) {
	h := newHarness(t)
	h.f.fail["patch"] = 500
	m := baseModel()
	m.AllowedGroupIDs = strSet("g-staff")
	if d := h.create(m, secretOne); !d.HasError() || len(h.f.apps) != 0 || len(h.f.requests("PUT", "/access-groups")) != 0 {
		t.Fatalf("want the application removed and no groups sent: %s", text(d))
	}
}

func TestCreateLeavesTheApplicationOffWhenItCannotBeSwitchedOn(t *testing.T) {
	h := newHarness(t)
	h.f.fail["switchOn"] = 500
	m := baseModel()
	m.AllowedGroupIDs = strSet("g-staff")
	resp := h.create(m, secretOne)
	if !resp.HasError() || h.on() {
		t.Fatalf("want an error and the application off: %s", text(resp))
	}
	if h.state.ID.IsNull() {
		t.Fatal("the application that exists must be in the state")
	}
}

func TestUpdateSetsGroupsBeforeAnythingElseAndStopsOnFailure(t *testing.T) {
	h := newHarness(t)
	h.create(baseModel(), secretOne)
	before := h.state
	patched := len(h.f.requests("PATCH", before.ID.ValueString()))
	h.f.fail["putGroups"] = 500
	m := h.state
	m.Name = types.StringValue("Renamed")
	m.AllowedGroupIDs = strSet("g-staff")
	d := h.update(m, secretOne)
	if !d.HasError() {
		t.Fatal("want an error")
	}
	if n := len(h.f.requests("PATCH", before.ID.ValueString())); n != patched {
		t.Fatal("settings were changed although the groups could not be set")
	}
}

func TestUpdateFailureAfterGroupsSavesWhatIsReallyOnTheServer(t *testing.T) {
	h := newHarness(t)
	h.create(baseModel(), secretOne)
	h.f.fail["patch"] = 500
	m := h.state
	m.Name = types.StringValue("Renamed")
	m.AllowedGroupIDs = strSet("g-staff")
	resp := h.updateResp(m, secretOne)
	if !resp.Diagnostics.HasError() {
		t.Fatal("want an error")
	}
	var got ApplicationResourceModel
	resp.State.Get(h.ctx, &got)
	if got.Name.ValueString() != "Argo CD" || !got.AllowedGroupIDs.Equal(strSet("g-staff")) {
		t.Fatalf("state must hold the new groups and the old name: %+v", got)
	}
}

func TestRotationFailureKeepsTheOldVersionInState(t *testing.T) {
	h := newHarness(t)
	h.create(baseModel(), secretOne)
	h.f.fail["rotate"] = 500
	m := h.state
	m.Name = types.StringValue("Renamed")
	m.ClientSecretWOVersion = types.Int64Value(2)
	resp := h.updateResp(m, secretTwo)
	if !resp.Diagnostics.HasError() {
		t.Fatal("want an error")
	}
	var got ApplicationResourceModel
	resp.State.Get(h.ctx, &got)
	if got.Name.ValueString() != "Renamed" || got.ClientSecretWOVersion.ValueInt64() != 1 {
		t.Fatalf("state must hold the new name and the old version: %+v", got)
	}
	if strings.Contains(h.everything(), secretTwo) {
		t.Fatal("the secret surfaced")
	}
}
