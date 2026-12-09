package runapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Josepavese/matrix/internal/logic/runconfig"
	"github.com/Josepavese/matrix/internal/logic/runtrace"
	"github.com/Josepavese/matrix/internal/middleware"
)

func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Error("matrix http response encode failed", "error", err)
	}
}

func requireAPIKey(w http.ResponseWriter, r *http.Request, apiKey string) bool {
	if apiKey == "" {
		return true
	}
	if requestAPIKey(r) != apiKey {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func requestAPIKey(r *http.Request) string {
	if key := strings.TrimSpace(r.Header.Get("X-Matrix-Key")); key != "" {
		return key
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[len("bearer "):])
	}
	return ""
}

func requireJSONContentType(w http.ResponseWriter, r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "Unsupported Media Type: application/json required", http.StatusUnsupportedMediaType)
		return false
	}
	return true
}

func parseRunResource(path string) (string, string, bool) {
	rest := strings.TrimPrefix(path, RunResourcePrefixV1)
	if rest == path {
		return "", "", false
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func normalizeRunExecutionMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case runtrace.ExecutionModeAsync:
		return runtrace.ExecutionModeAsync
	case runtrace.ExecutionModeStream:
		return runtrace.ExecutionModeStream
	default:
		return runtrace.ExecutionModeSync
	}
}

func (s *Server) resolveProtocol(agentID string) string {
	if s.endpointResolver == nil || strings.TrimSpace(agentID) == "" {
		return "matrix"
	}
	endpoint, err := s.endpointResolver.GetAgentEndpoint(agentID)
	if err != nil || endpoint.Kind == "" {
		return "matrix"
	}
	return string(endpoint.Kind)
}

// runAuthorityBinding is one mounted binding's live authority: the runtime
// path its server reads and the run currently allowed to invoke it.
type runAuthorityBinding struct {
	path  string
	runID string
}

// bindRunAuthority rebinds one mounted binding to a run and returns the
// binding to withdraw at the end of that run. A binding already serving
// another live run fails explicitly instead of silently re-attributing that
// run's calls to this one.
func (s *Server) bindRunAuthority(req runRequest, agentID, runID string) (runAuthorityBinding, error) {
	if strings.TrimSpace(s.runAuthorityDir) == "" {
		return runAuthorityBinding{}, fmt.Errorf("MCP binding %q cannot be bound: no runtime run-association directory is configured", strings.TrimSpace(req.MCPBinding))
	}
	name := strings.TrimSpace(req.MCPBinding)
	path := runAuthorityContextPath(s.runAuthorityDir, agentID, req.WorkspacePath, name)
	s.runAuthorityMu.Lock()
	defer s.runAuthorityMu.Unlock()
	if owner, held := s.runAuthorityOwners[path]; held && owner != runID {
		return runAuthorityBinding{}, fmt.Errorf("MCP binding %q is bound to run %s and cannot serve another run at the same time", name, owner)
	}
	// The directory is runtime-owned: create it with owner-only permissions
	// and never inherit a looser one.
	if err := os.MkdirAll(s.runAuthorityDir, 0o700); err != nil {
		return runAuthorityBinding{}, fmt.Errorf("MCP binding %q run association: %w", name, err)
	}
	context := runconfig.NewRunContext(runID, agentID, req.CallerRef, time.Now())
	if err := runconfig.WriteRunContext(path, context); err != nil {
		return runAuthorityBinding{}, fmt.Errorf("MCP binding %q run association: %w", name, err)
	}
	s.runAuthorityOwners[path] = runID
	return runAuthorityBinding{path: path, runID: runID}, nil
}

// withdrawRunAuthority removes the authority at the end of the run. The end
// state is absence: a server retained across runs finds no authority between
// them, and a call after cancel is denied by construction.
func (s *Server) withdrawRunAuthority(binding runAuthorityBinding) {
	if binding.path == "" {
		return
	}
	s.runAuthorityMu.Lock()
	defer s.runAuthorityMu.Unlock()
	if s.runAuthorityOwners[binding.path] != binding.runID {
		return
	}
	delete(s.runAuthorityOwners, binding.path)
	if err := runconfig.RemoveRunContext(binding.path); err != nil {
		slog.Warn("failed to withdraw run authority", "event", "run_authority_withdraw_failed", "path", binding.path, "error", err)
	}
}

// runAuthorityContextPath is the stable context file one mounted binding
// reads. It is derived from the agent, the workspace and the binding name:
// one mount, one file, one authority at a time.
func runAuthorityContextPath(dir, agentID, workspace, binding string) string {
	digest := sha256.Sum256([]byte(agentID + "\x00" + filepath.Clean(workspace) + "\x00" + binding))
	return filepath.Join(dir, "mcp-"+binding+"-"+hex.EncodeToString(digest[:8])+".json")
}

// credentialCapableEndpoint reports whether the agent is launched the only way
// a credential reference may be delivered: a local ACP stdio child this worker
// starts itself. Anything else - another protocol kind, a remote transport, a
// sandboxed target - fails closed.
func (s *Server) credentialCapableEndpoint(agentID string) bool {
	endpoint, ok := s.localACPEndpoint(agentID)
	if !ok {
		return false
	}
	// A sandboxed worker receives a reference only when its boundary declared
	// the capability; the delivery, ownership and retirement restrictions are
	// the same either way.
	return endpoint.Sandbox == nil || endpoint.Sandbox.RunCredentials
}

// mcpCapableEndpoint reports whether a named operator-approved MCP binding may
// mount on this agent: the same local-launch capability, extended to a
// sandboxed worker whose boundary explicitly admits the binding by name.
func (s *Server) mcpCapableEndpoint(agentID, bindingName string) bool {
	endpoint, ok := s.localACPEndpoint(agentID)
	if !ok {
		return false
	}
	if endpoint.Sandbox == nil {
		return true
	}
	return endpoint.Sandbox.AdmitsMCPBinding(bindingName)
}

func (s *Server) localACPEndpoint(agentID string) (middleware.ProtocolEndpoint, bool) {
	if s.endpointResolver == nil || strings.TrimSpace(agentID) == "" {
		return middleware.ProtocolEndpoint{}, false
	}
	endpoint, err := s.endpointResolver.GetAgentEndpoint(agentID)
	if err != nil {
		return middleware.ProtocolEndpoint{}, false
	}
	return endpoint, endpoint.Kind == "acp" && strings.EqualFold(strings.TrimSpace(endpoint.Transport), "stdio")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func parsePositiveInt(raw string) int {
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed <= 0 {
		return 0
	}
	return parsed
}

func credentialEnv(ref *runCredentialRef) string {
	if ref == nil {
		return ""
	}
	return ref.Env
}

func credentialPath(ref *runCredentialRef) string {
	if ref == nil {
		return ""
	}
	return ref.Path
}
