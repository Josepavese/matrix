package integration

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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

type credentialStack struct {
	server  *httptest.Server
	trace   *runtrace.Store
	pidFile string
}

// newCredentialStack wires the full worker with the credential delivery pin
// configured exactly as an owner would: one delivery name, nothing else.
func newCredentialStack(t *testing.T) credentialStack {
	t.Helper()
	return newCredentialStackEnv(t)
}

// newCredentialStackEnv builds the same worker with extra fixture environment,
// for the resume lifecycle cases that need a peer which refuses or pins.
func newCredentialStackEnv(t *testing.T, extra ...string) credentialStack {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX launcher and process environment")
	}
	mockBin := buildA2AMockAgent(t)
	workspace := t.TempDir()
	pidFile := filepath.Join(workspace, "mock-pids")

	store := memstore.New()
	if err := store.Set("system.configured", []byte("true")); err != nil {
		t.Fatal(err)
	}
	resolver := &realAgentResolver{
		protocol: "stdio",
		bin:      mockBin,
		env: append([]string{
			"MATRIX_MOCK_CREDENTIAL_ENV=DEEPSEEK_API_KEY_FILE",
			"MATRIX_MOCK_PID_FILE=" + pidFile,
		}, extra...),
	}
	router := agents.NewRouter(resolver)
	router.SetTrustMode(func() bool { return true })
	policy, err := middleware.ParseCredentialEnvPolicy(`["DEEPSEEK_API_KEY_FILE"]`)
	if err != nil {
		t.Fatal(err)
	}
	router.SetCredentialEnv(policy)
	router.SetProcess(execprov.NewProvider())
	router.SetFS(osfs.NewFSProvider(), workspace)
	t.Cleanup(router.Close)
	mgr := session.NewManager(store, router, onboarding.NewWizard(onboarding.WizardDependencies{
		Storage:   store,
		Localizer: staticLocalizer{},
	}), nil)

	mux := http.NewServeMux()
	api := matrixapi.NewServer(mgr).WithTraceStorage(store).WithEndpointResolver(resolver)
	api.RegisterRoutes(mux)
	return credentialStack{server: httptest.NewServer(mux), trace: runtrace.NewStore(store), pidFile: pidFile}
}

func sealedCredential(t *testing.T, dir, name, value string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func syntheticDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:6])
}

// TestInteropRunCredentialBindsToOneRunAndIsWithdrawnWithIt is issue #34's
// acceptance on the live run surface: the verified ACP child starts with the
// reference of its own run, no other run can resolve it, the value appears in
// nothing Matrix records, and the one-shot peer is terminated when the run is.
func TestInteropRunCredentialBindsToOneRunAndIsWithdrawnWithIt(t *testing.T) {
	stack := newCredentialStack(t)
	defer stack.server.Close()
	dir := t.TempDir()
	secretA := "synthetic-secret-A\n"
	secretB := "synthetic-secret-B\n"
	pathA := sealedCredential(t, dir, "owner-a.key", secretA)
	pathB := sealedCredential(t, dir, "owner-b.key", secretB)

	runIDs := make([]string, 0, 3)
	run := func(ref map[string]string) string {
		payload := map[string]interface{}{
			"channel_id":     "cred.channel",
			"agent_id":       "opencode",
			"workspace_path": dir,
			"input":          "__CREDENTIAL_TEST__",
			"session_policy": "new_ephemeral_delete_after_run",
		}
		if ref != nil {
			payload["credential_ref"] = ref
		}
		result := httpRun(t, stack.server.URL, payload)
		output, _ := result["output"].(string)
		runID, _ := result["run_id"].(string)
		runIDs = append(runIDs, runID)
		return output
	}

	outputA := run(map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": pathA})
	for _, fragment := range []string{"credential:env=" + pathA, "digest=" + syntheticDigest(secretA)} {
		if !strings.Contains(outputA, fragment) {
			t.Fatalf("run A output %q must contain %q", outputA, fragment)
		}
	}

	outputB := run(map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": pathB})
	if !strings.Contains(outputB, "digest="+syntheticDigest(secretB)) {
		t.Fatalf("run B output %q must report its own reference", outputB)
	}
	if strings.Contains(outputB, pathA) || strings.Contains(outputB, syntheticDigest(secretA)) {
		t.Fatalf("run B must not resolve run A's reference: %q", outputB)
	}

	outputC := run(nil)
	if strings.Contains(outputC, "credential:env=") || strings.Contains(outputC, pathA) || strings.Contains(outputC, pathB) {
		t.Fatalf("a run without a reference must see none: %q", outputC)
	}

	// The value appears in nothing Matrix records.
	for _, runID := range runIDs {
		events, err := stack.trace.LoadEvents(runID, 200)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if strings.Contains(event.ContentDigest, "synthetic-secret") {
				t.Fatalf("the value must never be recorded: %+v", event)
			}
		}
	}

	// The one-shot peers are gone: every child the runs started is terminated.
	pids := recordedPids(t, stack.pidFile)
	if len(pids) < 3 {
		t.Fatalf("expected one child per run, got %v", pids)
	}
	for _, pid := range pids {
		if processAlive(pid) {
			t.Fatalf("child %d must be terminated with its run", pid)
		}
	}
}

// recordedPids returns every child process id the mock peer recorded.
func recordedPids(t *testing.T, pidFile string) []int {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return nil
	}
	seen := map[int]bool{}
	var pids []int
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		pid := 0
		if _, err := fmt.Sscanf(line, "%d", &pid); err == nil && pid > 0 && !seen[pid] {
			seen[pid] = true
			pids = append(pids, pid)
		}
	}
	return pids
}
