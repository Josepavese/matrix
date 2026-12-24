package zedacp

import (
	"context"
	"encoding/json"
	"fmt"
)

func (c *Client) NewSession(ctx context.Context, req NewSessionRequest) (*NewSessionResponse, error) {
	if err := validateInitialConfigOptions(req.ConfigOptions); err != nil {
		return nil, err
	}
	req.McpServers = shapeMCPServers(req.McpServers, c.AuthenticatedProtocolVersion())
	resp, err := c.doCall(ctx, "session/new", req)
	if err != nil {
		return nil, err
	}
	var res NewSessionResponse
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		return nil, fmt.Errorf("failed to decode new session response: %w", err)
	}
	return &res, nil
}

func (c *Client) LoadSession(ctx context.Context, req LoadSessionRequest, observer SessionObserver) (*LoadSessionResponse, error) {
	if err := validateInitialConfigOptions(req.ConfigOptions); err != nil {
		return nil, err
	}
	removeObserver := c.registerObserver(req.SessionID, observer)
	defer removeObserver()
	req.McpServers = shapeMCPServers(req.McpServers, c.AuthenticatedProtocolVersion())
	resp, err := c.doCall(ctx, "session/load", req)
	if err != nil {
		return nil, err
	}
	var res LoadSessionResponse
	if err := decodeOptionalResult(resp.Result, &res); err != nil {
		return nil, fmt.Errorf("failed to decode session/load response: %w", err)
	}
	if err := c.waitObserverIdle(ctx, req.SessionID, observer); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) ResumeSession(ctx context.Context, req ResumeSessionRequest) (*ResumeSessionResponse, error) {
	if err := validateInitialConfigOptions(req.ConfigOptions); err != nil {
		return nil, err
	}
	req.McpServers = shapeMCPServers(req.McpServers, c.AuthenticatedProtocolVersion())
	resp, err := c.doCall(ctx, "session/resume", req)
	if err != nil {
		return nil, err
	}
	var res ResumeSessionResponse
	if err := decodeOptionalResult(resp.Result, &res); err != nil {
		return nil, fmt.Errorf("failed to decode session/resume response: %w", err)
	}
	if err := c.drainSessionNotifications(ctx, req.SessionID); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) ForkSession(ctx context.Context, req ForkSessionRequest) (*ForkSessionResponse, error) {
	if err := validateInitialConfigOptions(req.ConfigOptions); err != nil {
		return nil, err
	}
	resp, err := c.doCall(ctx, "session/fork", req)
	if err != nil {
		return nil, err
	}
	var res ForkSessionResponse
	if err := decodeOptionalResult(resp.Result, &res); err != nil {
		return nil, fmt.Errorf("failed to decode session/fork response: %w", err)
	}
	return &res, nil
}
