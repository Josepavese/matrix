package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/middleware"

	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/logic/onboarding"
	"github.com/Josepavese/matrix/internal/logic/runconfig"
	"github.com/Josepavese/matrix/internal/logic/runtrace"
	"github.com/Josepavese/matrix/internal/logic/session"
	"github.com/Josepavese/matrix/internal/providers/agents"
	execprov "github.com/Josepavese/matrix/internal/providers/exec"
	"github.com/Josepavese/matrix/internal/providers/matrixapi"
	"github.com/Josepavese/matrix/internal/providers/osfs"
)

type modelStack struct {
	server       *httptest.Server
	trace        *runtrace.Store
	authorityDir string
}

// newModelStack drives the real run surface against the fixture peer, started
// as the generation under test: without arguments it is the version 1 peer,
// with --acp-v2 the version 2 peer whose model option lives in the session
// configuration surface.
func newModelStack(t *testing.T, args ...string) modelStack {
	t.Helper()
	return newModelStackSandbox(t, nil, args...)
}

// newModelStackSandbox builds the same worker with an explicit sandbox
// boundary, for the qualification of operator-approved MCP bindings inside a
// sandboxed ACP worker.
func newModelStackSandbox(t *testing.T, sandbox *middleware.SandboxPolicy, args ...string) modelStack {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX launcher and process environment")
	}
	mockBin := buildA2AMockAgent(t)
	workspace := t.TempDir()
	// The version 2 fixture gates prompts behind its login; the credential
	// file it checks at startup is how a test says the peer is authenticated.
	credential := filepath.Join(workspace, "mock-credential")
	if err := os.WriteFile(credential, []byte("fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := memstore.New()
	if err := store.Set("system.configured", []byte("true")); err != nil {
		t.Fatal(err)
	}
	resolver := &realAgentResolver{protocol: "stdio", bin: mockBin, args: args,
		env: []string{"MOCK_AGENT_CREDENTIAL_PATH=" + credential}, sandbox: sandbox}
	router := agents.NewRouter(resolver)
	router.SetTrustMode(func() bool { return true })
	router.SetProcess(execprov.NewProvider())
	router.SetFS(osfs.NewFSProvider(), workspace)
	t.Cleanup(router.Close)
	mgr := session.NewManager(store, router, onboarding.NewWizard(onboarding.WizardDependencies{
		Storage:   store,
		Localizer: staticLocalizer{},
	}), nil)
	// The run credential delivery pin, configured exactly as an owner would,
	// for the runs that carry a process-bound reference.
	if policy, err := middleware.ParseCredentialEnvPolicy(`["DEEPSEEK_API_KEY_FILE"]`); err != nil {
		t.Fatal(err)
	} else {
		router.SetCredentialEnv(policy)
	}
	// The synthetic operator-approved binding of the MCP binding contract:
	// a named tool server a run may select, whose definition the caller never
	// supplies.
	authorityDir := t.TempDir()
	router.SetMCPBindings(map[string]runconfig.MCPBinding{
		"fixture-tools": {Name: "fixture-tools", Command: "fixture-mcp-server", Args: []string{"--tools"}, Env: [][2]string{{"FIXTURE_TOKEN", "static"}}},
	})
	mux := http.NewServeMux()
	matrixapi.NewServer(mgr).WithTraceStorage(store).WithEndpointResolver(resolver).WithRunAuthorityDir(authorityDir).RegisterRoutes(mux)
	return modelStack{server: httptest.NewServer(mux), trace: runtrace.NewStore(store), authorityDir: authorityDir}
}

// TestInteropModelSelectionIsConfirmedOnBothGenerations is issue #36's
// acceptance: a peer that exposes its model as a session configuration option
// gets the selection applied and confirmed on the negotiated session - the
// version 1 spelling and the version 2 discriminated value alike - and a model
// the peer does not accept is refused instead of silently dropped.
func TestInteropModelSelectionIsConfirmedOnBothGenerations(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"v1 peer", nil},
		{"v2 peer", []string{"--acp-v2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stack := newModelStack(t, tc.args...)
			defer stack.server.Close()

			result := httpRun(t, stack.server.URL, map[string]interface{}{
				"channel_id":     "model.channel",
				"agent_id":       "opencode",
				"workspace_path": t.TempDir(),
				"input":          "__CREDENTIAL_TEST__",
				"model_id":       "deepseek-flash",
			})
			runID, _ := result["run_id"].(string)
			events, err := stack.trace.LoadEvents(runID, 200)
			if err != nil {
				t.Fatal(err)
			}
			var selection map[string]interface{}
			for _, event := range events {
				if event.Kind == "model.selection" {
					selection = event.Metadata
				}
			}
			if selection == nil {
				t.Fatalf("the run must record model.selection, got events %+v", events)
			}
			for key, want := range map[string]string{
				"requested_model": "deepseek-flash",
				"confirmed_model": "deepseek-flash",
				"effective_model": "deepseek-flash",
				"verification":    "provider_confirmed",
			} {
				if got, _ := selection[key].(string); got != want {
					t.Fatalf("model.selection[%s] = %q, want %q (full: %+v)", key, got, want, selection)
				}
			}
		})
	}
}

func TestInteropModelSelectionRefusesAnUnacceptedModel(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"v1 peer", nil},
		{"v2 peer", []string{"--acp-v2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stack := newModelStack(t, tc.args...)
			defer stack.server.Close()
			var result map[string]interface{}
			status := postJSON(t, stack.server.URL+matrixapi.RunPathV1, map[string]interface{}{
				"channel_id":     "model.channel",
				"agent_id":       "opencode",
				"workspace_path": t.TempDir(),
				"input":          "__CREDENTIAL_TEST__",
				"model_id":       "missing-model",
			}, &result)
			if status >= http.StatusOK && status < http.StatusMultipleChoices {
				t.Fatalf("an unaccepted model must be refused, got %d: %+v", status, result)
			}
			encoded, _ := json.Marshal(result)
			if !strings.Contains(string(encoded), "missing-model") {
				t.Fatalf("the refusal must name the requested model, got %s", encoded)
			}
		})
	}
}
