package agents

import (
	"encoding/json"
	"fmt"

	"github.com/Josepavese/matrix/internal/logic/runconfig"
	"github.com/Josepavese/matrix/internal/middleware"
)

type terminalCreateRequest struct {
	SessionID       string
	Command         string
	Args            []string
	Env             []string
	WorkDir         string
	OutputByteLimit int
}

func (h *defaultRequestHandler) parseTerminalCreateRequest(params json.RawMessage) (terminalCreateRequest, error) {
	var raw struct {
		SessionID string   `json:"sessionId"`
		Command   string   `json:"command"`
		Args      []string `json:"args"`
		Cwd       string   `json:"cwd"`
		Env       []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"env"`
		OutputByteLimit int `json:"outputByteLimit"`
	}
	if err := json.Unmarshal(params, &raw); err != nil {
		return terminalCreateRequest{}, fmt.Errorf("invalid terminal/create params: %w", err)
	}
	if raw.Command == "" {
		return terminalCreateRequest{}, fmt.Errorf("terminal/create requires a 'command' field")
	}
	workDir := h.cwd
	if raw.Cwd != "" {
		if resolved := h.resolvePath(raw.Cwd); resolved != "" {
			workDir = resolved
		}
	}
	env := make([]string, 0, len(raw.Env))
	for _, item := range raw.Env {
		// The runtime owns CallerRefEnv: an agent cannot present one.
		if item.Name == "" || item.Name == runconfig.CallerRefEnv {
			continue
		}
		env = append(env, item.Name+"="+item.Value)
	}
	return terminalCreateRequest{
		SessionID:       raw.SessionID,
		Command:         raw.Command,
		Args:            raw.Args,
		Env:             env,
		WorkDir:         workDir,
		OutputByteLimit: raw.OutputByteLimit,
	}, nil
}

// commandSpec carries the run-bound caller reference as the last environment
// entry of this execution only, so it overrides any inherited value and an
// unbound execution carries an empty one.
func (r terminalCreateRequest) commandSpec(callerRef string) middleware.CommandSpec {
	return middleware.CommandSpec{Runner: r.Command, Args: r.Args, Dir: r.WorkDir, Env: append(r.Env, runconfig.CallerRefEnv+"="+callerRef)}
}

// strictCommandSpec is the owner-pinned policy launch: the exact canonical
// executable the policy checked, and an environment the runtime assembles -
// the daemon's own environment plus the run-owned reference entry, with no
// entry the request supplied. The launcher enforces its policy on inputs the
// runtime lets through, not on inputs the caller smuggled into its process.
func (r terminalCreateRequest) strictCommandSpec(callerRef string) middleware.CommandSpec {
	return middleware.CommandSpec{
		Runner: r.Command,
		Args:   r.Args,
		Dir:    r.WorkDir,
		Env:    []string{runconfig.CallerRefEnv + "=" + callerRef},
	}
}
