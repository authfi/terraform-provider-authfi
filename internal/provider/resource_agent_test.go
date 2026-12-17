package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/authfi/terraform-provider-authfi/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const (
	leakedSecret = "leaked-client-secret-0123456789"
	leakedKey    = "leaked-private-key-material"
)

// fakeAgents stands in for the agents API of a project.
type fakeAgents struct {
	srv *httptest.Server

	mu         sync.Mutex
	agents     map[string]map[string]any
	reqs       []recorded
	deleteCode int
	deleteErr  string
	registerSt int
	registerCd string
	getSt      int
	next       int
}

func newFakeAgents(t *testing.T) *fakeAgents {
	t.Helper()
	f := &fakeAgents{agents: map[string]map[string]any{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"access_token":"access-token-value","token_type":"Bearer","expires_in":900}`)
	})
	const b = "/apis/regional/v1/ai/auth"
	mux.HandleFunc("POST "+b+"/register", f.register)
	mux.HandleFunc("GET "+b+"/{id}", f.get)
	mux.HandleFunc("DELETE "+b+"/{id}", f.del)
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/oauth/token" {
			f.mu.Lock()
			f.reqs = append(f.reqs, recorded{r.Method, r.URL.Path, string(body)})
			f.mu.Unlock()
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAgents) reply(w http.ResponseWriter, status int, v any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// shown is an agent as the server answers, with key material and a secret a server might still send.
func shown(a map[string]any) map[string]any {
	out := map[string]any{"client_secret": leakedSecret, "private_key": leakedKey, "certificate_chain_pem": []string{leakedKey}}
	for k, v := range a {
		out[k] = v
	}
	return out
}

func (f *fakeAgents) register(w http.ResponseWriter, r *http.Request) {
	if f.registerSt != 0 {
		f.reply(w, f.registerSt, map[string]string{"error": f.registerCd, "error_description": "refused"})
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.mu.Lock()
	f.next++
	id := fmt.Sprintf("agt_%d", f.next)
	a := map[string]any{
		"agent_id": id, "name": in["name"], "type": in["type"], "status": "active", "approval_group_id": in["approval_group_id"],
		"framework": in["framework"], "framework_version": in["framework_version"], "description": in["description"],
		"created_by": "app:terraform-client",
	}
	f.agents[id] = a
	f.mu.Unlock()
	f.reply(w, 201, map[string]any{"data": shown(map[string]any{"agent_id": id, "type": in["type"]})})
}

func (f *fakeAgents) get(w http.ResponseWriter, r *http.Request) {
	if f.getSt != 0 {
		f.reply(w, f.getSt, map[string]string{"error": "server_error"})
		return
	}
	f.mu.Lock()
	a, ok := f.agents[r.PathValue("id")]
	f.mu.Unlock()
	if !ok {
		f.reply(w, 404, map[string]string{"error": "not_found"})
		return
	}
	f.reply(w, 200, map[string]any{"data": shown(a)})
}

func (f *fakeAgents) del(w http.ResponseWriter, r *http.Request) {
	if f.deleteCode != 0 {
		f.reply(w, f.deleteCode, map[string]string{"error": f.deleteErr, "error_description": "refused"})
		return
	}
	f.mu.Lock()
	_, ok := f.agents[r.PathValue("id")]
	delete(f.agents, r.PathValue("id"))
	f.mu.Unlock()
	if !ok {
		f.reply(w, 404, map[string]string{"error": "not_found"})
		return
	}
	w.WriteHeader(204)
}

func (f *fakeAgents) requests(method string) []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recorded
	for _, r := range f.reqs {
		if r.Method == method {
			out = append(out, r)
		}
	}
	return out
}

func clientFor(t *testing.T, url string) *client.Client {
	t.Helper()
	getenv := func(k string) string {
		switch k {
		case "AUTHFI_OIDC_TOKEN":
			return "ci-job-token"
		case "AUTHFI_ENDPOINT":
			return url
		case "AUTHFI_CLIENT_ID":
			return "terraform-client"
		}
		return ""
	}
	c, err := buildClient(AuthFIProviderModel{}, getenv, "test")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func agentSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewAgentResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	return resp.Schema
}

func agentRaw(t *testing.T, s schema.Schema, m AgentResourceModel) tftypes.Value {
	t.Helper()
	st := tfsdk.State{Schema: s, Raw: nullRaw(s)}
	if d := st.Set(context.Background(), m); d.HasError() {
		t.Fatalf("building a value: %v", d)
	}
	return st.Raw
}

func bindingObj(kind, issuer, subject string, claims map[string]string) types.Object {
	c := types.MapNull(types.StringType)
	if claims != nil {
		vals := map[string]attr.Value{}
		for k, v := range claims {
			vals[k] = types.StringValue(v)
		}
		c = types.MapValueMust(types.StringType, vals)
	}
	return types.ObjectValueMust(bindingAttrTypes, map[string]attr.Value{
		"kind": types.StringValue(kind), "oidc_issuer_id": types.StringValue(issuer),
		"oidc_subject": types.StringValue(subject), "oidc_claims": c,
	})
}

func basePlan() AgentResourceModel {
	return AgentResourceModel{
		ID: types.StringUnknown(), Name: types.StringValue("deploy-bot"), Type: types.StringValue("autonomous"),
		ApprovalGroupID: types.StringValue("11111111-1111-1111-1111-111111111111"),
		Framework:       types.StringValue("langgraph"), FrameworkVersion: types.StringValue("0.4"), Description: types.StringValue("Deploys acme services"),
		Binding:   bindingObj("oidc", "iss-github", "repo:acme/deploy:ref:refs/heads/main", map[string]string{"environment": "production"}),
		CreatedBy: types.StringUnknown(),
	}
}

type agentHarness struct {
	t     *testing.T
	ctx   context.Context
	r     *AgentResource
	s     schema.Schema
	f     *fakeAgents
	logs  *bytes.Buffer
	close func()
	seen  []string
	state AgentResourceModel
}

func newAgentHarness(t *testing.T) *agentHarness {
	t.Helper()
	t.Setenv("TF_LOG_PROVIDER", "TRACE")
	f := newFakeAgents(t)
	buf := &bytes.Buffer{}
	ctx, closeLogs := providerLogCapture(t, buf)
	std := &bytes.Buffer{}
	log.SetOutput(std)
	t.Cleanup(func() { log.SetOutput(nil) })
	h := &agentHarness{t: t, ctx: ctx, r: &AgentResource{client: clientFor(t, f.srv.URL)}, s: agentSchema(t), f: f, logs: buf, close: closeLogs}
	t.Cleanup(func() { h.seen = append(h.seen, std.String()) })
	return h
}

func (h *agentHarness) note(d diag.Diagnostics, st tfsdk.State) {
	h.seen = append(h.seen, text(d), fmt.Sprint(st.Raw))
}

func (h *agentHarness) create(plan AgentResourceModel) diag.Diagnostics {
	req := resource.CreateRequest{Plan: tfsdk.Plan{Schema: h.s, Raw: agentRaw(h.t, h.s, plan)}}
	resp := resource.CreateResponse{State: tfsdk.State{Schema: h.s, Raw: nullRaw(h.s)}}
	h.r.Create(h.ctx, req, &resp)
	h.note(resp.Diagnostics, resp.State)
	if !resp.State.Raw.IsNull() {
		resp.State.Get(h.ctx, &h.state)
	}
	return resp.Diagnostics
}

func (h *agentHarness) read() (resource.ReadResponse, AgentResourceModel) {
	resp := resource.ReadResponse{State: tfsdk.State{Schema: h.s, Raw: agentRaw(h.t, h.s, h.state)}}
	h.r.Read(h.ctx, resource.ReadRequest{State: tfsdk.State{Schema: h.s, Raw: agentRaw(h.t, h.s, h.state)}}, &resp)
	h.note(resp.Diagnostics, resp.State)
	var m AgentResourceModel
	if !resp.State.Raw.IsNull() {
		resp.State.Get(h.ctx, &m)
	}
	return resp, m
}

func (h *agentHarness) delete() diag.Diagnostics {
	req := resource.DeleteRequest{State: tfsdk.State{Schema: h.s, Raw: agentRaw(h.t, h.s, h.state)}}
	resp := resource.DeleteResponse{State: tfsdk.State{Schema: h.s, Raw: agentRaw(h.t, h.s, h.state)}}
	h.r.Delete(h.ctx, req, &resp)
	h.note(resp.Diagnostics, resp.State)
	return resp.Diagnostics
}

func (h *agentHarness) everything() string {
	h.close()
	return strings.Join(h.seen, "\n") + "\n" + h.logs.String()
}

func TestAgentCreateSendsTheBindingAndNoKey(t *testing.T) {
	h := newAgentHarness(t)
	if d := h.create(basePlan()); d.HasError() {
		t.Fatalf("create: %s", text(d))
	}
	if !strings.HasPrefix(h.state.ID.ValueString(), "agt_") || h.state.CreatedBy.ValueString() != "app:terraform-client" {
		t.Fatalf("state id %q created_by %q", h.state.ID.ValueString(), h.state.CreatedBy.ValueString())
	}
	posts := h.f.requests("POST")
	if len(posts) != 1 {
		t.Fatalf("registrations = %d, want 1", len(posts))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(posts[0].Body), &body); err != nil {
		t.Fatal(err)
	}
	b, _ := body["binding"].(map[string]any)
	if body["name"] != "deploy-bot" || body["type"] != "autonomous" || body["approval_group_id"] != "11111111-1111-1111-1111-111111111111" ||
		b["kind"] != "oidc" || b["oidc_issuer_id"] != "iss-github" || b["oidc_subject"] != "repo:acme/deploy:ref:refs/heads/main" {
		t.Fatalf("registration body: %s", posts[0].Body)
	}
	if c, _ := b["oidc_claims"].(map[string]any); c["environment"] != "production" {
		t.Fatalf("claims not sent: %s", posts[0].Body)
	}
	for _, k := range []string{"jwk", "jwk_kid", "client_secret", "owner_user_id"} {
		if _, has := body[k]; has {
			t.Errorf("the registration carries %q", k)
		}
	}
}

func TestAgentNeverStoresOrShowsASecretTheServerSends(t *testing.T) {
	h := newAgentHarness(t)
	if d := h.create(basePlan()); d.HasError() {
		t.Fatalf("create: %s", text(d))
	}
	h.read()
	all := h.everything()
	if h.logs.Len() == 0 {
		t.Fatal("the log capture recorded nothing, so a clean scan would prove nothing")
	}
	for _, leak := range []string{leakedSecret, leakedKey} {
		if strings.Contains(all, leak) {
			t.Fatalf("server key material appeared in the state, a diagnostic or a log:\n%s", all)
		}
	}
	for name := range agentSchema(t).Attributes {
		if strings.Contains(name, "secret") || strings.Contains(name, "key") || strings.Contains(name, "token") {
			t.Errorf("the schema has a credential-like attribute %q", name)
		}
	}
}

func TestAgentReadDropsAnAgentThatIsGone(t *testing.T) {
	h := newAgentHarness(t)
	if d := h.create(basePlan()); d.HasError() {
		t.Fatal(text(d))
	}
	if resp, m := h.read(); resp.Diagnostics.HasError() || resp.State.Raw.IsNull() || m.Name.ValueString() != "deploy-bot" {
		t.Fatalf("a present agent: %s", text(resp.Diagnostics))
	}
	h.f.mu.Lock()
	delete(h.f.agents, h.state.ID.ValueString())
	h.f.mu.Unlock()
	resp, _ := h.read()
	if resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
		t.Fatalf("a 404 must drop the resource without an error: %s", text(resp.Diagnostics))
	}
}

func TestAgentReadShowsWhatTheServerHolds(t *testing.T) {
	h := newAgentHarness(t)
	if d := h.create(basePlan()); d.HasError() {
		t.Fatal(text(d))
	}
	h.f.mu.Lock()
	h.f.agents[h.state.ID.ValueString()]["name"] = "renamed-elsewhere"
	h.f.agents[h.state.ID.ValueString()]["description"] = ""
	h.f.mu.Unlock()
	_, m := h.read()
	if m.Name.ValueString() != "renamed-elsewhere" || !m.Description.IsNull() {
		t.Fatalf("read did not reconcile: name %q description %v", m.Name.ValueString(), m.Description)
	}
	if m.Binding.IsNull() {
		t.Fatal("read must keep the binding as configured")
	}
}

func TestAgentDeleteErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		code   string
		want   []string
		absent string
	}{
		{"setting off", 403, "plan_approval_required",
			[]string{"does not let Terraform delete agents", "enable 'Changes from Terraform'", "remove the agent in the console"}, "permission"},
		{"no permission", 403, "forbidden", []string{"may not delete agents", "permission to manage agents"}, "Changes from Terraform"},
		{"not the creator", 403, "automation_not_creator", []string{"only agents that Terraform registered"}, "Changes from Terraform"},
		{"server error keeps its own words", 500, "server_error", []string{"server_error"}, "Changes from Terraform"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newAgentHarness(t)
			if d := h.create(basePlan()); d.HasError() {
				t.Fatal(text(d))
			}
			h.f.deleteCode, h.f.deleteErr = c.status, c.code
			got := text(h.delete())
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("want %q in %q", w, got)
				}
			}
			if strings.Contains(got, c.absent) {
				t.Errorf("did not want %q in %q", c.absent, got)
			}
		})
	}
}

func TestAgentDeleteOfAnAgentAlreadyGoneIsQuiet(t *testing.T) {
	h := newAgentHarness(t)
	h.create(basePlan())
	h.f.mu.Lock()
	delete(h.f.agents, h.state.ID.ValueString())
	h.f.mu.Unlock()
	if d := h.delete(); d.HasError() {
		t.Fatalf("a missing agent must not fail the delete: %s", text(d))
	}
	if len(h.f.requests("DELETE")) != 1 {
		t.Fatal("the delete was not sent")
	}
}

func TestAgentCreateRefusals(t *testing.T) {
	cases := []struct {
		name, code string
		want       []string
		absent     string
	}{
		{"no permission", "forbidden", []string{"may not register agents", "permission to manage agents"}, "Changes from Terraform"},
		{"setting off", "plan_approval_required", []string{"'Changes from Terraform'", "in the console"}, "permission to manage"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newAgentHarness(t)
			h.f.registerSt, h.f.registerCd = 403, c.code
			got := text(h.create(basePlan()))
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("want %q in %q", w, got)
				}
			}
			if strings.Contains(got, c.absent) {
				t.Errorf("did not want %q in %q", c.absent, got)
			}
			if !h.state.ID.IsNull() {
				t.Fatal("a refused registration must not save state")
			}
		})
	}
}

func TestAgentCreatedByIsFilledInAtRefreshWhenTheReadBackFailed(t *testing.T) {
	h := newAgentHarness(t)
	h.f.getSt = 500
	d := h.create(basePlan())
	if d.HasError() || !strings.Contains(text(d), "filled in at the next refresh") {
		t.Fatalf("create: %s", text(d))
	}
	if h.state.ID.IsNull() || h.state.CreatedBy.IsUnknown() || h.state.CreatedBy.ValueString() != "" {
		t.Fatalf("state id %v created_by %v", h.state.ID, h.state.CreatedBy)
	}
	h.f.getSt = 0
	if _, m := h.read(); m.CreatedBy.ValueString() != "app:terraform-client" {
		t.Fatalf("created_by after refresh = %q", m.CreatedBy.ValueString())
	}
}

func TestAgentEverySettingReplacesTheAgent(t *testing.T) {
	s := agentSchema(t)
	for _, name := range []string{"name", "type", "approval_group_id", "framework", "framework_version", "description"} {
		a := s.Attributes[name].(schema.StringAttribute)
		replaced := false
		for _, pm := range a.PlanModifiers {
			var resp planmodifier.StringResponse
			pm.PlanModifyString(context.Background(), planmodifier.StringRequest{
				PlanValue: types.StringValue("new"), StateValue: types.StringValue("old"), ConfigValue: types.StringValue("new"),
				Plan: tfsdk.Plan{Schema: s, Raw: agentRaw(t, s, basePlan())}, State: tfsdk.State{Schema: s, Raw: agentRaw(t, s, basePlan())},
			}, &resp)
			replaced = replaced || resp.RequiresReplace
		}
		if !replaced {
			t.Errorf("changing %s does not replace the agent", name)
		}
	}
	bm := s.Blocks["binding"].(schema.SingleNestedBlock).PlanModifiers
	changed := func(state types.Object) bool {
		replaced := false
		for _, pm := range bm {
			var resp planmodifier.ObjectResponse
			pm.PlanModifyObject(context.Background(), planmodifier.ObjectRequest{
				PlanValue: bindingObj("oidc", "iss", "repo:acme/other:ref:refs/heads/main", nil), StateValue: state,
				ConfigValue: bindingObj("oidc", "iss", "repo:acme/other:ref:refs/heads/main", nil),
				Plan:        tfsdk.Plan{Schema: s, Raw: agentRaw(t, s, basePlan())}, State: tfsdk.State{Schema: s, Raw: agentRaw(t, s, basePlan())},
			}, &resp)
			replaced = replaced || resp.RequiresReplace
		}
		return replaced
	}
	if !changed(bindingObj("oidc", "iss", "repo:acme/deploy:ref:refs/heads/main", nil)) {
		t.Error("changing the binding does not replace the agent")
	}
	if changed(types.ObjectNull(bindingAttrTypes)) {
		t.Error("the first binding of an imported agent must be recorded, not replace the agent")
	}
}

func TestAgentUpdateRecordsTheBindingOfAnImportedAgentWithoutCallingTheServer(t *testing.T) {
	h := newAgentHarness(t)
	h.create(basePlan())
	before := len(h.f.reqs)
	state := h.state
	state.Binding = types.ObjectNull(bindingAttrTypes)
	plan := state
	plan.Binding = bindingObj("oidc", "iss-github", "repo:acme/deploy:ref:refs/heads/main", nil)
	req := resource.UpdateRequest{
		Plan:  tfsdk.Plan{Schema: h.s, Raw: agentRaw(t, h.s, plan)},
		State: tfsdk.State{Schema: h.s, Raw: agentRaw(t, h.s, state)},
	}
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: h.s, Raw: agentRaw(t, h.s, state)}}
	h.r.Update(h.ctx, req, &resp)
	var got AgentResourceModel
	resp.State.Get(h.ctx, &got)
	if resp.Diagnostics.HasError() || got.Binding.IsNull() {
		t.Fatalf("update: %s", text(resp.Diagnostics))
	}
	if len(h.f.reqs) != before {
		t.Fatal("the update called the server")
	}
}

func TestAgentValidateConfig(t *testing.T) {
	s := agentSchema(t)
	cases := []struct {
		name    string
		mutate  func(*AgentResourceModel)
		wantErr string
	}{
		{"good", func(m *AgentResourceModel) {}, ""},
		{"no binding", func(m *AgentResourceModel) { m.Binding = types.ObjectNull(bindingAttrTypes) }, ""},
		{"delegated refused", func(m *AgentResourceModel) { m.Type = types.StringValue("delegated") }, "autonomous"},
		{"unknown type is left to apply", func(m *AgentResourceModel) { m.Type = types.StringUnknown() }, ""},
		{"other binding kind", func(m *AgentResourceModel) { m.Binding = bindingObj("k8s", "i", "s", nil) }, "oidc"},
		{"long description", func(m *AgentResourceModel) { m.Description = types.StringValue(strings.Repeat("a", 501)) }, "500"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := basePlan()
			m.ID, m.CreatedBy = types.StringNull(), types.StringNull()
			c.mutate(&m)
			var resp resource.ValidateConfigResponse
			(&AgentResource{}).ValidateConfig(context.Background(),
				resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: s, Raw: agentRaw(t, s, m)}}, &resp)
			got := text(resp.Diagnostics)
			if c.wantErr == "" && resp.Diagnostics.HasError() {
				t.Fatalf("unexpected error: %s", got)
			}
			if c.wantErr != "" && !strings.Contains(got, c.wantErr) {
				t.Fatalf("want %q in %q", c.wantErr, got)
			}
		})
	}
}

func TestAgentCallsStayOnHTTPSAndDoNotFollowRedirects(t *testing.T) {
	if _, err := buildClient(AuthFIProviderModel{Endpoint: types.StringValue("http://id.example.com"), ClientID: types.StringValue("c")},
		func(string) string { return "" }, "test"); err == nil {
		t.Fatal("a plain http endpoint was accepted")
	}
	var hit bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			fmt.Fprint(w, `{"access_token":"access-token-value","token_type":"Bearer","expires_in":900}`)
			return
		}
		http.Redirect(w, r, other.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c := clientFor(t, srv.URL)
	if _, err := c.API.RegisterAgent(context.Background(), client.RegisterAgentRequest{Name: "a"}); err == nil || hit {
		t.Fatalf("a redirect was followed: err=%v hit=%v", err, hit)
	}
}

func TestAgentDataSourceReadsByID(t *testing.T) {
	f := newFakeAgents(t)
	h := &agentHarness{t: t, ctx: context.Background(), r: &AgentResource{client: clientFor(t, f.srv.URL)}, s: agentSchema(t), f: f}
	if d := h.create(basePlan()); d.HasError() {
		t.Fatal(text(d))
	}
	ds := &AgentDataSource{client: clientFor(t, f.srv.URL)}
	var sr datasource.SchemaResponse
	ds.Schema(context.Background(), datasource.SchemaRequest{}, &sr)
	typ := sr.Schema.Type().TerraformType(context.Background())
	read := func(id string) (AgentDataSourceModel, string) {
		vals := map[string]tftypes.Value{}
		for name := range sr.Schema.Attributes {
			vals[name] = tftypes.NewValue(tftypes.String, nil)
		}
		vals["id"] = tftypes.NewValue(tftypes.String, id)
		resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(typ, nil)}}
		ds.Read(context.Background(), datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(typ, vals)}}, &resp)
		var m AgentDataSourceModel
		if !resp.Diagnostics.HasError() {
			resp.State.Get(context.Background(), &m)
		}
		return m, text(resp.Diagnostics)
	}
	m, d := read(h.state.ID.ValueString())
	if m.Name.ValueString() != "deploy-bot" || m.Status.ValueString() != "active" || m.CreatedBy.ValueString() != "app:terraform-client" {
		t.Fatalf("got %+v (%s)", m, d)
	}
	if _, d := read("agt_missing"); !strings.Contains(d, "was not found") {
		t.Fatalf("missing agent: %q", d)
	}
}
