package agents

import (
	"errors"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/providerfailure"
	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/Josepavese/matrix/pkg/zedacp"
)

func classifyProviderFailure(agentID string, endpoint middleware.ProtocolEndpoint, phase string, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := providerfailure.As(err); ok {
		return err
	}

	code, message, model := failureClassification(phase, err)

	return &providerfailure.Failure{
		Code:           code,
		Message:        message,
		AgentID:        agentID,
		Protocol:       string(endpoint.Kind),
		Phase:          phase,
		RequestedModel: model,
		Diagnostics:    providerfailure.Diagnostics(endpoint, err),
		Err:            err,
	}
}

// failureClassification decides what a failed call to the peer means. The
// order is the contract: a rejected session setup is a shape problem on the
// wire and is decided before every heuristic below, so no message text can
// ever present it as a provider authentication failure.
func failureClassification(phase string, err error) (code, message, model string) {
	code, message = providerfailure.DefaultClassification(phase, err)
	errText := err.Error()
	lower := strings.ToLower(errText)
	switch {
	case isSessionSetupRejection(phase, err):
		return providerfailure.AgentSetupRejected, "the agent rejected the session setup parameters", ""
	case strings.Contains(lower, "does not advertise additionaldirectories"):
		return providerfailure.AdditionalDirectoriesUnsupported, "agent does not support the requested additional directories", ""
	case strings.Contains(lower, "directory not authorized") || strings.Contains(lower, "workspace not trusted") || strings.Contains(lower, "untrusted workspace"):
		return providerfailure.WorkspaceRejected, "provider refused the requested workspace; complete the provider trust flow", ""
	case zedacp.IsAuthenticationRequired(err):
		// ACP v2's structured signal, checked before the text heuristics.
		return providerfailure.AuthMismatch, "the agent requires authentication before this request", ""
	case isModelUnavailableError(err):
		return providerfailure.ModelUnavailable, "configured provider model is unavailable through the selected adapter", extractBacktickModel(errText)
	case isToolPermissionDenial(lower):
		return providerfailure.ProviderToolPermissionDenied, "provider aborted the turn after a tool permission was denied", ""
	case isProviderAuthError(lower):
		return providerfailure.AuthMismatch, "provider authentication failed or does not match the selected adapter", ""
	}
	return code, message, ""
}

func modelErrorMessage(err error) string {
	var rpcFailure *zedacp.RPCError
	if errors.As(err, &rpcFailure) {
		return strings.ToLower(rpcFailure.Message)
	}
	return strings.ToLower(err.Error())
}

func annotateProviderFailureAgent(err error, agentID string) error {
	failure, ok := providerfailure.As(err)
	if !ok || failure.AgentID != "" {
		return err
	}
	next := *failure
	next.AgentID = agentID
	return &next
}

// isSessionSetupRejection reports a peer that answered a session setup call
// with an invalid-parameters rejection: the shape Matrix sent did not match
// what that agent accepts.
func isSessionSetupRejection(phase string, err error) bool {
	switch phase {
	case "session/new", "session/load", "session/resume":
	default:
		return false
	}
	var rpcErr *zedacp.RPCError
	return errors.As(err, &rpcErr) && rpcErr != nil && rpcErr.Code == zedacp.ErrCodeInvalidParams
}

func isModelUnavailableError(err error) bool {
	lower := modelErrorMessage(err)
	return !isProviderAuthError(lower) && strings.Contains(lower, "model") &&
		(strings.Contains(lower, "does not exist") ||
			strings.Contains(lower, "model not found") ||
			strings.Contains(lower, "unavailable") ||
			strings.Contains(lower, "unknown model option") ||
			strings.Contains(lower, "do not have access") ||
			strings.Contains(lower, "not have access"))
}

// toolPermissionDenialSignals are the structured or protocol-shaped phrases a
// provider uses when it aborts a turn because a tool permission was denied. They
// are matched lowercased against the provider's error text; the plain "permission
// denied" phrase is also accepted because providers emit it without any tool
// noun, and an authentication refusal is excluded separately below. The final
// entries are Matrix's own denial wording for client-side fs/terminal methods,
// which the peer may echo into the abort it reports.
var toolPermissionDenialSignals = []string{
	"tool_permission_denied",
	"tool permission denied",
	"tool permission",
	"permission_denied",
	"permission denied",
	"user rejected",
	"rejected permission",
	"permission rejected",
	"denied permission",
	"user denied",
	"denied by user",
	"tool call rejected",
	"tool call was rejected",
	"rejected tool call",
	"agent.trust_mode is false",
}

// authenticationSignals mark a refusal as an authentication failure rather than a
// tool-permission denial. A provider that says both — for example "permission
// denied: invalid api key" — is an auth failure: the caller fixes credentials,
// not the tool policy. This is the conservative side of the classification,
// since a false tool-permission diagnosis would send a consumer looking for a
// denied tool that never existed.
var authenticationSignals = []string{
	"auth",
	"unauthorized",
	"forbidden",
	"api key",
	"apikey",
	"credential",
	"401",
	"403",
	"token",
	"login",
	"sign in",
}

// isToolPermissionDenial reports whether a provider turn error is evidenced as a
// denial of a tool permission. It never makes an error into a denial: only the
// provider's own words count, and authentication evidence always wins.
func isToolPermissionDenial(lower string) bool {
	if matchesAny(lower, authenticationSignals) {
		return false
	}
	return matchesAny(lower, toolPermissionDenialSignals)
}

func matchesAny(lower string, signals []string) bool {
	for _, signal := range signals {
		if strings.Contains(lower, signal) {
			return true
		}
	}
	return false
}

func isProviderAuthError(lower string) bool {
	return strings.Contains(lower, "auth") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "invalid api key")
}

func extractBacktickModel(text string) string {
	start := strings.Index(text, "`")
	if start < 0 {
		return ""
	}
	rest := text[start+1:]
	end := strings.Index(rest, "`")
	if end < 0 {
		return ""
	}
	return rest[:end]
}
