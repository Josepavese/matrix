package zedacp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// InitialSessionConfigOption is one entry of the stable configOptions array on
// session setup requests. It carries the same value shape as
// session/set_config_option without the session id.
type InitialSessionConfigOption struct {
	ConfigID string                 `json:"configId"`
	Type     string                 `json:"type,omitempty"`
	Value    interface{}            `json:"value"`
	Meta     map[string]interface{} `json:"_meta,omitempty"`
}

// SessionOptionsRequest asks the agent what config options a session would
// start with, without creating or resuming it.
type SessionOptionsRequest struct {
	Cwd                   string                 `json:"cwd"`
	AdditionalDirectories []string               `json:"additionalDirectories,omitempty"`
	SessionID             string                 `json:"sessionId,omitempty"`
	Meta                  map[string]interface{} `json:"_meta,omitempty"`
}

type SessionOptionsResponse struct {
	Modes         *SessionModeState      `json:"modes,omitempty"`
	ConfigOptions []ConfigOption         `json:"configOptions,omitempty"`
	Meta          map[string]interface{} `json:"_meta,omitempty"`
}

type SetSessionTitleRequest struct {
	SessionID string                 `json:"sessionId"`
	Title     string                 `json:"title"`
	Meta      map[string]interface{} `json:"_meta,omitempty"`
}

type SetSessionTitleResponse struct {
	Title string                 `json:"title"`
	Meta  map[string]interface{} `json:"_meta,omitempty"`
}

// SessionOptions queries the option snapshot the agent would start a session
// with. The wire method never creates, resumes or mutates a session.
func (c *Client) SessionOptions(ctx context.Context, req SessionOptionsRequest) (*SessionOptionsResponse, error) {
	if strings.TrimSpace(req.Cwd) == "" {
		return nil, fmt.Errorf("ACP session/options requires cwd")
	}
	resp, err := c.doCall(ctx, "session/options", req)
	if err != nil {
		return nil, err
	}
	var res SessionOptionsResponse
	if err := decodeOptionalResult(resp.Result, &res); err != nil {
		return nil, fmt.Errorf("failed to decode session/options response: %w", err)
	}
	return &res, nil
}

// SetSessionTitle sets a session title and returns the title the agent stored.
func (c *Client) SetSessionTitle(ctx context.Context, req SetSessionTitleRequest) (*SetSessionTitleResponse, error) {
	if strings.TrimSpace(req.SessionID) == "" {
		return nil, fmt.Errorf("ACP session/set_title requires sessionId")
	}
	if strings.TrimSpace(req.Title) == "" {
		return nil, fmt.Errorf("ACP session/set_title requires a non-empty title")
	}
	resp, err := c.doCall(ctx, "session/set_title", req)
	if err != nil {
		return nil, err
	}
	var res SetSessionTitleResponse
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		return nil, fmt.Errorf("failed to decode session/set_title response: %w", err)
	}
	if strings.TrimSpace(res.Title) == "" {
		return nil, fmt.Errorf("ACP session/set_title response omitted the stored title")
	}
	return &res, nil
}

// validateInitialConfigOptions rejects malformed setup entries before they
// reach the wire: required ids, duplicate ids and boolean values that are not
// JSON booleans. Unknown ids and types stay the agent's decision, as the
// schema requires the agent to ignore unsupported entries.
func validateInitialConfigOptions(options []InitialSessionConfigOption) error {
	seen := make(map[string]struct{}, len(options))
	for _, option := range options {
		id := strings.TrimSpace(option.ConfigID)
		if id == "" {
			return fmt.Errorf("ACP initial config option requires configId")
		}
		if _, duplicate := seen[id]; duplicate {
			return fmt.Errorf("ACP initial config option %q is duplicated", id)
		}
		seen[id] = struct{}{}
		if option.Type == "boolean" {
			_, ok := option.Value.(bool)
			if !ok {
				return fmt.Errorf("ACP initial boolean config option %q requires a JSON boolean value", id)
			}
		}
	}
	return nil
}
