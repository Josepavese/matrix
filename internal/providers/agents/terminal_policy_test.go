package agents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/Josepavese/matrix/internal/providers/exec"
)

// newUntrustedHandler is the locked-down worker: trust mode disabled, only the
// owner-pinned launchers exposed. Nothing else may run or complete.
func newUntrustedHandler(t *testing.T, pinned ...string) (*defaultRequestHandler, *captureProcess) {
	t.Helper()
	proc := &captureProcess{Provider: exec.NewProvider()}
	entries := make([]string, 0, len(pinned))
	for _, path := range pinned {
		entries = append(entries, `"`+path+`"`)
	}
	policy, err := middleware.ParseTerminalLauncherPolicy("[" + strings.Join(entries, ",") + "]")
	if err != nil {
		t.Fatalf("parse policy: %v", err)
	}
	handler := newConfigurableRequestHandler(func() bool { return false }).WithProcess(proc).WithTerminalLaunchers(policy)
	return handler, proc
}

func TestDisabledTrustModeRunsOnlyThePinnedLauncherWithRunContext(t *testing.T) {
	launcher := newCallerRefLauncher(t)
	handler, proc := newUntrustedHandler(t, launcher)
	handler.BindTurnContext(context.Background(), "sess-a", "ext-7f3a.correlation")

	output, spec := launchCallerRef(t, handler, launcher, "sess-a")
	if output != "ext-7f3a.correlation" {
		t.Fatalf("the pinned launcher observed %q, want the exact submitted reference", output)
	}
	if spec.Runner != launcher {
		t.Fatalf("runner = %q, want the pinned launcher", spec.Runner)
	}
	// The pinned terminal completes through its own handle with trust off.
	if got := proc.lastSpec(t).Env[len(proc.lastSpec(t).Env)-1]; got != "MATRIX_RUN_CALLER_REF=ext-7f3a.correlation" {
		t.Fatalf("runtime-owned env entry = %q", got)
	}
}

func TestDisabledTrustModeDeniesEveryUnlistedCommand(t *testing.T) {
	launcher := newCallerRefLauncher(t)
	handler, proc := newUntrustedHandler(t, launcher)
	handler.BindTurnContext(context.Background(), "sess-a", "ext-7f3a.correlation")

	// The same bytes at another path are a different, unpinned executable as
	// far as the policy is concerned.
	otherPath := filepath.Join(t.TempDir(), "tasks-broker")
	copyFileForTest(t, launcher, otherPath)

	for _, tc := range []struct {
		name    string
		command string
	}{
		{"shell wrapper", "/bin/sh"},
		{"agent-chosen absolute path", otherPath},
		{"bare name", "tasks-broker"},
		{"sibling of the pin", filepath.Join(filepath.Dir(launcher), "tasks-broker-2")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params, _ := json.Marshal(map[string]interface{}{
				"sessionId": "sess-a",
				"command":   tc.command,
				"args":      []string{"tasks", "list"},
			})
			_, err := handler.HandleRequest(context.Background(), "terminal/create", params)
			if err == nil {
				t.Fatalf("command %q must be denied with trust mode off", tc.command)
			}
			for _, fragment := range []string{"terminal/create denied", "agent.trust_mode is false", "agent.terminal_launchers"} {
				if !strings.Contains(err.Error(), fragment) {
					t.Fatalf("refusal %q must contain %q", err, fragment)
				}
			}
		})
	}
	if got := len(proc.specs); got != 0 {
		t.Fatalf("the process provider captured %d launches, want 0", got)
	}
}

func TestDisabledTrustModeKeepsUnrelatedACPRequestsDenied(t *testing.T) {
	launcher := newCallerRefLauncher(t)
	handler, _ := newUntrustedHandler(t, launcher)

	params, _ := json.Marshal(map[string]interface{}{"sessionId": "sess-a", "path": filepath.Join(t.TempDir(), "secret.txt")})
	if _, err := handler.HandleRequest(context.Background(), "fs/read_text_file", params); err == nil || !strings.Contains(err.Error(), "agent.trust_mode is false") {
		t.Fatalf("fs/read_text_file must stay denied, got %v", err)
	}
	// An unknown terminal handle is refused before any trust question.
	if _, err := handler.HandleRequest(context.Background(), "terminal/output", json.RawMessage(`{"sessionId":"sess-a","terminalId":"terminal-unknown"}`)); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("an unknown handle must fail closed, got %v", err)
	}
}

func TestDisabledTrustModeWithoutPolicyDeniesEveryCommand(t *testing.T) {
	handler, proc := newUntrustedHandler(t)
	launcher := newCallerRefLauncher(t)
	params, _ := json.Marshal(map[string]interface{}{"sessionId": "sess-a", "command": launcher})
	if _, err := handler.HandleRequest(context.Background(), "terminal/create", params); err == nil {
		t.Fatal("a worker with no pinned launchers must expose none")
	}
	if got := len(proc.specs); got != 0 {
		t.Fatalf("the process provider captured %d launches, want 0", got)
	}
}

// TestPinnedLaunchersKeepRunAttributionUnderDisabledTrustMode keeps the #31
// guarantees on the policy surface: overlapping runs stay separated and a
// finished turn's context fails closed instead of following the launcher.
func TestPinnedLaunchersKeepRunAttributionUnderDisabledTrustMode(t *testing.T) {
	launcher := newCallerRefLauncher(t)
	handler, _ := newUntrustedHandler(t, launcher)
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
	late, _ := launchCallerRef(t, handler, launcher, "sess-b")
	if late != "" {
		t.Fatalf("a launcher after run B observed %q, want fail closed", late)
	}
	handler.CloseTerminals()
	if _, err := handler.getTerminal("terminal-1"); err == nil {
		t.Fatal("cleanup must reap policy terminals with the rest")
	}
}

// copyFileForTest duplicates the launcher so the denial cases can name the
// same bytes at an unpinned path.
func copyFileForTest(t *testing.T, source, target string) {
	t.Helper()
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestDisabledTrustModeBindsTheExactExecutableAndRuntimeEnvironment are the
// two binding controls of the strict policy: the checked string is the
// executed string, and the child environment is assembled by the runtime and
// not by the request.
func TestDisabledTrustModeBindsTheExactExecutableAndRuntimeEnvironment(t *testing.T) {
	launcher := newCallerRefLauncher(t)
	handler, proc := newUntrustedHandler(t, launcher)
	handler.BindTurnContext(context.Background(), "sess-a", "ext-7f3a.correlation")

	// A noncanonical spelling of the pinned path is a different command to the
	// policy: check and execution must use one and the same string.
	dir := filepath.Dir(launcher)
	base := filepath.Base(launcher)
	for _, spelling := range []string{
		dir + "/./" + base,
		dir + "/sub/../" + base,
		dir + "//" + base,
	} {
		params, _ := json.Marshal(map[string]interface{}{"sessionId": "sess-a", "command": spelling})
		_, err := handler.HandleRequest(context.Background(), "terminal/create", params)
		if err == nil {
			t.Fatalf("noncanonical spelling %q must be refused", spelling)
		}
	}
	if got := len(proc.specs); got != 0 {
		t.Fatalf("the process provider captured %d launches, want 0", got)
	}

	// The permitted launch runs with a runtime-assembled environment: the run
	// owned reference entry and no entry the request supplied.
	params, _ := json.Marshal(map[string]interface{}{
		"sessionId": "sess-a",
		"command":   launcher,
		"args":      []string{"--run-broker-call"},
		"env": []map[string]string{
			{"name": "MATRIX_FAKE_GRANTED", "value": "1"},
			{"name": "PATH", "value": "/tmp/attacker"},
			{"name": "HOME", "value": "/tmp/attacker"},
		},
	})
	result, err := handler.HandleRequest(context.Background(), "terminal/create", params)
	if err != nil {
		t.Fatalf("pinned launcher must run, got %v", err)
	}
	m, ok := result.(map[string]interface{})
	if !ok {
		t.Fatalf("expected map result, got %T", result)
	}
	terminalID, ok := m["terminalId"].(string)
	if !ok || terminalID == "" {
		t.Fatalf("expected terminalId, got %#v", m)
	}
	waitTerminalForTest(t, handler, terminalID)
	output := outputTerminalForTest(t, handler, terminalID)
	if text, ok := output["output"].(string); !ok || text != "ext-7f3a.correlation" {
		t.Fatalf("launcher output = %#v, want the exact reference", output)
	}
	spec := proc.lastSpec(t)
	if len(spec.Env) != 1 || spec.Env[0] != "MATRIX_RUN_CALLER_REF=ext-7f3a.correlation" {
		t.Fatalf("child environment = %q, want only the run-owned reference entry", spec.Env)
	}
	if spec.Runner != launcher {
		t.Fatalf("runner = %q, want the exact pinned string", spec.Runner)
	}
}
