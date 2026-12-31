package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/authfi/terraform-provider-authfi/internal/client"
)

// recorded is one request the fake project received.
type recorded struct {
	Method, Path, Body string
}

// fakeProject is a minimal stand-in for a project's API.
type fakeProject struct {
	srv *httptest.Server

	mu           sync.Mutex
	apps         map[string]map[string]any
	groups       map[string][]string
	reqs         []recorded
	echoError    bool
	fail         map[string]int // handler name -> status to answer
	groupsStatus int
	groupList    []map[string]string
	nextID       int
}

func newFakeProject(t *testing.T) *fakeProject {
	t.Helper()
	f := &fakeProject{apps: map[string]map[string]any{}, groups: map[string][]string{}, fail: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"access_token":"access-token-value","token_type":"Bearer","expires_in":900}`)
	})
	const b = "/apis/regional/v1"
	mux.HandleFunc("POST "+b+"/applications", f.create)
	mux.HandleFunc("GET "+b+"/applications/{id}", f.get)
	mux.HandleFunc("PATCH "+b+"/applications/{id}", f.patch)
	mux.HandleFunc("DELETE "+b+"/applications/{id}", f.del)
	mux.HandleFunc("POST "+b+"/applications/{id}/rotate-secret", f.rotate)
	mux.HandleFunc("GET "+b+"/applications/{id}/access-groups", f.getGroups)
	mux.HandleFunc("PUT "+b+"/applications/{id}/access-groups", f.putGroups)
	mux.HandleFunc("GET "+b+"/groups", func(w http.ResponseWriter, r *http.Request) {
		if f.groupsStatus != 0 {
			f.reply(w, f.groupsStatus, map[string]string{"error": "forbidden", "error_description": "missing read:groups"})
			return
		}
		q := r.URL.Query().Get("q")
		var out []map[string]string
		for _, g := range f.groupList {
			if strings.Contains(g["name"], q) {
				out = append(out, g)
			}
		}
		f.reply(w, 200, map[string]any{"data": map[string]any{"data": out, "has_more": false}})
	})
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

func (f *fakeProject) reply(w http.ResponseWriter, status int, v any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeProject) public(a map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range a {
		if k != "client_secret" {
			out[k] = v
		}
	}
	return out
}

// failed answers with an injected error for the named handler and reports whether it did.
func (f *fakeProject) failed(w http.ResponseWriter, name string) bool {
	if st := f.fail[name]; st != 0 {
		f.reply(w, st, map[string]string{"error": "server_error", "error_description": "injected failure"})
		return true
	}
	return false
}

func (f *fakeProject) create(w http.ResponseWriter, r *http.Request) {
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	if f.echoError {
		f.reply(w, 400, map[string]string{"error": "invalid_body", "error_description": fmt.Sprintf("rejected value %v", in["client_secret"])})
		return
	}
	f.mu.Lock()
	f.nextID++
	id := fmt.Sprintf("app-%d", f.nextID)
	in["id"], in["client_id"] = id, "cid-"+id
	in["is_active"] = true
	f.apps[id] = in
	f.mu.Unlock()
	f.reply(w, 201, map[string]any{"data": map[string]any{"application": f.public(in)}})
}

func (f *fakeProject) get(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	a, ok := f.apps[r.PathValue("id")]
	f.mu.Unlock()
	if !ok {
		f.reply(w, 404, map[string]string{"error": "not_found"})
		return
	}
	f.reply(w, 200, map[string]any{"data": f.public(a)})
}

func (f *fakeProject) patch(w http.ResponseWriter, r *http.Request) {
	if f.failed(w, "patch") {
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	if in["is_active"] == true && f.failed(w, "switchOn") {
		return
	}
	f.mu.Lock()
	a, ok := f.apps[r.PathValue("id")]
	if ok {
		for k, v := range in {
			a[k] = v
		}
	}
	f.mu.Unlock()
	if !ok {
		f.reply(w, 404, map[string]string{"error": "not_found"})
		return
	}
	f.reply(w, 200, map[string]any{"data": f.public(a)})
}

func (f *fakeProject) del(w http.ResponseWriter, r *http.Request) {
	if f.failed(w, "delete") {
		return
	}
	f.mu.Lock()
	delete(f.apps, r.PathValue("id"))
	f.mu.Unlock()
	w.WriteHeader(204)
}

func (f *fakeProject) rotate(w http.ResponseWriter, r *http.Request) {
	if f.failed(w, "rotate") {
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.mu.Lock()
	a, ok := f.apps[r.PathValue("id")]
	if ok {
		a["client_secret"] = in["client_secret"]
	}
	f.mu.Unlock()
	if !ok {
		f.reply(w, 404, map[string]string{"error": "not_found"})
		return
	}
	f.reply(w, 200, map[string]any{"data": map[string]any{"application": f.public(a)}})
}

func (f *fakeProject) getGroups(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	ids := append([]string{}, f.groups[r.PathValue("id")]...)
	f.mu.Unlock()
	f.reply(w, 200, map[string]any{"data": map[string]any{"group_ids": ids}})
}

func (f *fakeProject) putGroups(w http.ResponseWriter, r *http.Request) {
	if f.failed(w, "putGroups") {
		return
	}
	var in struct {
		GroupIDs []string `json:"group_ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.mu.Lock()
	f.groups[r.PathValue("id")] = in.GroupIDs
	f.mu.Unlock()
	f.reply(w, 200, map[string]any{"data": map[string]any{"group_ids": in.GroupIDs}})
}

// requests returns the recorded requests of one method and path suffix.
func (f *fakeProject) requests(method, suffix string) []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recorded
	for _, r := range f.reqs {
		if r.Method == method && strings.HasSuffix(r.Path, suffix) {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeProject) client(t *testing.T) *client.Client {
	t.Helper()
	getenv := func(k string) string {
		switch k {
		case "AUTHFI_OIDC_TOKEN":
			return "ci-job-token"
		case "AUTHFI_ENDPOINT":
			return f.srv.URL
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
