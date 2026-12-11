package runconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The MCP binding is the contract of issue #38: an operator pins a named MCP
// tool server in Matrix configuration, and an authorized run selects that name
// and gets the server mounted through ACP. A request carries no command, URL
// or environment - those exist only in the operator's configuration - so a
// caller can select nothing the operator did not approve.
//
// The run association reaches the mounted server outside model input and tool
// arguments: a runtime-owned context file whose content names the single
// currently authorized run. The file is rebound on every run and removed when
// the run ends, so a server retained across turns never carries a previous
// run's authority and a call outside a run finds no authority at all.

// MCPBindingNameMaxBytes bounds a binding name.
const MCPBindingNameMaxBytes = 64

// MCPBindingEnvName is the runtime-injected environment name under which a
// mounted server receives the run-context file path. It is not an operator
// knob and not a request field: the runtime owns both sides of it.
const MCPBindingEnvName = "MATRIX_RUN_CONTEXT_FILE"

var mcpBindingName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// NormalizeMCPBindingName validates the binding name a run selects. The name
// is a selection, never a definition.
func NormalizeMCPBindingName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", fmt.Errorf("mcp_binding must not be empty")
	case len(name) > MCPBindingNameMaxBytes:
		return "", fmt.Errorf("mcp_binding exceeds %d bytes", MCPBindingNameMaxBytes)
	case !mcpBindingName.MatchString(name):
		return "", fmt.Errorf("mcp_binding must be a lowercase name of letters, digits, hyphen or underscore")
	}
	return name, nil
}

// MCPBinding is one operator-pinned MCP tool server definition. Exactly one of
// Command or URL must be set: a local server the agent spawns, or a remote
// endpoint the agent connects to.
type MCPBinding struct {
	Name    string
	Type    string
	Command string
	Args    []string
	Env     [][2]string
	URL     string
	// Socket is the one host Unix stream socket a sandboxed run of this
	// binding may reach, projected at its own path for the run. Peer
	// credentials are preserved: the listener sees the connecting worker.
	Socket string
}

// NormalizeMCPBinding validates one operator-configured binding definition.
// An invalid definition mounts nothing: deny-by-default is the default state,
// not a mode.
func NormalizeMCPBinding(binding MCPBinding) (MCPBinding, error) {
	name, err := NormalizeMCPBindingName(binding.Name)
	if err != nil {
		return MCPBinding{}, err
	}
	binding.Name = name
	binding.Type = strings.TrimSpace(binding.Type)
	binding.Command = strings.TrimSpace(binding.Command)
	binding.URL = strings.TrimSpace(binding.URL)
	if err := validateMCPBindingEndpoint(name, binding); err != nil {
		return MCPBinding{}, err
	}
	if err := validateMCPBindingEnvironment(name, binding.Env); err != nil {
		return MCPBinding{}, err
	}
	binding.Socket = strings.TrimSpace(binding.Socket)
	if binding.Socket != "" && !filepath.IsAbs(binding.Socket) {
		return MCPBinding{}, fmt.Errorf("mcp_binding %s socket must be an absolute path", name)
	}
	for _, arg := range binding.Args {
		if strings.ContainsRune(arg, 0) {
			return MCPBinding{}, fmt.Errorf("mcp_binding %s args must not contain NUL", name)
		}
	}
	return binding, nil
}

// validateMCPBindingEndpoint keeps exactly one endpoint shape: a local server
// the agent spawns, or a remote endpoint the agent connects to.
func validateMCPBindingEndpoint(name string, binding MCPBinding) error {
	if binding.Command == "" && binding.URL == "" {
		return fmt.Errorf("mcp_binding %s must set command or url", name)
	}
	if binding.Command != "" && binding.URL != "" {
		return fmt.Errorf("mcp_binding %s must set exactly one of command or url", name)
	}
	if binding.Command != "" && filepath.Base(binding.Command) != binding.Command && !filepath.IsAbs(binding.Command) {
		return fmt.Errorf("mcp_binding %s command must be an absolute path or a bare name", name)
	}
	if binding.URL != "" && !strings.HasPrefix(binding.URL, "https://") && !strings.HasPrefix(binding.URL, "http://") {
		return fmt.Errorf("mcp_binding %s url must be an http or https URL", name)
	}
	return nil
}

// validateMCPBindingEnvironment keeps the definition's environment inside the
// contract: plain delivery names, and never the runtime's own run association
// name, which no operator knob and no request may define.
func validateMCPBindingEnvironment(name string, env [][2]string) error {
	for _, entry := range env {
		if _, err := NormalizeCredentialEnv(entry[0]); err != nil {
			return fmt.Errorf("mcp_binding %s env: %w", name, err)
		}
		if entry[0] == MCPBindingEnvName {
			return fmt.Errorf("mcp_binding %s env must not define %s: the runtime owns the run association", name, MCPBindingEnvName)
		}
	}
	return nil
}

// RunContext is the authoritative association between a mounted binding and
// the single run currently allowed to invoke it. It is written by the runtime,
// read by the server at every tool call, and it is the only statement of run
// identity that crosses the mount boundary.
type RunContext struct {
	RunID        string `json:"run_id"`
	AgentID      string `json:"agent_id"`
	BoundAt      string `json:"bound_at"`
	AuthorityKey string `json:"authority_key"`
	// CallerRef is the submitter's validated opaque correlation reference,
	// present so the mounted server can correlate the first call without
	// being told anything else. It lives only in this protected association -
	// never in model input, tool arguments, normal output or the public trace.
	CallerRef string `json:"caller_ref,omitempty"`
}

// NewRunContext builds the context for one run. The authority key is a digest
// of the run identity, its caller reference and the moment of binding: two
// runs never share it, so a retained server can tell one run from the next
// without being told which.
func NewRunContext(runID, agentID, callerRef string, now time.Time) RunContext {
	callerRef, _ = NormalizeCallerRef(callerRef)
	digest := sha256.Sum256([]byte(runID + "\x00" + agentID + "\x00" + callerRef + "\x00" + now.UTC().Format(time.RFC3339Nano)))
	return RunContext{
		CallerRef:    callerRef,
		RunID:        strings.TrimSpace(runID),
		AgentID:      strings.TrimSpace(agentID),
		BoundAt:      now.UTC().Format(time.RFC3339),
		AuthorityKey: hex.EncodeToString(digest[:]),
	}
}

// WriteRunContext rebinds the context file to one run. The file is written
// with owner-only permissions outside the workspace, because it states who may
// act and must not be writable by the work it authorizes.
func WriteRunContext(path string, context RunContext) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return fmt.Errorf("run context path must not be empty")
	}
	if strings.TrimSpace(context.RunID) == "" {
		return fmt.Errorf("run context must name a run")
	}
	// The context is fixed strings and cannot fail to marshal; the error is
	// dropped rather than kept as an unreachable branch.
	payload, _ := json.Marshal(context)
	payload = append(payload, '\n')
	temp := path + ".new"
	if err := os.WriteFile(temp, payload, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

// RemoveRunContext withdraws the authority at the end of a run. A missing file
// is success: the end state is absence, and reaching it twice is not an error.
func RemoveRunContext(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// ReadRunContext reads the current authority. A missing or unreadable file is
// reported as an error the caller must treat as "no authority", never as an
// empty authority that would authorize anything.
func ReadRunContext(path string) (RunContext, error) {
	payload, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		return RunContext{}, err
	}
	var context RunContext
	if err := json.Unmarshal(payload, &context); err != nil {
		return RunContext{}, err
	}
	if strings.TrimSpace(context.RunID) == "" {
		return RunContext{}, fmt.Errorf("run context names no run")
	}
	return context, nil
}
