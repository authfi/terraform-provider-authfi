package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

const apiBase = "/apis/regional/v1"

// API calls the project's API with the keyless session's token.
type API struct {
	cfg     Config
	session *Session
	hc      *http.Client
}

// NewAPI returns the API client for cfg.
func NewAPI(cfg Config) *API {
	s := NewSession(cfg)
	return &API{cfg: cfg, session: s, hc: s.hc}
}

// Origin is the project origin the client talks to.
func (a *API) Origin() string { return a.cfg.Origin }

// Project is the project slug, empty when an endpoint was given.
func (a *API) Project() string { return a.cfg.Project }

// Token returns a current access token.
func (a *API) Token(ctx context.Context) (string, error) { return a.session.Token(ctx) }

// HTTPClient is the guarded HTTP client.
func (a *API) HTTPClient() *http.Client { return a.hc }

// APIError is an error answer of the server: its status and its code and message, never a request body.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	switch {
	case e.Code != "" && e.Message != "":
		return fmt.Sprintf("%s: %s (status %d)", e.Code, e.Message, e.Status)
	case e.Code != "":
		return fmt.Sprintf("%s (status %d)", e.Code, e.Status)
	}
	return fmt.Sprintf("the request was refused (status %d)", e.Status)
}

// NotFound reports whether err is a 404 answer.
func NotFound(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// do sends one request. secrets are values that must never appear in an error: the body that carries them is sent once and
// any echo of them in an answer is removed.
func (a *API) do(ctx context.Context, method, path string, in, out any, secrets ...string) error {
	var rd io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return errors.New("could not encode the request")
		}
		rd = bytes.NewReader(b)
	}
	tok, err := a.session.Token(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, a.cfg.Origin+apiBase+path, rd)
	if err != nil {
		return errors.New("could not build the request")
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", a.session.UserAgent())
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.hc.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %s", transportReason(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return errors.New("the response could not be read")
	}
	tflog.Debug(ctx, "authfi request", map[string]any{"method": method, "path": path, "status": resp.StatusCode})
	if resp.StatusCode >= 300 {
		return apiError(resp.StatusCode, body, append(secrets, tok)...)
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return errors.New("the response was not understood")
	}
	return nil
}

func apiError(status int, body []byte, secrets ...string) error {
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &e)
	clean := func(s string) string {
		for _, sec := range secrets {
			if sec != "" {
				s = strings.ReplaceAll(s, sec, "[removed]")
			}
		}
		if len(s) > maxMessage {
			s = s[:maxMessage] + "..."
		}
		return s
	}
	return &APIError{Status: status, Code: clean(e.Error), Message: clean(e.Description)}
}

// Application is an OAuth application as the applications API returns it.
type Application struct {
	ID                           string   `json:"id"`
	ClientID                     string   `json:"client_id"`
	Name                         string   `json:"name"`
	Type                         string   `json:"type"`
	RedirectURIs                 []string `json:"redirect_uris"`
	AllowedScopes                []string `json:"allowed_scopes"`
	PKCERequired                 bool     `json:"pkce_required"`
	GroupsClaim                  bool     `json:"groups_claim"`
	IDTokenSignedResponseAlg     string   `json:"id_token_signed_response_alg"`
	AccessTokenSignedResponseAlg string   `json:"access_token_signed_response_alg"`
	Confidential                 bool     `json:"confidential"`
}

// CreateApplicationRequest is the body that creates an application. ClientSecret travels in this one request and nowhere else.
type CreateApplicationRequest struct {
	Name                         string   `json:"name"`
	Type                         string   `json:"type"`
	RedirectURIs                 []string `json:"redirect_uris"`
	AllowedScopes                []string `json:"allowed_scopes"`
	PKCERequired                 bool     `json:"pkce_required"`
	GroupsClaim                  bool     `json:"groups_claim"`
	IDTokenSignedResponseAlg     string   `json:"id_token_signed_response_alg"`
	AccessTokenSignedResponseAlg string   `json:"access_token_signed_response_alg"`
	ClientSecret                 string   `json:"client_secret,omitempty"`
}

// UpdateApplicationRequest is the partial update of an application; a nil field is left as it is.
type UpdateApplicationRequest struct {
	IsActive                     *bool     `json:"is_active,omitempty"`
	Name                         *string   `json:"name,omitempty"`
	RedirectURIs                 *[]string `json:"redirect_uris,omitempty"`
	AllowedScopes                *[]string `json:"allowed_scopes,omitempty"`
	PKCERequired                 *bool     `json:"pkce_required,omitempty"`
	GroupsClaim                  *bool     `json:"groups_claim,omitempty"`
	IDTokenSignedResponseAlg     *string   `json:"id_token_signed_response_alg,omitempty"`
	AccessTokenSignedResponseAlg *string   `json:"access_token_signed_response_alg,omitempty"`
}

type data[T any] struct {
	Data T `json:"data"`
}

// CreateApplication creates an application. Any secret the server answers with is dropped.
func (a *API) CreateApplication(ctx context.Context, in CreateApplicationRequest) (*Application, error) {
	var out data[struct {
		Application Application `json:"application"`
	}]
	if err := a.do(ctx, http.MethodPost, "/applications", in, &out, in.ClientSecret); err != nil {
		return nil, err
	}
	return &out.Data.Application, nil
}

// GetApplication reads an application; it returns nil when the application does not exist.
func (a *API) GetApplication(ctx context.Context, id string) (*Application, error) {
	var out data[Application]
	if err := a.do(ctx, http.MethodGet, "/applications/"+url.PathEscape(id), nil, &out); err != nil {
		if NotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &out.Data, nil
}

// UpdateApplication changes the fields of an application that are set in in.
func (a *API) UpdateApplication(ctx context.Context, id string, in UpdateApplicationRequest) (*Application, error) {
	var out data[Application]
	if err := a.do(ctx, http.MethodPatch, "/applications/"+url.PathEscape(id), in, &out); err != nil {
		return nil, err
	}
	return &out.Data, nil
}

// DeleteApplication deletes an application; one that is already gone is not an error.
func (a *API) DeleteApplication(ctx context.Context, id string) error {
	err := a.do(ctx, http.MethodDelete, "/applications/"+url.PathEscape(id), nil, nil)
	if NotFound(err) {
		return nil
	}
	return err
}

// RotateSecret replaces the application's secret with secret. The secret is sent in this request only.
func (a *API) RotateSecret(ctx context.Context, id, secret string) error {
	body := struct {
		ClientSecret string `json:"client_secret"`
	}{secret}
	return a.do(ctx, http.MethodPost, "/applications/"+url.PathEscape(id)+"/rotate-secret", body, nil, secret)
}

// AccessGroups returns the ids of the groups that may sign in to the application.
func (a *API) AccessGroups(ctx context.Context, id string) ([]string, error) {
	var out data[struct {
		GroupIDs []string `json:"group_ids"`
	}]
	if err := a.do(ctx, http.MethodGet, "/applications/"+url.PathEscape(id)+"/access-groups", nil, &out); err != nil {
		return nil, err
	}
	return out.Data.GroupIDs, nil
}

// SetAccessGroups makes ids exactly the groups that may sign in to the application. An empty set is sent only when asked for.
func (a *API) SetAccessGroups(ctx context.Context, id string, ids []string) error {
	if ids == nil {
		ids = []string{}
	}
	body := struct {
		GroupIDs   []string `json:"group_ids"`
		AllowEmpty bool     `json:"allow_empty"`
	}{ids, len(ids) == 0}
	return a.do(ctx, http.MethodPut, "/applications/"+url.PathEscape(id)+"/access-groups", body, nil)
}

// GroupRef is a group of the project, by id and name.
type GroupRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FindGroup returns the one group named name. A missing or ambiguous name is an error.
func (a *API) FindGroup(ctx context.Context, name string) (*GroupRef, error) {
	var found []GroupRef
	cursor := ""
	for page := 0; page < 100; page++ {
		q := url.Values{"q": {name}, "limit": {"100"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var out data[struct {
			Data       []GroupRef `json:"data"`
			NextCursor string     `json:"next_cursor"`
		}]
		if err := a.do(ctx, http.MethodGet, "/groups?"+q.Encode(), nil, &out); err != nil {
			return nil, err
		}
		for _, g := range out.Data.Data {
			if g.Name == name {
				found = append(found, g)
			}
		}
		if out.Data.NextCursor == "" {
			break
		}
		cursor = out.Data.NextCursor
	}
	switch len(found) {
	case 1:
		return &found[0], nil
	case 0:
		return nil, fmt.Errorf("no group is named %q", name)
	}
	return nil, fmt.Errorf("more than one group is named %q", name)
}
