package zedacp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
)

// Authentication status is the stable state-query surface that schema-v1.36.0
// and schema-v2.0.0-beta.5 added to both protocol generations: the agent
// method auth/status, the client notification auth/status_update, and the
// agent capability that gates both. The wire shapes are identical in v1 and v2,
// so this surface has no generation split.
//
// The wire types below carry every field the schema defines, including the
// account fields the specification reserves for display. Callers that log or
// export a report must follow the schema's rule: name, email and organization
// are never logged and never sent elsewhere.

// Auth states reported by auth/status and auth/status_update.
const (
	AuthStateAuthenticated   = "authenticated"
	AuthStateUnauthenticated = "unauthenticated"
	AuthStateNotRequired     = "not_required"
	AuthStateUnknown         = "unknown"
)

// AuthStatusRequest asks the agent for its current authentication status. It
// has no parameters of its own.
type AuthStatusRequest struct {
	Meta map[string]interface{} `json:"_meta,omitempty"`
}

// AuthStatusResponse reports whether the user needs to sign in and which
// accounts the agent uses. State is required; accounts are display-only.
type AuthStatusResponse struct {
	State    string                 `json:"state"`
	Accounts []AuthAccount          `json:"accounts,omitempty"`
	Meta     map[string]interface{} `json:"_meta,omitempty"`
}

// AuthAccount is one account or credential the agent has configured. Every
// field is for display only and none may hold a secret; the specification
// forbids logging or exporting Name, Email and Organization.
type AuthAccount struct {
	Label        string `json:"label"`
	Description  string `json:"description,omitempty"`
	Active       *bool  `json:"active,omitempty"`
	Name         string `json:"name,omitempty"`
	Email        string `json:"email,omitempty"`
	Organization string `json:"organization,omitempty"`
}

// AuthStatusUpdateNotification is the snapshot the agent sends when its
// authentication status changes. Each notification is a complete snapshot that
// replaces the status the client holds, and it applies to the whole connection.
type AuthStatusUpdateNotification struct {
	State    string                 `json:"state"`
	Accounts []AuthAccount          `json:"accounts,omitempty"`
	Meta     map[string]interface{} `json:"_meta,omitempty"`
}

// NormalizeAuthState reduces a reported state to the value the specification
// requires for every decision: a state the client does not recognize is
// treated as "unknown", never as authenticated or unauthenticated.
func NormalizeAuthState(state string) string {
	switch strings.TrimSpace(state) {
	case AuthStateAuthenticated, AuthStateUnauthenticated, AuthStateNotRequired:
		return strings.TrimSpace(state)
	case AuthStateUnknown, "":
		return AuthStateUnknown
	default:
		return AuthStateUnknown
	}
}

// SupportsAuthStatus reports whether the agent advertised the auth.status
// capability. The specification makes the capability the gate: a client must
// not call auth/status without it.
func (r *InitializeResponse) SupportsAuthStatus() bool {
	if r == nil {
		return false
	}
	auth, ok := r.Capabilities["auth"].(map[string]interface{})
	if !ok {
		return false
	}
	status, present := auth["status"]
	return present && status != nil
}

// handleAuthStatusUpdate records an authentication status snapshot. The state
// is the decision-relevant field and is what gets logged; the account name,
// email and organization fields are display-only and the specification forbids
// logging or exporting them, so they are deliberately not logged here.
func (c *Client) handleAuthStatusUpdate(notif *jsonRPCResponse) {
	var update AuthStatusUpdateNotification
	if err := json.Unmarshal(notif.Params, &update); err != nil {
		slog.Warn("acp auth status update could not be decoded", "event", "acp_auth_status_update_invalid", "error", err)
		return
	}
	slog.Info("acp auth status update", "event", "acp_auth_status_update",
		"state", NormalizeAuthState(update.State), "accounts", len(update.Accounts))
}

// AuthStatus queries the agent's authentication status. Call it only when the
// agent advertised the auth.status capability; an agent must never answer this
// method with an authentication-required error, because clients call it to
// learn whether authentication is required.
func (c *Client) AuthStatus(ctx context.Context) (*AuthStatusResponse, error) {
	resp, err := c.doCall(ctx, "auth/status", AuthStatusRequest{})
	if err != nil {
		return nil, err
	}
	var res AuthStatusResponse
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		return nil, fmt.Errorf("failed to decode auth status response: %w", err)
	}
	res.State = NormalizeAuthState(res.State)
	return &res, nil
}
