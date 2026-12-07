package integration

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/logic/onboarding"
	"github.com/Josepavese/matrix/internal/logic/runconfig"
	"github.com/Josepavese/matrix/internal/logic/runtrace"
	"github.com/Josepavese/matrix/internal/logic/session"
	"github.com/Josepavese/matrix/internal/providers/agents"
	execprov "github.com/Josepavese/matrix/internal/providers/exec"
	"github.com/Josepavese/matrix/internal/providers/matrixapi"
	"github.com/Josepavese/matrix/internal/providers/osfs"
	"net/http"
	"net/http/httptest"
)

// TestSmoke_OpenCodeRunBindsCallerReferenceOffEveryModelVisibleChannel is the
// real-OpenCode half of issue #31's acceptance: the synthetic reference is
// accepted and bound to the run, it appears in no trace content and in no
// process-wide environment (the channel the issue rejects), and the run itself
// is untouched.
//
// OpenCode 2.4.x executes shell inside its own core and never calls the ACP
// client terminal (upstream anomalyco/opencode#68223), so the launcher half of
// the acceptance cannot execute inside an OpenCode run yet; the same binding
// delivers the reference to a real local launcher in
// TestInteropCallerReferenceReachesTheGovernedLauncherAcrossReusedClients, and
// an OpenCode run fails closed rather than inventing context.
func TestSmoke_OpenCodeRunBindsCallerReferenceOffEveryModelVisibleChannel(t *testing.T) {
	requireSmokeTest(t)
	if os.Getenv("MATRIX_OPENCODE_ACP_STDIO") != "1" {
		t.Skip("Set MATRIX_OPENCODE_ACP_STDIO=1 to run the real OpenCode ACP caller-reference smoke.")
	}
	opencodePath := lookPath(t, "opencode")
	workspace := t.TempDir()

	store := memstore.New()
	if err := store.Set("system.configured", []byte("true")); err != nil {
		t.Fatal(err)
	}
	router := agents.NewRouter(&realAgentResolver{protocol: "stdio", bin: opencodePath, args: []string{"acp"}})
	router.SetTrustMode(func() bool { return true })
	router.SetProcess(execprov.NewProvider())
	router.SetFS(osfs.NewFSProvider(), workspace)
	defer router.Close()
	mgr := session.NewManager(store, router, onboarding.NewWizard(onboarding.WizardDependencies{
		Storage:   store,
		Localizer: staticLocalizer{},
	}), nil)
	mux := http.NewServeMux()
	matrixapi.NewServer(mgr).WithTraceStorage(store).RegisterRoutes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()
	traceStore := runtrace.NewStore(store)

	const reference = "opencode-ext-7f3a.correlation"
	result := httpRun(t, server.URL, map[string]interface{}{
		"channel_id":     "smoke.opencode.caller-ref",
		"agent_id":       "opencode",
		"workspace_path": workspace,
		"input":          "Reply exactly MATRIX_RUN_OK. Do not edit files and do not run commands.",
		"caller_ref":     reference,
		"execution_mode": "async",
	})
	runID, _ := result["run_id"].(string)
	if runID == "" {
		t.Fatalf("async run response missing run_id: %+v", result)
	}

	sawAgentProcess := false
	deadline := time.Now().Add(2 * time.Minute)
	for {
		if data, ok := agentProcessEnviron(opencodePath); ok {
			sawAgentProcess = true
			if bytes.Contains(data, []byte(runconfig.CallerRefEnv+"=")) {
				t.Fatalf("the agent process environment carries %s: the reference must never travel process-wide", runconfig.CallerRefEnv)
			}
			if bytes.Contains(data, []byte(reference)) {
				t.Fatal("the caller reference leaked into the agent process environment")
			}
		}
		if run, found, err := traceStore.LoadRun(runID); err == nil && found && isTerminalRunStatus(run.Status) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("run did not reach a terminal state")
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !sawAgentProcess {
		t.Fatal("the real OpenCode process was never observed; the environment side of this proof did not run")
	}

	events, err := traceStore.LoadEvents(runID, 200)
	if err != nil {
		t.Fatal(err)
	}
	var accepted bool
	for _, event := range events {
		if event.Kind == "run.caller_ref.accepted" {
			accepted = true
			if event.ContentDigest != runconfig.CallerRefDigest(reference) {
				t.Fatalf("accepted evidence digest = %q", event.ContentDigest)
			}
		}
		encoded, _ := json.Marshal(event)
		if bytes.Contains(encoded, []byte(reference)) {
			t.Fatalf("the reference leaked into the trace: %s", encoded)
		}
	}
	if !accepted {
		t.Fatal("no run.caller_ref.accepted event in the OpenCode run")
	}
}

func isTerminalRunStatus(status string) bool {
	switch status {
	case runtrace.StatusCompleted, runtrace.StatusFailed, runtrace.StatusCancelled:
		return true
	}
	return false
}

// agentProcessEnviron reads the environment of live processes launched from the
// named binary, which is where a process-wide channel would show up.
func agentProcessEnviron(binary string) ([]byte, bool) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pidPath := filepath.Join("/proc", entry.Name())
		cmdline, err := os.ReadFile(filepath.Join(pidPath, "cmdline"))
		if err != nil || !bytes.Contains(cmdline, []byte(binary)) {
			continue
		}
		if data, err := os.ReadFile(filepath.Join(pidPath, "environ")); err == nil {
			return data, true
		}
	}
	return nil, false
}
