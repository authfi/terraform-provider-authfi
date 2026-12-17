package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

const agentsPath = "/ai/auth"

// AgentBinding ties an agent to the workload it runs as, through a trusted OIDC issuer of the project.
type AgentBinding struct {
	Kind         string            `json:"kind"`
	OIDCIssuerID string            `json:"oidc_issuer_id"`
	OIDCSubject  string            `json:"oidc_subject"`
	OIDCClaims   map[string]string `json:"oidc_claims,omitempty"`
}

// RegisterAgentRequest is the body that registers an agent. It carries no key and no secret.
type RegisterAgentRequest struct {
	Name             string        `json:"name"`
	Type             string        `json:"type"`
	ApprovalGroupID  string        `json:"approval_group_id"`
	Framework        string        `json:"framework,omitempty"`
	FrameworkVersion string        `json:"framework_version,omitempty"`
	Description      string        `json:"description,omitempty"`
	Binding          *AgentBinding `json:"binding,omitempty"`
}

// Agent is an agent as the agents API returns it. Only the fields the provider manages are decoded, so nothing else the
// server may send, such as key material, is ever held.
type Agent struct {
	AgentID          string `json:"agent_id"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	Status           string `json:"status"`
	ApprovalGroupID  string `json:"approval_group_id"`
	Framework        string `json:"framework"`
	FrameworkVersion string `json:"framework_version"`
	Description      string `json:"description"`
	CreatedBy        string `json:"created_by"`
	WIMSEID          string `json:"wimse_id"`
}

// RegisterAgent registers an agent and returns its id. Everything else the answer holds is dropped.
func (a *API) RegisterAgent(ctx context.Context, in RegisterAgentRequest) (string, error) {
	var out data[struct {
		AgentID string `json:"agent_id"`
	}]
	if err := a.do(ctx, http.MethodPost, agentsPath+"/register", in, &out); err != nil {
		return "", err
	}
	return out.Data.AgentID, nil
}

// GetAgent reads an agent; it returns nil when the agent does not exist.
func (a *API) GetAgent(ctx context.Context, id string) (*Agent, error) {
	var out data[Agent]
	if err := a.do(ctx, http.MethodGet, agentsPath+"/"+url.PathEscape(id), nil, &out); err != nil {
		if NotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &out.Data, nil
}

// DeleteAgent deletes an agent; one that is already gone is not an error.
func (a *API) DeleteAgent(ctx context.Context, id string) error {
	err := a.do(ctx, http.MethodDelete, agentsPath+"/"+url.PathEscape(id), nil, nil)
	if NotFound(err) {
		return nil
	}
	return err
}

// Forbidden reports whether err is a 403 answer, and returns its code.
func Forbidden(err error) (code string, ok bool) {
	var e *APIError
	if errors.As(err, &e) && e.Status == http.StatusForbidden {
		return e.Code, true
	}
	return "", false
}
