package middleware

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// TerminalLauncherPolicy is the worker-scoped, owner-pinned allowlist of local
// launchers a governed terminal/create may run when trust mode is disabled.
// It is default-deny: only the exact absolute paths the worker owner pinned
// are exposed, so an agent reaches no shell wrapper, no PATH-lookup name and no
// executable it chose itself. The policy grants nothing beyond the launch: the
// downstream broker still authorizes the call, and the run's caller reference
// travels with the execution as before.
type TerminalLauncherPolicy struct {
	allowed []string
}

// MaxTerminalLaunchers bounds the owner's pin list.
const MaxTerminalLaunchers = 32

// ParseTerminalLauncherPolicy validates the configured pin list. The value is
// a JSON array of exact canonical absolute executable paths. Empty input pins
// no launchers; an invalid document is an error, never a permissive fallback.
func ParseTerminalLauncherPolicy(raw string) (TerminalLauncherPolicy, error) {
	if strings.TrimSpace(raw) == "" {
		return TerminalLauncherPolicy{}, nil
	}
	var entries []string
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return TerminalLauncherPolicy{}, fmt.Errorf("agent.terminal_launchers must be a JSON array of absolute paths: %w", err)
	}
	policy := TerminalLauncherPolicy{}
	seen := map[string]bool{}
	for _, entry := range entries {
		path, err := normalizePinnedLauncher(entry)
		if err != nil {
			return TerminalLauncherPolicy{}, err
		}
		if seen[path] {
			continue
		}
		seen[path] = true
		policy.allowed = append(policy.allowed, path)
		if len(policy.allowed) > MaxTerminalLaunchers {
			return TerminalLauncherPolicy{}, fmt.Errorf("agent.terminal_launchers pins more than %d launchers", MaxTerminalLaunchers)
		}
	}
	return policy, nil
}

// normalizePinnedLauncher requires the exact absolute path the owner wrote: the
// pin is the command string itself, so it must already be canonical. A
// relative spelling, a PATH-lookup name or a path with traversal segments is
// refused rather than resolved into an executable the owner never named.
func normalizePinnedLauncher(entry string) (string, error) {
	path := strings.TrimSpace(entry)
	switch {
	case path == "":
		return "", fmt.Errorf("agent.terminal_launchers entries must not be empty")
	case strings.ContainsRune(path, 0):
		return "", fmt.Errorf("agent.terminal_launchers entries must not contain NUL")
	case len(path) > 4096:
		return "", fmt.Errorf("agent.terminal_launchers entries must not exceed 4096 bytes")
	case !filepath.IsAbs(path):
		return "", fmt.Errorf("agent.terminal_launchers entry %q must be an absolute path", entry)
	case filepath.Clean(path) != path:
		return "", fmt.Errorf("agent.terminal_launchers entry %q must be a canonical absolute path", entry)
	}
	return path, nil
}

// Allows reports whether a command names a pinned launcher. The comparison is
// byte-exact with the owner's pin, so the string the policy checked is the
// string the process provider executes: a noncanonical spelling of a pinned
// path, a symlink, a bare name and every unpinned path answer no and the
// default stays deny.
func (p TerminalLauncherPolicy) Allows(command string) bool {
	if command == "" {
		return false
	}
	for _, allowed := range p.allowed {
		if command == allowed {
			return true
		}
	}
	return false
}

// AllowsCommandLine reports whether a structured command line names a pinned
// launcher. The line equals a pin, or begins with a pin followed by the
// argument separator: the executable is the owner's pin and the arguments are
// the launcher's own input, exactly as on terminal/create where they pass
// through to the broker. A quoted spelling, a noncanonical path, an unpinned
// executable and every other line answer no.
func (p TerminalLauncherPolicy) AllowsCommandLine(commandLine string) bool {
	commandLine = strings.TrimSpace(commandLine)
	if commandLine == "" {
		return false
	}
	if p.Allows(commandLine) {
		return true
	}
	for _, allowed := range p.allowed {
		if !strings.HasPrefix(commandLine, allowed) {
			continue
		}
		if separator := commandLine[len(allowed):]; separator != "" && (separator[0] == ' ' || separator[0] == '\t') {
			return true
		}
	}
	return false
}

// Empty reports whether the worker pinned no launchers at all.
func (p TerminalLauncherPolicy) Empty() bool { return len(p.allowed) == 0 }
