package middleware

import "strings"

// SandboxPolicy is an explicit execution contract, independent of provider ID.
// Native permissions configure tool decisions; Container supplies OS isolation.
type SandboxPolicy struct {
	NativeContract string            `json:"native_contract,omitempty"`
	NativeProfile  string            `json:"native_profile,omitempty"`
	Container      *ContainerSandbox `json:"container,omitempty"`
	// MCPBindings is the explicit boundary configuration for operator-approved
	// MCP tool servers inside this sandbox: the names of the bindings the
	// boundary admits. Nothing else is admitted - the run request still only
	// selects a name, and the sandbox, permission policy and terminal path
	// stay in force.
	MCPBindings []string `json:"mcp_bindings,omitempty"`
	// RunCredentials is the separately declared capability for worker-owned,
	// process-bound credential references inside this sandbox. With it, a run
	// may carry a reference under the same restrictions as outside the
	// sandbox - approved variable names, immutable owner-managed file paths -
	// delivered per process and retired with the run. Without it, a sandboxed
	// worker never receives one.
	RunCredentials bool `json:"run_credentials,omitempty"`
}

// GuestFileIdentity is one approved guest file identity: the evidence that a
// sandboxed worker carries the selected store generation.
type GuestFileIdentity struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// AdmitsMCPBinding reports whether this boundary explicitly admits the named
// operator-approved binding.
func (p *SandboxPolicy) AdmitsMCPBinding(name string) bool {
	if p == nil {
		return false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, admitted := range p.MCPBindings {
		if strings.TrimSpace(admitted) == name {
			return true
		}
	}
	return false
}

// ContainerSandbox requires an existing engine, cached Linux image, and explicit
// persistent state directory. Matrix never installs prerequisites or pulls images.
type ContainerSandbox struct {
	Engine          string `json:"engine"`
	Image           string `json:"image"`
	WorkspaceAccess string `json:"workspace_access"`
	Network         string `json:"network"`
	StateDir        string `json:"state_dir"`
	User            string `json:"user"`
	MemoryBytes     uint64 `json:"memory_bytes"`
	CPUs            uint32 `json:"cpus"`
	Pids            uint32 `json:"pids"`
}

// SandboxExecutionEvidence is produced after inspecting an owned container.
// It attests engine settings/capabilities, not provider tool-policy precedence.
type SandboxExecutionEvidence struct {
	Mechanism       string `json:"mechanism"`
	Verification    string `json:"verification"`
	ImageID         string `json:"image_id"`
	WorkspaceAccess string `json:"workspace_access"`
	Network         string `json:"network"`
}

type SandboxExecutionReporter interface {
	SandboxExecutionEvidence() SandboxExecutionEvidence
}
