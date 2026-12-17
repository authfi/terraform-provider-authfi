package provider

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestKeyEnvironmentIsRefusedWithKeylessGuidance(t *testing.T) {
	for _, name := range []string{"AUTHFI_API_KEY", "AUTHFI_TENANT"} {
		t.Run(name, func(t *testing.T) {
			getenv := func(k string) string {
				if k == name {
					return "anything"
				}
				return ""
			}
			_, err := buildClient(AuthFIProviderModel{Project: types.StringValue("acme"), ClientID: types.StringValue("c")}, getenv, "t")
			if err == nil || !strings.Contains(err.Error(), "API keys are not used") || !strings.Contains(err.Error(), "id-token: write") {
				t.Fatalf("got %v", err)
			}
			if strings.Contains(err.Error(), "anything") {
				t.Fatal("the refused value was echoed")
			}
		})
	}
}

func TestProviderHasNoCredentialAttribute(t *testing.T) {
	var resp provider.SchemaResponse
	(&AuthFIProvider{}).Schema(context.Background(), provider.SchemaRequest{}, &resp)
	forbidden := regexp.MustCompile(`(?i)(key|secret|token|password|credential|tenant)`)
	allowed := map[string]bool{"oidc_token_file": true}
	for name, a := range resp.Schema.Attributes {
		if a.IsSensitive() {
			t.Errorf("provider attribute %q is sensitive: a credential value must not be configurable", name)
		}
		if forbidden.MatchString(name) && !allowed[name] {
			t.Errorf("provider attribute %q looks like a credential", name)
		}
	}
	for _, gone := range []string{"api_key", "tenant"} {
		if _, ok := resp.Schema.Attributes[gone]; ok {
			t.Errorf("%s must not exist", gone)
		}
	}
}

func TestBuildClientOrigins(t *testing.T) {
	base := func(m map[string]string) func(string) string {
		m["AUTHFI_OIDC_TOKEN"] = "t"
		return func(k string) string { return m[k] }
	}
	cases := []struct {
		name string
		cfg  AuthFIProviderModel
		env  map[string]string
		want string
		err  bool
	}{
		{"project attr", AuthFIProviderModel{Project: types.StringValue("acme"), ClientID: types.StringValue("c")}, map[string]string{}, "https://acme.authfi.io", false},
		{"project env, np", AuthFIProviderModel{}, map[string]string{"AUTHFI_PROJECT": "acme", "AUTHFI_ENVIRONMENT": "np", "AUTHFI_CLIENT_ID": "c"}, "https://acme.np.authfi.io", false},
		{"endpoint beats project", AuthFIProviderModel{Project: types.StringValue("acme"), Endpoint: types.StringValue("https://id.example.com"), ClientID: types.StringValue("c")}, map[string]string{}, "https://id.example.com", false},
		{"http endpoint refused", AuthFIProviderModel{Endpoint: types.StringValue("http://id.example.com"), ClientID: types.StringValue("c")}, map[string]string{}, "", true},
		{"no client id", AuthFIProviderModel{Project: types.StringValue("acme")}, map[string]string{}, "", true},
		{"bad auth", AuthFIProviderModel{Project: types.StringValue("acme"), ClientID: types.StringValue("c"), Auth: types.StringValue("key")}, map[string]string{}, "", true},
		{"unknown value", AuthFIProviderModel{Project: types.StringUnknown(), ClientID: types.StringValue("c")}, map[string]string{}, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := buildClient(c.cfg, base(c.env), "t")
			if (err != nil) != c.err {
				t.Fatalf("err = %v", err)
			}
			if err == nil && got.API.Origin() != c.want {
				t.Fatalf("origin = %q, want %q", got.API.Origin(), c.want)
			}
		})
	}
}

func TestBuildClientWithoutAnyCITokenGivesGuidance(t *testing.T) {
	_, err := buildClient(AuthFIProviderModel{Project: types.StringValue("acme"), ClientID: types.StringValue("c")}, func(string) string { return "" }, "t")
	if err == nil || !strings.Contains(err.Error(), "id-token: write") {
		t.Fatalf("got %v", err)
	}
}
