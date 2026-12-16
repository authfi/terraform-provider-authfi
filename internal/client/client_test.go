package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestResolveOrigin(t *testing.T) {
	cases := []struct {
		name, project, environment, endpoint, want string
		wantErr                                    bool
	}{
		{"prod default", "acme", "", "", "https://acme.authfi.io", false},
		{"prod", "acme", "prod", "", "https://acme.authfi.io", false},
		{"np", "acme", "np", "", "https://acme.np.authfi.io", false},
		{"endpoint wins", "acme", "np", "https://id.example.com", "https://id.example.com", false},
		{"endpoint trailing slash", "", "", "https://id.example.com/", "https://id.example.com", false},
		{"http refused", "", "", "http://id.example.com", "", true},
		{"loopback http allowed", "", "", "http://127.0.0.1:8080", "http://127.0.0.1:8080", false},
		{"localhost http allowed", "", "", "http://localhost:8080", "http://localhost:8080", false},
		{"endpoint with path", "", "", "https://id.example.com/x", "", true},
		{"endpoint with userinfo", "", "", "https://u:p@id.example.com", "", true},
		{"endpoint with query", "", "", "https://id.example.com?a=b", "", true},
		{"no project", "", "", "", "", true},
		{"bad slug", "Acme.evil", "", "", "", true},
		{"slug with dot", "a.b", "", "", "", true},
		{"bad environment", "acme", "dev", "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ResolveOrigin(c.project, c.environment, c.endpoint)
			if (err != nil) != c.wantErr || got != c.want {
				t.Fatalf("got %q, %v; want %q, err=%v", got, err, c.want, c.wantErr)
			}
		})
	}
}

func TestHTTPClientRefusesPlainHTTP(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()
	hc := NewHTTPClient()
	if _, err := hc.Get("http://example.com/x"); err == nil {
		t.Fatal("a plain http request to a public host was sent")
	}
	if _, err := hc.Get("http://192.0.2.1/x"); err == nil {
		t.Fatal("a plain http request to a non-loopback address was sent")
	}
	if resp, err := hc.Get(srv.URL); err != nil || !hit {
		t.Fatalf("loopback http must work for tests: %v", err)
	} else {
		resp.Body.Close()
	}
}

func TestHTTPClientRefusesRedirects(t *testing.T) {
	followed := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/next", http.StatusFound)
	}))
	defer srv.Close()
	resp, err := NewHTTPClient().Get(srv.URL)
	if err == nil {
		resp.Body.Close()
	}
	if err == nil || followed {
		t.Fatalf("a redirect was followed (err=%v, followed=%v)", err, followed)
	}
}

func TestOIDCSourceOrder(t *testing.T) {
	dir := t.TempDir()
	file := dir + "/tok"
	if err := writeFile(file, "from-file\n"); err != nil {
		t.Fatal(err)
	}
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer req-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("audience") != "https://acme.authfi.io" || r.URL.Query().Get("x") != "1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"value":"from-github"}`)
	}))
	defer gh.Close()
	all := map[string]string{
		"AUTHFI_OIDC_TOKEN_FILE": file, "AUTHFI_OIDC_TOKEN": "from-env",
		"ACTIONS_ID_TOKEN_REQUEST_URL": gh.URL + "/token?x=1", "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "req-secret",
	}
	cases := []struct {
		name, attrFile string
		env            map[string]string
		want           string
	}{
		{"attribute file first", file, all, "from-file"},
		{"env file next", "", all, "from-file"},
		{"env token next", "", map[string]string{"AUTHFI_OIDC_TOKEN": "from-env", "ACTIONS_ID_TOKEN_REQUEST_URL": all["ACTIONS_ID_TOKEN_REQUEST_URL"], "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "req-secret"}, "from-env"},
		{"github last", "", map[string]string{"ACTIONS_ID_TOKEN_REQUEST_URL": all["ACTIONS_ID_TOKEN_REQUEST_URL"], "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "req-secret"}, "from-github"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src, err := NewOIDCSource(c.attrFile, "https://acme.authfi.io", env(c.env), NewHTTPClient())
			if err != nil {
				t.Fatal(err)
			}
			got, err := src.Token(context.Background())
			if err != nil || got != c.want {
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

func TestOIDCSourceNoneAvailableGivesGuidance(t *testing.T) {
	_, err := NewOIDCSource("", "https://acme.authfi.io", env(nil), NewHTTPClient())
	if err == nil || !strings.Contains(err.Error(), "id-token: write") {
		t.Fatalf("want keyless guidance, got %v", err)
	}
}

func TestOIDCSourceGithubURLMustBeHTTPS(t *testing.T) {
	_, err := NewOIDCSource("", "https://acme.authfi.io", env(map[string]string{
		"ACTIONS_ID_TOKEN_REQUEST_URL": "http://example.com/t", "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "x"}), NewHTTPClient())
	if err == nil {
		t.Fatal("an http request URL was accepted")
	}
}

func TestOIDCGithubFailureDoesNotEchoRequestToken(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, r.Header.Get("Authorization"))
	}))
	defer gh.Close()
	src, _ := NewOIDCSource("", "https://acme.authfi.io", env(map[string]string{
		"ACTIONS_ID_TOKEN_REQUEST_URL": gh.URL, "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "req-secret"}), NewHTTPClient())
	_, err := src.Token(context.Background())
	if err == nil || strings.Contains(err.Error(), "req-secret") {
		t.Fatalf("got %v", err)
	}
}

type counterSource struct {
	mu sync.Mutex
	n  int
}

func (c *counterSource) Token(context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return fmt.Sprintf("ci-token-%d", c.n), nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// tokenServer answers the exchange and records each request's form.
func tokenServer(t *testing.T, ttl int, forms *[]url.Values) *httptest.Server {
	t.Helper()
	n := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/token" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = r.ParseForm()
		*forms = append(*forms, r.PostForm)
		n++
		fmt.Fprintf(w, `{"access_token":"access-%d","token_type":"Bearer","expires_in":%d}`, n, ttl)
	}))
}

func TestSessionExchangesOnceAndRefreshesWithinAMinuteOfExpiry(t *testing.T) {
	var forms []url.Values
	srv := tokenServer(t, 900, &forms)
	defer srv.Close()
	clk := &clock{t: time.Unix(1_000_000, 0)}
	src := &counterSource{}
	s := NewSession(Config{Origin: srv.URL, ClientID: "cid", OIDC: src, Now: clk.now})
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if tok, err := s.Token(ctx); err != nil || tok != "access-1" {
			t.Fatalf("call %d: %q, %v", i, tok, err)
		}
	}
	if len(forms) != 1 {
		t.Fatalf("exchanged %d times, want 1", len(forms))
	}
	clk.t = clk.t.Add(900*time.Second - 61*time.Second)
	if tok, _ := s.Token(ctx); tok != "access-1" {
		t.Fatalf("refreshed too early: %q", tok)
	}
	clk.t = clk.t.Add(2 * time.Second) // 59 s left
	tok, err := s.Token(ctx)
	if err != nil || tok != "access-2" {
		t.Fatalf("not refreshed within 60 s of expiry: %q, %v", tok, err)
	}
	if src.n != 2 || forms[1].Get("assertion") != "ci-token-2" {
		t.Fatalf("the refresh must exchange a freshly fetched CI token: fetched %d, assertion %q", src.n, forms[1].Get("assertion"))
	}
}

func TestSessionRequestShape(t *testing.T) {
	var forms []url.Values
	srv := tokenServer(t, 900, &forms)
	defer srv.Close()
	s := NewSession(Config{Origin: srv.URL, ClientID: "cid", OIDC: &counterSource{}})
	if _, err := s.Token(context.Background()); err != nil {
		t.Fatal(err)
	}
	f := forms[0]
	want := map[string]string{"grant_type": jwtBearerGrant, "client_id": "cid", "assertion": "ci-token-1", "resource": srv.URL + "/apis"}
	for k, v := range want {
		if f.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, f.Get(k), v)
		}
	}
}

func TestSessionErrorShowsCodeAndMessageNotTheToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"error":"invalid_grant","error_description":"the assertion %s was not accepted"}`, r.PostForm.Get("assertion"))
	}))
	defer srv.Close()
	s := NewSession(Config{Origin: srv.URL, ClientID: "cid", OIDC: &counterSource{}})
	_, err := s.Token(context.Background())
	if err == nil || !strings.Contains(err.Error(), "invalid_grant") || strings.Contains(err.Error(), "ci-token-1") {
		t.Fatalf("got %v", err)
	}
}

func TestSessionRejectsAnswerWithoutExpiry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"access_token":"a"}`) }))
	defer srv.Close()
	s := NewSession(Config{Origin: srv.URL, ClientID: "c", OIDC: &counterSource{}})
	if _, err := s.Token(context.Background()); err == nil {
		t.Fatal("a token with no expiry was cached")
	}
}

func apiFor(t *testing.T, h http.HandlerFunc) *API {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"access_token":"at","expires_in":900}`)
	})
	mux.HandleFunc("/apis/", h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return NewAPI(Config{Origin: srv.URL, ClientID: "c", Version: "9.9.9", OIDC: &counterSource{}})
}

func TestAPISendsBearerAndUserAgent(t *testing.T) {
	var auth, ua string
	a := apiFor(t, func(w http.ResponseWriter, r *http.Request) {
		auth, ua = r.Header.Get("Authorization"), r.Header.Get("User-Agent")
		fmt.Fprint(w, `{"data":{"id":"1","client_id":"c","name":"n"}}`)
	})
	if _, err := a.GetApplication(context.Background(), "1"); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer at" || ua != "terraform-provider-authfi/9.9.9" {
		t.Fatalf("auth=%q ua=%q", auth, ua)
	}
}

func TestAPIErrorRemovesAnEchoedSecret(t *testing.T) {
	secret := strings.Repeat("s", 50)
	a := apiFor(t, func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"error":"invalid_body","error_description":"bad value %v and token %s"}`, b["client_secret"], r.Header.Get("Authorization")[7:])
	})
	_, err := a.CreateApplication(context.Background(), CreateApplicationRequest{Name: "n", Type: "web", ClientSecret: secret})
	if err == nil || !strings.Contains(err.Error(), "invalid_body") || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "token at") {
		t.Fatalf("got %v", err)
	}
}

func TestAPIGetApplicationMissingIsNil(t *testing.T) {
	a := apiFor(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":"not_found"}`)
	})
	app, err := a.GetApplication(context.Background(), "gone")
	if app != nil || err != nil {
		t.Fatalf("got %v, %v", app, err)
	}
	if err := a.DeleteApplication(context.Background(), "gone"); err != nil {
		t.Fatalf("deleting a missing application must succeed: %v", err)
	}
}

func TestAPISetAccessGroupsAllowsEmptyOnlyWhenEmpty(t *testing.T) {
	var got map[string]any
	a := apiFor(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		fmt.Fprint(w, `{"data":{}}`)
	})
	_ = a.SetAccessGroups(context.Background(), "1", []string{"g1"})
	if got["allow_empty"] != false {
		t.Fatalf("allow_empty must be false for a non-empty set: %v", got)
	}
	_ = a.SetAccessGroups(context.Background(), "1", nil)
	if got["allow_empty"] != true || fmt.Sprint(got["group_ids"]) != "[]" {
		t.Fatalf("an explicit empty set must be sent as [] with allow_empty: %v", got)
	}
}

func TestFindGroup(t *testing.T) {
	pages := map[string]string{
		"":   `{"data":{"data":[{"id":"1","name":"staff-eu"},{"id":"2","name":"staff"}],"next_cursor":"c2","has_more":true}}`,
		"c2": `{"data":{"data":[{"id":"3","name":"Super Admins"},{"id":"4","name":"dup"}],"next_cursor":""}}`,
	}
	a := apiFor(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/regional/v1/groups" || r.URL.Query().Get("q") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, pages[r.URL.Query().Get("cursor")])
	})
	ctx := context.Background()
	if g, err := a.FindGroup(ctx, "staff"); err != nil || g.ID != "2" {
		t.Fatalf("exact name must win over a substring match: %v %v", g, err)
	}
	if g, err := a.FindGroup(ctx, "Super Admins"); err != nil || g.ID != "3" {
		t.Fatalf("second page: %v %v", g, err)
	}
	if _, err := a.FindGroup(ctx, "nobody"); err == nil {
		t.Fatal("a missing group must fail")
	}
	pages["c2"] = `{"data":{"data":[{"id":"9","name":"staff"}],"next_cursor":""}}`
	if _, err := a.FindGroup(ctx, "staff"); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Fatalf("an ambiguous name must fail: %v", err)
	}
}
