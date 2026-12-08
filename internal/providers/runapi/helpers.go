package runapi

import (
	"encoding/json"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/runtrace"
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

// credentialCapableEndpoint reports whether the agent is launched the only way
// a credential reference may be delivered: a local ACP stdio child this worker
// starts itself. Anything else - another protocol kind, a remote transport, a
// sandboxed target - fails closed.
func (s *Server) credentialCapableEndpoint(agentID string) bool {
	if s.endpointResolver == nil || strings.TrimSpace(agentID) == "" {
		return false
	}
	endpoint, err := s.endpointResolver.GetAgentEndpoint(agentID)
	if err != nil {
		return false
	}
	return endpoint.Kind == "acp" && strings.EqualFold(strings.TrimSpace(endpoint.Transport), "stdio") && endpoint.Sandbox == nil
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
