package agents

import (
	"errors"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/providerfailure"
	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/Josepavese/matrix/pkg/zedacp"
)

func TestClassifyProviderFailureDetectsModelUnavailable(t *testing.T) {
	err := classifyProviderFailure("codex", middleware.ProtocolEndpoint{
		Kind:      middleware.ProtocolKindACP,
		Transport: "stdio",
		Command:   "/usr/local/bin/codex-acp",
	}, "session/prompt", errors.New("stream disconnected before completion: The model `gpt-5.5` does not exist or you do not have access to it"))

	var failure *providerfailure.Failure
	if !errors.As(err, &failure) {
		t.Fatalf("expected ProviderFailure, got %T %[1]v", err)
	}
	if failure.Code != providerfailure.ModelUnavailable {
		t.Fatalf("expected model unavailable code, got %+v", failure)
	}
	if failure.RequestedModel != "gpt-5.5" {
		t.Fatalf("expected requested model extraction, got %+v", failure)
	}
	if failure.Diagnostics["adapter"] != "codex-acp" {
		t.Fatalf("expected adapter diagnostic, got %+v", failure.Diagnostics)
	}
	if failure.Diagnostics["provider_error"] == "" || failure.Diagnostics["failure_reason"] == "" {
		t.Fatalf("expected provider error diagnostics, got %+v", failure.Diagnostics)
	}
}

func TestClassifyProviderFailureRecognizesACPModelOptionRejection(t *testing.T) {
	err := classifyProviderFailure("dsh", middleware.ProtocolEndpoint{Kind: middleware.ProtocolKindACP},
		"session/set_config_option", errors.New("unknown model option: missing-model"))
	failure, ok := providerfailure.As(err)
	if !ok || failure.Code != providerfailure.ModelUnavailable {
		t.Fatalf("ACP model rejection not typed: %v", err)
	}
}

func TestModelPreflightPreservesWireMethodAndRPCRejection(t *testing.T) {
	requested := "deepseek/deepseek-flash"
	peer := &zedacp.RPCError{Code: -32602, Message: "Invalid params: model not found: " + requested,
		Data: map[string]any{"modelId": "deepseek-flash", "providerId": "deepseek"}}
	for _, tc := range []struct {
		version    int
		method     string
		negotiated string
	}{
		{zedacp.ProtocolVersionV1, acpSetConfigOptionMethod, "1"},
		{zedacp.ProtocolVersionV2, acpSetConfigOptionMethod, "2"},
	} {
		t.Run("negotiated-"+tc.negotiated, func(t *testing.T) {
			client := &acpConversationClient{client: newScriptedAuthACPClient(tc.version),
				endpoint: middleware.ProtocolEndpoint{Kind: middleware.ProtocolKindACP}}
			err := client.modelSelectionFailure(middleware.ConversationTurn{AgentID: "opencode", ModelID: requested}, peer)
			failure, ok := providerfailure.As(err)
			if !ok || failure.Code != providerfailure.ModelUnavailable || failure.Phase != tc.method || failure.RequestedModel != requested {
				t.Fatalf("wrong model failure: %v", err)
			}
			if failure.Diagnostics["negotiated_protocol_version"] != tc.negotiated ||
				failure.Diagnostics["rpc_error_code"] != "-32602" || failure.Diagnostics["rpc_error_message"] != peer.Message {
				t.Fatalf("incomplete ACP diagnostics: %+v", failure.Diagnostics)
			}
		})
	}
}

func TestClassifyProviderFailureClassifiesClientContextCancellation(t *testing.T) {
	err := classifyProviderFailure("opencode", middleware.ProtocolEndpoint{
		Kind:      middleware.ProtocolKindACP,
		Transport: "stdio",
		Command:   "/home/jose/.local/bin/opencode",
	}, "session/new", errors.New("ACP new session failed: client context cancelled"))

	var failure *providerfailure.Failure
	if !errors.As(err, &failure) {
		t.Fatalf("expected ProviderFailure, got %T %[1]v", err)
	}
	if failure.Diagnostics["failure_reason"] != "provider_client_context_cancelled" {
		t.Fatalf("expected precise failure reason, got %+v", failure.Diagnostics)
	}
	if failure.Diagnostics["provider_error"] == "" {
		t.Fatalf("expected underlying provider error, got %+v", failure.Diagnostics)
	}
}

func TestAnnotateProviderFailureAgentKeepsExistingAgent(t *testing.T) {
	err := &providerfailure.Failure{Code: providerfailure.PreflightFailed, AgentID: "codex"}

	got := annotateProviderFailureAgent(err, "opencode")

	var failure *providerfailure.Failure
	if !errors.As(got, &failure) {
		t.Fatalf("expected ProviderFailure, got %T %[1]v", got)
	}
	if failure.AgentID != "codex" {
		t.Fatalf("expected existing agent to be retained, got %+v", failure)
	}
}

func TestSessionSetupRejectionIsNeverProviderAuthentication(t *testing.T) {
	rejected := &zedacp.RPCError{Code: zedacp.ErrCodeInvalidParams, Message: "data did not match any variant of untagged enum McpServer"}
	failure, ok := providerfailure.As(classifyProviderFailure("brokk", middleware.ProtocolEndpoint{Kind: "acp"}, "session/new", rejected))
	if !ok || failure.Code != providerfailure.AgentSetupRejected {
		t.Fatalf("a rejected session setup must be an ACP setup failure, got %+v", failure)
	}
	authMarked := &zedacp.RPCError{Code: zedacp.ErrCodeInvalidParams, Message: "invalid params", Data: map[string]any{"auth_required": true}}
	failure, ok = providerfailure.As(classifyProviderFailure("brokk", middleware.ProtocolEndpoint{Kind: "acp"}, "session/new", authMarked))
	if !ok || failure.Code != providerfailure.AgentSetupRejected {
		t.Fatalf("even auth-marked text must not present a rejected setup as authentication, got %+v", failure)
	}
}
