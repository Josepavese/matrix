package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/logic/onboarding"
	"github.com/Josepavese/matrix/internal/logic/runtrace"
	"github.com/Josepavese/matrix/internal/logic/session"
	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/Josepavese/matrix/internal/providers/agents"
	execprov "github.com/Josepavese/matrix/internal/providers/exec"
	"github.com/Josepavese/matrix/internal/providers/matrixapi"
	"github.com/Josepavese/matrix/internal/providers/osfs"
)

const callerRefPrompt = "__CALLER_REF_TEST__"

type callerRefStack struct {
	server    *httptest.Server
	trace     *runtrace.Store
	pidFile   string
	launcher  string
	workspace string
}

// newCallerRefStack drives the real run HTTP surface against the in-repo mock
// ACP peer, so the caller reference travels submission -> routing -> turn
// binding -> governed launcher like it does in production.
func newCallerRefStack(t *testing.T) callerRefStack {
	return newCallerRefStackWith(t, false)
}

// newCallerRefStackLocked is the worker from issue #32: trust mode disabled,
// only the owner-pinned launcher exposed.
func newCallerRefStackLocked(t *testing.T) callerRefStack {
	return newCallerRefStackWith(t, true)
}

func newCallerRefStackWith(t *testing.T, locked bool) callerRefStack {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX launcher and process environment")
	}
	mockBin := buildA2AMockAgent(t)
	workspace := t.TempDir()
	launcher := filepath.Join(workspace, "launcher")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nprintf '%s' \"$MATRIX_RUN_CALLER_REF\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(workspace, "mock-pids")

	store := memstore.New()
	if err := store.Set("system.configured", []byte("true")); err != nil {
		t.Fatal(err)
	}
	router := agents.NewRouter(&realAgentResolver{
		protocol: "stdio",
		bin:      mockBin,
		env: []string{
			"MATRIX_MOCK_LAUNCHER=" + launcher,
			"MATRIX_MOCK_PID_FILE=" + pidFile,
		},
	})
	if locked {
		router.SetTrustMode(func() bool { return false })
		policy, err := middleware.ParseTerminalLauncherPolicy(`["` + launcher + `"]`)
		if err != nil {
			t.Fatal(err)
		}
		router.SetTerminalLaunchers(policy)
	} else {
		router.SetTrustMode(func() bool { return true })
	}
	router.SetProcess(execprov.NewProvider())
	router.SetFS(osfs.NewFSProvider(), workspace)
	t.Cleanup(router.Close)
	mgr := session.NewManager(store, router, onboarding.NewWizard(onboarding.WizardDependencies{
		Storage:   store,
		Localizer: staticLocalizer{},
	}), nil)

	mux := http.NewServeMux()
	api := matrixapi.NewServer(mgr).WithTraceStorage(store)
	api.RegisterRoutes(mux)
	return callerRefStack{
		server:    httptest.NewServer(mux),
		trace:     runtrace.NewStore(store),
		pidFile:   pidFile,
		launcher:  launcher,
		workspace: workspace,
	}
}

func (s callerRefStack) uniqueClientPids(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(s.pidFile)
	if err != nil {
		return 0
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			seen[line] = true
		}
	}
	return len(seen)
}

// TestInteropCallerReferenceReachesTheGovernedLauncherAcrossReusedClients is
// the acceptance proof: a synthetic reference submitted on the run arrives
// exactly at a real local launcher whose argv never carries it, across
// consecutive runs that reuse one ACP client, and a run without a reference
// fails closed instead of inheriting the previous one.
func TestInteropCallerReferenceReachesTheGovernedLauncherAcrossReusedClients(t *testing.T) {
	stack := newCallerRefStack(t)
	defer stack.server.Close()

	for _, tc := range []struct {
		name       string
		channel    string
		callerRef  string
		wantOutput string
	}{
		{"first run", "caller.seq.a", "seq-reference-A", "caller-ref:seq-reference-A"},
		{"reused client, second run", "caller.seq.a", "seq-reference-B", "caller-ref:seq-reference-B"},
		{"no reference fails closed", "caller.seq.a", "", "caller-ref:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := httpRun(t, stack.server.URL, map[string]interface{}{
				"channel_id": tc.channel,
				"agent_id":   "mockpeer",
				"input":      callerRefPrompt,
				"caller_ref": tc.callerRef,
			})
			output, _ := result["output"].(string)
			if !strings.Contains(output, tc.wantOutput) {
				t.Fatalf("run output = %q, want it to report %q", output, tc.wantOutput)
			}
			if tc.callerRef != "" {
				for _, other := range []string{"seq-reference-A", "seq-reference-B"} {
					if other != tc.callerRef && strings.Contains(output, other) {
						t.Fatalf("run %s observed another run's reference: %q", tc.callerRef, output)
					}
				}
			}
		})
	}
	if got := stack.uniqueClientPids(t); got != 1 {
		t.Fatalf("the ACP client must be reused across consecutive runs, %d client processes served them", got)
	}
}

// TestInteropOverlappingRunsKeepTheirOwnCallerReference submits two runs whose
// turns overlap in the runtime and attribute their launches to their own
// submission: a launcher from A must never be attributed to B.
func TestInteropOverlappingRunsKeepTheirOwnCallerReference(t *testing.T) {
	stack := newCallerRefStack(t)
	defer stack.server.Close()

	type pending struct {
		ref    string
		runID  string
		output string
	}
	runs := make([]pending, 2)
	for i, ref := range []string{"par-reference-A", "par-reference-B"} {
		result := httpRun(t, stack.server.URL, map[string]interface{}{
			"channel_id":     fmt.Sprintf("caller.par.%d", i),
			"agent_id":       "mockpeer",
			"input":          callerRefPrompt,
			"caller_ref":     ref,
			"execution_mode": "async",
		})
		runID, _ := result["run_id"].(string)
		if runID == "" {
			t.Fatalf("async run response missing run_id: %+v", result)
		}
		runs[i] = pending{ref: ref, runID: runID}
	}
	for i := range runs {
		finished := waitForRunTerminal(t, stack.trace, runs[i].runID, 2*time.Minute)
		runs[i].output = finished.Output
	}
	for _, run := range runs {
		output := run.output
		if !strings.Contains(output, "caller-ref:"+run.ref) {
			t.Fatalf("run %s output = %q, want its own reference", run.ref, output)
		}
		for _, other := range runs {
			if other.ref != run.ref && strings.Contains(output, other.ref) {
				t.Fatalf("launcher from %s was attributed to %s: %q", other.ref, run.ref, output)
			}
		}
	}
	if got := stack.uniqueClientPids(t); got != 1 {
		t.Fatalf("overlapping runs must share one runtime ACP client, saw %d client processes", got)
	}
}

// TestInteropDisabledTrustModeExposesOnlyThePinnedLauncher is issue #32's
// acceptance on the live run surface: with trust mode disabled, the run still
// delivers the exact caller reference to the owner-pinned launcher and
// completes through its own terminal handle, while the same run refuses every
// unlisted command before any process is launched.
func TestInteropDisabledTrustModeExposesOnlyThePinnedLauncher(t *testing.T) {
	stack := newCallerRefStackLocked(t)
	defer stack.server.Close()

	result := httpRun(t, stack.server.URL, map[string]interface{}{
		"channel_id":     "caller.locked.ok",
		"agent_id":       "mockpeer",
		"workspace_path": stack.workspace,
		"input":          callerRefPrompt,
		"caller_ref":     "locked-reference-A",
	})
	output, _ := result["output"].(string)
	if !strings.Contains(output, "caller-ref:locked-reference-A") {
		t.Fatalf("the pinned launcher must receive the exact reference under disabled trust mode, output %q", output)
	}

	// The mock's generic echo terminal is not pinned: the same run path must
	// refuse it by name before dispatch.
	result = httpRun(t, stack.server.URL, map[string]interface{}{
		"channel_id":     "caller.locked.denied",
		"agent_id":       "mockpeer",
		"workspace_path": stack.workspace,
		"input":          "__TERMINAL_TEST__",
		"caller_ref":     "locked-reference-B",
	})
	output, _ = result["output"].(string)
	for _, fragment := range []string{"terminal/create denied", "agent.trust_mode is false", "agent.terminal_launchers"} {
		if !strings.Contains(output, fragment) {
			t.Fatalf("denied run output %q must report %q", output, fragment)
		}
	}
	if strings.Contains(output, "from-mock-agent") {
		t.Fatalf("the unpinned command must never run: %q", output)
	}
}

// TestInteropDisabledTrustModeApprovesPinnedPermissionThenLaunches is issue
// #33's acceptance on the live run surface: a peer that asks
// session/request_permission for the exact pinned launcher, bound to the run
// in flight, gets the one-shot approval and its launch delivers the caller
// reference; the same request for anything unpinned stays denied and the peer
// never launches.
func TestInteropDisabledTrustModeApprovesPinnedPermissionThenLaunches(t *testing.T) {
	stack := newCallerRefStackLocked(t)
	defer stack.server.Close()

	result := httpRun(t, stack.server.URL, map[string]interface{}{
		"channel_id":     "caller.locked.perm.ok",
		"agent_id":       "mockpeer",
		"workspace_path": stack.workspace,
		"input":          "__PINNED_PERMISSION_TEST__",
		"caller_ref":     "perm-reference-A",
	})
	output, _ := result["output"].(string)
	for _, fragment := range []string{`"outcome":"selected"`, "allow-once-1", "caller-ref:perm-reference-A"} {
		if !strings.Contains(output, fragment) {
			t.Fatalf("approved flow output %q must contain %q", output, fragment)
		}
	}
	if strings.Contains(output, "allow-always-1") {
		t.Fatalf("the persistent option must never be selected: %q", output)
	}

	result = httpRun(t, stack.server.URL, map[string]interface{}{
		"channel_id":     "caller.locked.perm.denied",
		"agent_id":       "mockpeer",
		"workspace_path": stack.workspace,
		"input":          "__UNPINNED_PERMISSION_TEST__",
		"caller_ref":     "perm-reference-B",
	})
	output, _ = result["output"].(string)
	if !strings.Contains(output, "permission:") {
		t.Fatalf("denied flow output %q must report the permission outcome", output)
	}
	for _, fragment := range []string{"allow-once-1", "allow-always-1", "caller-ref:"} {
		if strings.Contains(output, fragment) {
			t.Fatalf("an unpinned request must never be approved or launched: %q", output)
		}
	}
}
