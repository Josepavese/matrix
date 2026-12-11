package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/config"
	"github.com/Josepavese/matrix/internal/logic/runconfig"
)

// The operator-pinned MCP tool server definitions live under
// mcp_binding.<name>.<field> keys: command, args, url, type and env. The
// configuration is the approval - a run selects a name and nothing else - so
// every definition is assembled and validated here, and a definition that does
// not validate mounts nothing instead of mounting something half-understood.

var mcpBindingFields = map[string]bool{
	"socket":  true,
	"command": true, "args": true, "url": true, "type": true, "env": true,
}

// loadMCPBindings assembles the approved definitions from configuration. An
// invalid definition is refused at set time; if one is ever reached here
// invalid, it is dropped and reported loudly, and the run that selects it
// fails explicitly instead of mounting it.
func loadMCPBindings(config *config.Manager, log *slog.Logger) map[string]runconfig.MCPBinding {
	bindings := map[string]runconfig.MCPBinding{}
	keys, err := config.List()
	if err != nil {
		log.Error("cannot list configuration for MCP bindings", "event", "mcp_bindings_list_failed", "error", err)
		return bindings
	}
	drafts := map[string]runconfig.MCPBinding{}
	for _, key := range keys {
		if !strings.HasPrefix(key, "mcp_binding.") {
			continue
		}
		name, field, ok := strings.Cut(strings.TrimPrefix(key, "mcp_binding."), ".")
		if !ok || !mcpBindingFields[field] {
			log.Error("unknown MCP binding configuration key", "event", "mcp_binding_key_invalid", "key", key)
			continue
		}
		draft := drafts[name]
		draft.Name = name
		if applyMCPBindingField(&draft, field, config.GetWithDefault(key, "")) {
			drafts[name] = draft
			continue
		}
		log.Error("invalid mcp_binding value", "event", "mcp_binding_value_invalid", "key", key)
		delete(drafts, name)
	}
	for name, draft := range drafts {
		binding, err := runconfig.NormalizeMCPBinding(draft)
		if err != nil {
			log.Error("invalid MCP binding definition mounts nothing", "event", "mcp_binding_invalid", "binding", name, "error", err)
			continue
		}
		bindings[binding.Name] = binding
	}
	return bindings
}

// applyMCPBindingField parses one configured field into a definition and
// reports whether the value was well-formed. A malformed field withdraws the
// whole definition: a half-parsed binding mounts nothing.
func applyMCPBindingField(draft *runconfig.MCPBinding, field, value string) bool {
	switch field {
	case "command":
		draft.Command = value
	case "url":
		draft.URL = value
	case "socket":
		draft.Socket = value
	case "type":
		draft.Type = value
	case "args":
		if err := json.Unmarshal([]byte(value), &draft.Args); err != nil {
			return false
		}
	case "env":
		var entries map[string]string
		if err := json.Unmarshal([]byte(value), &entries); err != nil {
			return false
		}
		draft.Env = draft.Env[:0]
		for envName, envValue := range entries {
			draft.Env = append(draft.Env, [2]string{envName, envValue})
		}
	default:
		return false
	}
	return true
}

// validateMCPBindingSetting checks one mcp_binding.<name>.<field> setting at
// set time. The definition's overall validity - command or url, and never both
// - is enforced when the bindings load, because it spans several keys.
func validateMCPBindingSetting(key, value string) error {
	if !strings.HasPrefix(key, "mcp_binding.") {
		return nil
	}
	rest := strings.TrimPrefix(key, "mcp_binding.")
	name, field, ok := strings.Cut(rest, ".")
	if !ok {
		return fmt.Errorf("mcp_binding settings must be mcp_binding.<name>.<field>")
	}
	if _, err := runconfig.NormalizeMCPBindingName(name); err != nil {
		return err
	}
	if !mcpBindingFields[field] {
		return fmt.Errorf("mcp_binding field must be one of command, args, url, type, env or socket")
	}
	switch field {
	case "args":
		var args []string
		if err := json.Unmarshal([]byte(value), &args); err != nil {
			return fmt.Errorf("mcp_binding args must be a JSON array of strings: %w", err)
		}
	case "env":
		var entries map[string]string
		if err := json.Unmarshal([]byte(value), &entries); err != nil {
			return fmt.Errorf("mcp_binding env must be a JSON object of name/value strings: %w", err)
		}
		for envName := range entries {
			if envName == runconfig.MCPBindingEnvName {
				return fmt.Errorf("mcp_binding env must not define %s: the runtime owns the run association", runconfig.MCPBindingEnvName)
			}
		}
	}
	return nil
}
