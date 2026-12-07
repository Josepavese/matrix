package agents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/Josepavese/matrix/internal/providers/exec"
)

// captureProcess records the exact command spec each governed launch received
// and still runs the real process, so the delivery contract is asserted on both
// sides: what the runtime wrote and what the launcher observed.
type captureProcess struct {
	*exec.Provider
	mu    sync.Mutex
	specs []middleware.CommandSpec
}

func (p *captureProcess) StartPiped(spec middleware.CommandSpec) (middleware.PipedProcess, error) {
	p.mu.Lock()
	p.specs = append(p.specs, spec)
	p.mu.Unlock()
	return p.Provider.StartPiped(spec)
}

func (p *captureProcess) lastSpec(t *testing.T) middleware.CommandSpec {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.specs) == 0 {
		t.Fatal("no governed command was launched")
	}
	return p.specs[len(p.specs)-1]
}

// newCallerRefLauncher writes a real launcher that prints the caller reference
// its environment carried. The argv is constant: the reference never travels
// through prompt text or model-authored command arguments.
func newCallerRefLauncher(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "launcher")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s' \"$MATRIX_RUN_CALLER_REF\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func launchCallerRef(t *testing.T, handler *defaultRequestHandler, launcher, sessionID string) (string, middleware.CommandSpec) {
	t.Helper()
	params, _ := json.Marshal(map[string]interface{}{
		"sessionId": sessionID,
		"command":   launcher,
		"args":      []string{"--run-broker-call"},
	})
	result, err := handler.HandleRequest(context.Background(), "terminal/create", params)
	if err != nil {
		t.Fatalf("terminal/create: %v", err)
	}
	m, ok := result.(map[string]interface{})
	if !ok {
		t.Fatalf("expected map result, got %T", result)
	}
	terminalID, ok := m["terminalId"].(string)
	if !ok || terminalID == "" {
		t.Fatalf("expected terminalId in result, got %#v", m)
	}
	waitTerminalForTest(t, handler, terminalID)
	output := outputTerminalForTest(t, handler, terminalID)
	proc, ok := handler.proc.(*captureProcess)
	if !ok {
		t.Fatalf("expected the capture process, got %T", handler.proc)
	}
	text, ok := output["output"].(string)
	if !ok {
		t.Fatalf("expected string output, got %#v", output)
	}
	return text, proc.lastSpec(t)
}

func TestTerminalCreateDeliversTheBoundCallerReference(t *testing.T) {
	proc := &captureProcess{Provider: exec.NewProvider()}
	handler := newTrustedRequestHandler().WithProcess(proc)
	launcher := newCallerRefLauncher(t)
	handler.BindTurnContext(context.Background(), "sess-a", "ext-7f3a.correlation")

	output, spec := launchCallerRef(t, handler, launcher, "sess-a")
	if output != "ext-7f3a.correlation" {
		t.Fatalf("launcher observed %q, want the exact submitted reference", output)
	}
	if spec.Runner != launcher || len(spec.Args) != 1 || spec.Args[0] != "--run-broker-call" {
		t.Fatalf("argv changed: %q %q", spec.Runner, spec.Args)
	}
	if got := spec.Env[len(spec.Env)-1]; got != "MATRIX_RUN_CALLER_REF=ext-7f3a.correlation" {
		t.Fatalf("runtime-owned env entry = %q", got)
	}
}

func TestTerminalCreateWithoutATurnFailsClosed(t *testing.T) {
	proc := &captureProcess{Provider: exec.NewProvider()}
	handler := newTrustedRequestHandler().WithProcess(proc)
	launcher := newCallerRefLauncher(t)

	output, spec := launchCallerRef(t, handler, launcher, "sess-unknown")
	if output != "" {
		t.Fatalf("an unbound execution observed %q, want no context", output)
	}
	if got := spec.Env[len(spec.Env)-1]; got != "MATRIX_RUN_CALLER_REF=" {
		t.Fatalf("unbound execution must carry an empty runtime-owned entry, got %q", got)
	}
}

func TestTerminalCreateAfterTheTurnFailsClosed(t *testing.T) {
	proc := &captureProcess{Provider: exec.NewProvider()}
	handler := newTrustedRequestHandler().WithProcess(proc)
	launcher := newCallerRefLauncher(t)
	handler.BindTurnContext(context.Background(), "sess-a", "ext-7f3a.correlation")
	handler.ClearTurnContext("sess-a")

	output, spec := launchCallerRef(t, handler, launcher, "sess-a")
	if output != "" {
		t.Fatalf("a stale execution observed %q, want no context", output)
	}
	if got := spec.Env[len(spec.Env)-1]; got != "MATRIX_RUN_CALLER_REF=" {
		t.Fatalf("stale execution must not inherit the finished turn, got %q", got)
	}
}

func TestTerminalCreateRejectsAnAgentSuppliedCallerReference(t *testing.T) {
	proc := &captureProcess{Provider: exec.NewProvider()}
	handler := newTrustedRequestHandler().WithProcess(proc)
	launcher := newCallerRefLauncher(t)
	params, _ := json.Marshal(map[string]interface{}{
		"sessionId": "sess-a",
		"command":   launcher,
		"args":      []string{"--run-broker-call"},
		"env":       []map[string]string{{"name": "MATRIX_RUN_CALLER_REF", "value": "spoofed-reference"}},
	})
	if _, err := handler.HandleRequest(context.Background(), "terminal/create", params); err != nil {
		t.Fatalf("terminal/create: %v", err)
	}
	spec := proc.lastSpec(t)
	if got := spec.Env[len(spec.Env)-1]; got != "MATRIX_RUN_CALLER_REF=" {
		t.Fatalf("a model-authored env entry must not establish context, got %q", got)
	}

	handler.BindTurnContext(context.Background(), "sess-a", "ext-7f3a.correlation")
	output, spec := launchCallerRef(t, handler, launcher, "sess-a")
	if output != "ext-7f3a.correlation" {
		t.Fatalf("the runtime binding must win, launcher observed %q", output)
	}
	for _, entry := range spec.Env[:len(spec.Env)-1] {
		if entry == "MATRIX_RUN_CALLER_REF=spoofed-reference" {
			t.Fatal("the agent-supplied entry survived into the launch")
		}
	}
}

func TestTerminalCreateAttributionSurvivesOverlappingTurns(t *testing.T) {
	proc := &captureProcess{Provider: exec.NewProvider()}
	handler := newTrustedRequestHandler().WithProcess(proc)
	launcher := newCallerRefLauncher(t)
	handler.BindTurnContext(context.Background(), "sess-a", "run-A-reference")
	handler.BindTurnContext(context.Background(), "sess-b", "run-B-reference")

	fromB, _ := launchCallerRef(t, handler, launcher, "sess-b")
	if fromB != "run-B-reference" {
		t.Fatalf("launcher during run B observed %q", fromB)
	}
	handler.ClearTurnContext("sess-b")
	fromA, _ := launchCallerRef(t, handler, launcher, "sess-a")
	if fromA != "run-A-reference" {
		t.Fatalf("launcher during run A observed %q", fromA)
	}
	// Run B ended first: nothing on that session may still claim its reference.
	lateFromB, _ := launchCallerRef(t, handler, launcher, "sess-b")
	if lateFromB != "" {
		t.Fatalf("a launcher after run B observed %q, want fail closed", lateFromB)
	}
}
