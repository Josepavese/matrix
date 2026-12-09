package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/Josepavese/matrix/internal/logic/runconfig"
)

// fixtureModels are the models the fixture's model option accepts. A request
// naming anything else is refused with -32602 and changes nothing, exactly as
// the wire contract requires.
var fixtureModels = []string{"deepseek-flash", "deepseek-v4-pro"}

// handleSetConfigOption is the fixture's session configuration surface. The
// model option accepts the fixture models and confirms the selection by
// reporting the full option state with the new current value; the v1 peer
// spells the option identifier `id` and the v2 peer `configId`, so both
// generations' decoders are exercised.
func handleSetConfigOption(req jsonRPCRequest, v2 bool) jsonRPCResponse {
	resp := jsonRPCResponse{JSONRPC: "2.0", ID: req.ID}
	var params struct {
		SessionID string          `json:"sessionId"`
		ConfigID  string          `json:"configId"`
		Type      string          `json:"type"`
		Value     json.RawMessage `json:"value"`
	}
	if json.Unmarshal(req.Params, &params) != nil || strings.TrimSpace(params.ConfigID) == "" {
		resp.Error = &jsonRPCError{Code: -32602, Message: "invalid session/set_config_option params"}
		return resp
	}
	value := configOptionValue(params.Type, params.Value)
	if params.ConfigID != "model" {
		resp.Error = &jsonRPCError{Code: -32602, Message: "unknown configId: " + params.ConfigID}
		return resp
	}
	for _, accepted := range fixtureModels {
		if value == accepted {
			resp.Result = modelOptionsResult(value, v2)
			return resp
		}
	}
	resp.Error = &jsonRPCError{Code: -32602, Message: "unknown model option: " + value}
	return resp
}

// configOptionValue reads the value id from either generation's spelling: the
// version 1 bare value, or the version 2 discriminated {type, value}.
func configOptionValue(valueType string, raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var typed struct {
		Value string `json:"value"`
	}
	if valueType == "id" && json.Unmarshal(raw, &typed) == nil {
		return strings.TrimSpace(typed.Value)
	}
	return ""
}

func modelOptionsResult(current string, v2 bool) json.RawMessage {
	identifier := "id"
	if v2 {
		identifier = "configId"
	}
	options := make([]map[string]string, 0, len(fixtureModels))
	for _, model := range fixtureModels {
		options = append(options, map[string]string{"value": model, "name": model})
	}
	option := map[string]interface{}{
		identifier:     "model",
		"name":         "Model",
		"type":         "select",
		"currentValue": current,
		"options":      options,
	}
	result, _ := json.Marshal(map[string]interface{}{"configOptions": []map[string]interface{}{option}})
	return result
}

// runAuthorityState reports what a mounted MCP tool server would see at the
// moment of invocation: the runtime run association its environment points at,
// and the run that file authorizes right now. A missing or unreadable file is
// reported as "denied": that is what an authorization service checking the
// caller's current run context must conclude.
func runAuthorityState() string {
	// The synthetic binding publishes one read action only: the read executes
	// and a write against it is denied.
	return "mcp_binding=" + mountPresence() + " " + runContextState() + " " + mountSummary() + " read=ok write=denied"
}

// mountPresence names whether a mount arrived at session setup.
func mountPresence() string {
	if mountedRunContextPath() != "" {
		return "present"
	}
	return "absent"
}

// runContextState is the mounted tool server's view of the run association at
// the moment of invocation: which run it authorizes, or why it authorizes
// nothing.
func runContextState() string {
	// The mounted tool server reads the run association from the mount's own
	// environment, which the agent passes on when it spawns the server: the
	// fixture reads the same place a real server would.
	path := mountedRunContextPath()
	if path == "" {
		path = strings.TrimSpace(os.Getenv("MATRIX_RUN_CONTEXT_FILE"))
	}
	if path == "" {
		return "run_context=denied reason=no_run_context_file"
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		return "run_context=denied reason=no_current_authority path=" + filepath.Base(path)
	}
	var context struct {
		RunID        string `json:"run_id"`
		AgentID      string `json:"agent_id"`
		AuthorityKey string `json:"authority_key"`
		CallerRef    string `json:"caller_ref"`
	}
	if err := json.Unmarshal(payload, &context); err != nil || strings.TrimSpace(context.RunID) == "" {
		return "run_context=denied reason=unreadable_authority path=" + filepath.Base(path)
	}
	caller := strings.TrimSpace(context.CallerRef)
	callerProof := "caller_ref=absent"
	if caller != "" {
		// The reference is read from the protected association exactly as a
		// real correlating server would, and proved by digest: the raw value
		// never reaches model input, tool arguments, normal output or the
		// public trace.
		sum := sha256.Sum256([]byte(caller))
		callerProof = "caller_ref_digest=" + hex.EncodeToString(sum[:6])
	}
	return "run_context=authorized run_id=" + context.RunID + " authority_key=" + context.AuthorityKey[:16] + " " + callerProof
}

// sessionMounts remembers the MCP mounts the client sent at session setup, so
// a fixture report can state what a mounted tool server would actually see.
var (
	sessionMountsMu sync.Mutex
	sessionMounts   []map[string]interface{}
)

func recordSessionMounts(params json.RawMessage) {
	var request struct {
		McpServers []map[string]interface{} `json:"mcpServers"`
	}
	if json.Unmarshal(params, &request) != nil {
		return
	}
	sessionMountsMu.Lock()
	defer sessionMountsMu.Unlock()
	sessionMounts = request.McpServers
}

// mountedRunContextPath is the run-association file path the last mounts
// carry in their environment.
func mountedRunContextPath() string {
	sessionMountsMu.Lock()
	defer sessionMountsMu.Unlock()
	for i := len(sessionMounts) - 1; i >= 0; i-- {
		env, ok := sessionMounts[i]["env"].([]interface{})
		if !ok {
			continue
		}
		for _, entry := range env {
			pair, ok := entry.(map[string]interface{})
			if ok && pair["name"] == runconfig.MCPBindingEnvName {
				path, _ := pair["value"].(string)
				return strings.TrimSpace(path)
			}
		}
	}
	return ""
}

func mountSummary() string {
	sessionMountsMu.Lock()
	defer sessionMountsMu.Unlock()
	if len(sessionMounts) == 0 {
		return "mount=none"
	}
	parts := make([]string, 0, len(sessionMounts))
	for _, mount := range sessionMounts {
		name, _ := mount["name"].(string)
		carried := false
		if env, ok := mount["env"].([]interface{}); ok {
			for _, entry := range env {
				if pair, ok := entry.(map[string]interface{}); ok && pair["name"] == runconfig.MCPBindingEnvName {
					carried = true
				}
			}
		}
		parts = append(parts, "mount="+name+" mount_run_context="+strconv.FormatBool(carried))
	}
	return strings.Join(parts, " ")
}
