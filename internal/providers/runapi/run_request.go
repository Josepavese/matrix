package runapi

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/agentlaunch"
	"github.com/Josepavese/matrix/internal/logic/runconfig"
	"github.com/Josepavese/matrix/internal/logic/sidecar"
	"github.com/Josepavese/matrix/internal/logic/strictjson"
	"github.com/Josepavese/matrix/internal/middleware"
)

func decodeRunRequest(w http.ResponseWriter, r *http.Request) (runRequest, bool) {
	// The body is decoded into memory before anything in it can be checked, so the
	// read is capped before the decoder sees it. An oversized body is answered as
	// its own case by writeRunRequestDecodeError, not as one of the json failures.
	r.Body = http.MaxBytesReader(w, r.Body, runRequestMaxBytes)
	var req runRequest
	if err := strictjson.Decode(r.Body, &req); err != nil {
		writeRunRequestDecodeError(w, err)
		return runRequest{}, false
	}
	if strings.TrimSpace(req.ChannelID) == "" || req.Input.Empty() {
		http.Error(w, "Bad Request: channel_id and input are required", http.StatusBadRequest)
		return runRequest{}, false
	}
	req.SidecarCapsules = sidecar.NormalizeCapsules(req.SidecarCapsules)
	if err := sidecar.ValidateCapsules(req.SidecarCapsules); err != nil {
		http.Error(w, "Bad Request: "+err.Error(), http.StatusBadRequest)
		return runRequest{}, false
	}
	additionalDirectories, err := runconfig.NormalizeAdditionalDirectories(req.AdditionalDirectories)
	if err != nil {
		http.Error(w, "Bad Request: "+err.Error(), http.StatusBadRequest)
		return runRequest{}, false
	}
	req.AdditionalDirectories = additionalDirectories
	if ok := normalizeRunReferences(w, &req); !ok {
		return runRequest{}, false
	}
	callerRef, err := runconfig.NormalizeCallerRef(req.CallerRef)
	if err != nil {
		http.Error(w, "Bad Request: "+err.Error(), http.StatusBadRequest)
		return runRequest{}, false
	}
	req.CallerRef = callerRef
	if !validateRunModels(w, &req) {
		return runRequest{}, false
	}
	if req.WorkspacePolicy != "" && req.WorkspacePolicy != "require_grant" {
		http.Error(w, "Bad Request: workspace_policy must be require_grant", http.StatusBadRequest)
		return runRequest{}, false
	}
	return req, true
}

func validateRunModels(w http.ResponseWriter, req *runRequest) bool {
	req.ModelID = strings.TrimSpace(req.ModelID)
	req.FallbackModelID = strings.TrimSpace(req.FallbackModelID)
	if len(req.ModelID) > 128 {
		http.Error(w, "Bad Request: model_id exceeds 128 bytes", http.StatusBadRequest)
		return false
	}
	if req.FallbackModelID != "" && (req.ModelID == "" || req.FallbackModelID == req.ModelID || len(req.FallbackModelID) > 128) {
		http.Error(w, "Bad Request: fallback_model_id requires a different model_id and at most 128 bytes", http.StatusBadRequest)
		return false
	}
	return true
}

// modelIDConflictMessage names the agent the request was refused for and the
// action that resolves it. The previous text said only that model_id belongs to
// ACP agents, which left the caller holding a rule instead of a next step: it
// did not say which agent had been resolved, so a caller who believed they were
// addressing an ACP agent had nothing to check.
//
// The remedies are worded to match the runtime status the operator sees for the
// same window — agentmgr reports a registered-but-unapplied agent as
// "pending_apply" with "restart the daemon or wait for the next refresh", and a
// local ACP stdio reports "deferred_on_demand" instead, since for those
// nothing has to be applied — so the 409 and the status do not send the
// operator in two directions.
func modelIDConflictMessage(agentID string) string {
	agent := "the requested agent"
	if name := strings.TrimSpace(agentID); name != "" {
		agent = fmt.Sprintf("agent %q", name)
	}
	return "Conflict: " + agent + " is not served as an ACP agent right now, so model_id is not supported; " +
		middleware.RegistrationRemedyThen("retry")
}

func (s *Server) prepareRunAgentConfig(w http.ResponseWriter, req *runRequest, agentID string) bool {
	// A credential reference is a local launch capability: it is delivered to
	// the ACP stdio child this worker starts, and nothing else. Any other
	// transport or target fails closed instead of carrying the reference.
	if req.CredentialRef != nil && !s.credentialCapableEndpoint(agentID) {
		http.Error(w, "Conflict: credential_ref requires a local ACP stdio agent; this agent is launched through another transport or target", http.StatusConflict)
		return false
	}
	// An MCP binding mounts into the local ACP stdio child and its run
	// association reaches the mounted server through runtime-owned state:
	// the same local-launch capability a credential reference needs, and the
	// same fail-closed answer for anything else - except a sandboxed worker
	// whose boundary explicitly admits the named binding, which is the
	// qualified sandbox path.
	if req.MCPBinding != "" && !s.mcpCapableEndpoint(agentID, req.MCPBinding) {
		http.Error(w, "Conflict: mcp_binding requires a local ACP stdio agent or a sandbox boundary that admits the binding by name; this agent is launched through another transport or target", http.StatusConflict)
		return false
	}
	if req.ModelID != "" && s.endpointResolver != nil && s.resolveProtocol(agentID) != "acp" {
		http.Error(w, modelIDConflictMessage(agentID), http.StatusConflict)
		return false
	}
	declared := agentlaunch.DeclaredConfigKeysForAgent(s.endpointResolver, agentID)
	args, err := agentlaunch.ReasoningEffortArgs(declared, req.AgentConfig.ModelReasoningEffort, req.CodexConfig.ModelReasoningEffort)
	if err != nil {
		http.Error(w, "Bad Request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	req.agentLaunchArgs = append(req.agentLaunchArgs, args...)
	if s.endpointResolver != nil {
		if _, err := agentlaunch.ResolveForAgent(s.endpointResolver, agentID, req.agentLaunchArgs...); err != nil {
			http.Error(w, "Conflict: agent launch policy is not applicable: "+err.Error(), http.StatusConflict)
			return false
		}
	}
	return true
}

// normalizeRunReferences validates the run-bound references a request may
// carry: the credential reference and the selection of one operator-pinned MCP
// binding. The binding is a name and nothing else: no command, URL or
// environment may enter through the request.
func normalizeRunReferences(w http.ResponseWriter, req *runRequest) bool {
	if !normalizeRunCredential(w, req) {
		return false
	}
	return normalizeRunMCPBinding(w, req)
}

func normalizeRunMCPBinding(w http.ResponseWriter, req *runRequest) bool {
	if req.MCPBinding == "" {
		return true
	}
	name, err := runconfig.NormalizeMCPBindingName(req.MCPBinding)
	if err != nil {
		http.Error(w, "Bad Request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	req.MCPBinding = name
	return true
}

// normalizeRunCredential validates the run-bound credential reference and the
// only lifecycle it may be bound to: one ephemeral run with its own one-shot
// process. The reference is a delivery name and a sealed path; the value never
// enters Matrix.
func normalizeRunCredential(w http.ResponseWriter, req *runRequest) bool {
	if req.CredentialRef == nil {
		return true
	}
	env, err := runconfig.NormalizeCredentialEnv(req.CredentialRef.Env)
	if err != nil {
		http.Error(w, "Bad Request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	path, err := runconfig.NormalizeCredentialPath(req.CredentialRef.Path)
	if err != nil {
		http.Error(w, "Bad Request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	req.CredentialRef.Env, req.CredentialRef.Path = env, path
	// The reference is bound to one run and its one-shot process on every
	// session policy. An ephemeral run deletes its session with it; a durable
	// run resumes the caller's persisted session and still tears the process
	// down and retires the reference after the run. The turn is strict either
	// way: if the session cannot be resumed, the run fails instead of
	// silently starting a different one.
	return true
}
