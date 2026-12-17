package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const (
	// KeylessGuidance tells a person how to sign the provider in.
	KeylessGuidance = "AuthFI uses keyless sign-in: run Terraform in GitHub Actions with `permissions: id-token: write`, " +
		"or provide the job's OIDC token through AUTHFI_OIDC_TOKEN_FILE or AUTHFI_OIDC_TOKEN."
	maxTokenBytes = 16 << 10
)

// OIDCSource returns a fresh OIDC token of the CI job, audience the project origin.
type OIDCSource interface {
	Token(ctx context.Context) (string, error)
}

// NewOIDCSource picks where the CI token comes from, in order: tokenFile, AUTHFI_OIDC_TOKEN_FILE, AUTHFI_OIDC_TOKEN, then
// GitHub Actions (ACTIONS_ID_TOKEN_REQUEST_URL with ACTIONS_ID_TOKEN_REQUEST_TOKEN), asked for audience origin.
func NewOIDCSource(tokenFile, origin string, getenv func(string) string, hc *http.Client) (OIDCSource, error) {
	if tokenFile == "" {
		tokenFile = getenv("AUTHFI_OIDC_TOKEN_FILE")
	}
	if tokenFile != "" {
		return fileSource{path: tokenFile}, nil
	}
	if t := strings.TrimSpace(getenv("AUTHFI_OIDC_TOKEN")); t != "" {
		return staticSource{token: t}, nil
	}
	reqURL, reqTok := getenv("ACTIONS_ID_TOKEN_REQUEST_URL"), getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN")
	if reqURL != "" && reqTok != "" {
		u, err := url.Parse(reqURL)
		if err != nil || u.Host == "" || !(u.Scheme == "https" || (u.Scheme == "http" && isLoopback(u.Hostname()))) {
			return nil, errors.New("ACTIONS_ID_TOKEN_REQUEST_URL must be an https URL")
		}
		return githubSource{reqURL: u, reqToken: reqTok, audience: origin, hc: hc}, nil
	}
	return nil, errors.New("no CI token is available. " + KeylessGuidance)
}

type staticSource struct{ token string }

func (s staticSource) Token(context.Context) (string, error) { return s.token, nil }

type fileSource struct{ path string }

func (s fileSource) Token(context.Context) (string, error) {
	f, err := os.Open(s.path)
	if err != nil {
		return "", errors.New("the OIDC token file could not be opened")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxTokenBytes+1))
	if err != nil || len(b) > maxTokenBytes {
		return "", errors.New("the OIDC token file could not be read")
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", errors.New("the OIDC token file is empty")
	}
	return t, nil
}

type githubSource struct {
	reqURL   *url.URL
	reqToken string
	audience string
	hc       *http.Client
}

func (s githubSource) Token(ctx context.Context) (string, error) {
	u := *s.reqURL
	q := u.Query()
	q.Set("audience", s.audience)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", errors.New("could not build the CI token request")
	}
	req.Header.Set("Authorization", "Bearer "+s.reqToken)
	req.Header.Set("Accept", "application/json")
	resp, err := s.hc.Do(req)
	if err != nil {
		return "", errors.New("the CI job's OIDC token could not be requested")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the CI job's OIDC token was refused (status %d). %s", resp.StatusCode, KeylessGuidance)
	}
	var out struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxTokenBytes)).Decode(&out); err != nil || out.Value == "" {
		return "", errors.New("the CI job's OIDC token response was not understood")
	}
	return out.Value, nil
}
