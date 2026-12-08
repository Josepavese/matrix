package middleware

import (
	"encoding/json"
	"fmt"
	"strings"
)

// CredentialEnvPolicy is the worker-scoped, owner-pinned allowlist of
// environment names that may carry a run-bound credential reference into an
// ACP child process. It is default-deny: with no pin configured, no reference
// is ever delivered. The policy names the delivery channel only - the value
// stays in the owner's sealed file - and it grants no authority over what the
// launched agent may do.
type CredentialEnvPolicy struct {
	allowed []string
}

// MaxCredentialEnvNames bounds the owner's pin list.
const MaxCredentialEnvNames = 32

// ParseCredentialEnvPolicy validates the configured pin list. The value is a
// JSON array of environment variable names. Empty input pins nothing; an
// invalid document is an error, never a permissive fallback.
func ParseCredentialEnvPolicy(raw string) (CredentialEnvPolicy, error) {
	if strings.TrimSpace(raw) == "" {
		return CredentialEnvPolicy{}, nil
	}
	var entries []string
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return CredentialEnvPolicy{}, fmt.Errorf("agent.credential_env must be a JSON array of environment variable names: %w", err)
	}
	policy := CredentialEnvPolicy{}
	seen := map[string]bool{}
	for _, entry := range entries {
		name := strings.TrimSpace(entry)
		switch {
		case name == "":
			return CredentialEnvPolicy{}, fmt.Errorf("agent.credential_env entries must not be empty")
		case strings.ContainsRune(name, 0):
			return CredentialEnvPolicy{}, fmt.Errorf("agent.credential_env entries must not contain NUL")
		case len(name) > 128:
			return CredentialEnvPolicy{}, fmt.Errorf("agent.credential_env entries must not exceed 128 bytes")
		case strings.ContainsAny(name, "= \t"):
			return CredentialEnvPolicy{}, fmt.Errorf("agent.credential_env entry %q must be an environment variable name", entry)
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		policy.allowed = append(policy.allowed, name)
		if len(policy.allowed) > MaxCredentialEnvNames {
			return CredentialEnvPolicy{}, fmt.Errorf("agent.credential_env pins more than %d names", MaxCredentialEnvNames)
		}
	}
	return policy, nil
}

// Allows reports whether the owner pinned this delivery name. The comparison
// is byte-exact with the owner's pin.
func (p CredentialEnvPolicy) Allows(name string) bool {
	if name == "" {
		return false
	}
	for _, allowed := range p.allowed {
		if name == allowed {
			return true
		}
	}
	return false
}

// Empty reports whether the worker pinned no delivery names.
func (p CredentialEnvPolicy) Empty() bool { return len(p.allowed) == 0 }
