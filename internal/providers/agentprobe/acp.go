package agentprobe

import (
	"context"
	"fmt"

	"github.com/Josepavese/matrix/internal/logic/agentdoctor"
	"github.com/Josepavese/matrix/internal/logic/agentlaunch"
	"github.com/Josepavese/matrix/internal/logic/providerfailure"
	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/Josepavese/matrix/pkg/zedacp"
)

// ACPInitializeVersion verifies the ACP initialize handshake and reports the
// generation the peer agreed to plus its authentication status when it
// advertises the stable auth.status capability. An empty configured version
// negotiates the highest generation Matrix supports; a configured pin
// restricts the request, so doctor and runtime probe the same path an
// operation would take.
func ACPInitializeVersion(ctx context.Context, endpoint middleware.ProtocolEndpoint) (agentdoctor.HandshakeResult, error) {
	requested, err := zedacp.ConfiguredProtocolVersion(endpoint.ProtocolVersion)
	if err != nil {
		return agentdoctor.HandshakeResult{}, providerfailure.NewPreflight("", endpoint, "initialize", err)
	}
	resolved, err := agentlaunch.ResolveEndpoint("", endpoint)
	if err != nil {
		return agentdoctor.HandshakeResult{}, err
	}
	endpoint = resolved.Endpoint
	if endpoint.Sandbox != nil && endpoint.Sandbox.Container != nil {
		return agentdoctor.HandshakeResult{}, fmt.Errorf("container sandbox handshake requires an explicit workspace; use matrix sandbox doctor --workspace")
	}
	command, args := agentlaunch.PrepareStdio(endpoint.Command, endpoint.Args, endpoint.EnvIsolation)
	transport, err := zedacp.NewStdioTransport(ctx, command, endpoint.Env, args...)
	if err != nil {
		return agentdoctor.HandshakeResult{}, providerfailure.NewPreflight("", endpoint, "initialize", err)
	}
	client := zedacp.NewClient(ctx, transport)
	defer client.Close()
	response, err := client.Initialize(ctx, zedacp.InitializeRequest{
		ProtocolVersion: requested,
		ClientInfo:      map[string]interface{}{"name": "matrix", "version": "1.0"},
	})
	if err != nil {
		return agentdoctor.HandshakeResult{}, providerfailure.NewPreflight("", endpoint, "initialize", fmt.Errorf("ACP initialize failed: %w", err))
	}
	agreed := client.AuthenticatedProtocolVersion()
	if err := zedacp.ValidateInitializeResponse(response, agreed); err != nil {
		return agentdoctor.HandshakeResult{}, providerfailure.NewPreflight("", endpoint, "initialize", err)
	}
	return agentdoctor.HandshakeResult{
		ProtocolVersion: agreed,
		AuthStatus:      authStatusReport(ctx, client, response),
	}, nil
}

// authStatusReport queries the peer's authentication status when it advertised
// the capability and reduces it to what a doctor report may carry. The
// specification makes name, email and organization display-only and forbids
// logging or exporting them, so the report keeps label, description and the
// active flag only.
func authStatusReport(ctx context.Context, client *zedacp.Client, response *zedacp.InitializeResponse) map[string]any {
	if !response.SupportsAuthStatus() {
		return nil
	}
	status, err := client.AuthStatus(ctx)
	if err != nil {
		return map[string]any{"state": zedacp.AuthStateUnknown, "query_error": err.Error()}
	}
	accounts := make([]map[string]any, 0, len(status.Accounts))
	for _, account := range status.Accounts {
		entry := map[string]any{"label": account.Label}
		if account.Description != "" {
			entry["description"] = account.Description
		}
		if account.Active != nil {
			entry["active"] = *account.Active
		}
		accounts = append(accounts, entry)
	}
	report := map[string]any{"state": status.State}
	if len(accounts) > 0 {
		report["accounts"] = accounts
	}
	return report
}
