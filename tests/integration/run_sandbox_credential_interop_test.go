package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/Josepavese/matrix/internal/providers/matrixapi"
)

// TestInteropSandboxedWorkerCarriesRunCredentialsWhenDeclared is issue #42's
// acceptance: a sandbox whose boundary declares the capability carries
// worker-owned, process-bound credential references under the same
// restrictions as outside it - two runs in one durable session, each with its
// own process, its own owner-managed document and the named MCP server
// mounted with its own run association.
func TestInteropSandboxedWorkerCarriesRunCredentialsWhenDeclared(t *testing.T) {
	sandbox := &middleware.SandboxPolicy{
		NativeContract: "opencode-permission-v1",
		NativeProfile:  "read-only",
		MCPBindings:    []string{"fixture-tools"},
		RunCredentials: true,
	}
	stack := newModelStackSandbox(t, sandbox)
	defer stack.server.Close()
	workspace := t.TempDir()
	refA := sealedCredential(t, workspace, "owner-a.key", "synthetic-sandbox-secret-A\n")
	refB := sealedCredential(t, workspace, "owner-b.key", "synthetic-sandbox-secret-B\n")

	run := func(ref string) (string, string) {
		result := httpRun(t, stack.server.URL, map[string]interface{}{
			"channel_id":     "sandbox.cred.channel",
			"agent_id":       "opencode",
			"workspace_path": workspace,
			"input":          "__RESUME_CREDENTIAL_TEST__",
			"credential_ref": map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": ref},
			"mcp_binding":    "fixture-tools",
		})
		output, _ := result["output"].(string)
		runID, _ := result["run_id"].(string)
		return runID, output
	}

	runA, outputA := run(refA)
	runB, outputB := run(refB)

	// Each run is its own process with its own document, on one durable
	// session, with the named MCP server mounted and its own run association.
	if fieldOf(outputA, "process:") == fieldOf(outputB, "process:") {
		t.Fatalf("each run must get its own process: %q / %q", outputA, outputB)
	}
	digestA, digestB := fieldOf(outputA, "digest="), fieldOf(outputB, "digest=")
	if digestA == "" || digestA == digestB || digestA != syntheticDigest("synthetic-sandbox-secret-A\n") {
		t.Fatalf("each run must get its own owner document: %q / %q", outputA, outputB)
	}
	if digestB != syntheticDigest("synthetic-sandbox-secret-B\n") {
		t.Fatalf("run B must see its own document, got %q", outputB)
	}
	if fieldOf(outputA, "session:") != fieldOf(outputB, "session:") || fieldOf(outputB, "resumed_session:") != fieldOf(outputA, "session:") {
		t.Fatalf("both runs must share one durable session: %q / %q", outputA, outputB)
	}
	for _, output := range []string{outputA, outputB} {
		if !strings.Contains(output, "mount=fixture-tools mount_run_context=true") || !strings.Contains(output, "run_context=authorized") {
			t.Fatalf("the named server must be mounted with its own run association, got %q", output)
		}
	}
	if runA == runB {
		t.Fatal("two runs must be two runs")
	}
	// The value is delivered per process and reaches nothing Matrix records:
	// no readable secret in any output or event.
	for _, output := range []string{outputA, outputB} {
		if strings.Contains(output, "synthetic-sandbox-secret") {
			t.Fatalf("the credential value must never appear: %q", output)
		}
	}
	for _, runID := range []string{runA, runB} {
		events, err := stack.trace.LoadEvents(runID, 200)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			encoded, _ := json.Marshal(event)
			if strings.Contains(string(encoded), "synthetic-sandbox-secret") {
				t.Fatalf("the credential value must never reach the trace: %s", encoded)
			}
		}
	}
}

// TestInteropSandboxWithoutTheDeclaredCapabilityRefusesRunCredentials keeps
// the refusal: without the explicit capability, a sandboxed worker never
// receives a credential reference.
func TestInteropSandboxWithoutTheDeclaredCapabilityRefusesRunCredentials(t *testing.T) {
	sandbox := &middleware.SandboxPolicy{
		NativeContract: "opencode-permission-v1",
		NativeProfile:  "read-only",
		MCPBindings:    []string{"fixture-tools"},
	}
	stack := newModelStackSandbox(t, sandbox)
	defer stack.server.Close()
	workspace := t.TempDir()
	ref := sealedCredential(t, workspace, "owner.key", "synthetic-sandbox-secret\n")

	body, _ := json.Marshal(map[string]interface{}{
		"channel_id":     "sandbox.nocred.channel",
		"agent_id":       "opencode",
		"workspace_path": workspace,
		"input":          "__RESUME_CREDENTIAL_TEST__",
		"credential_ref": map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": ref},
		"mcp_binding":    "fixture-tools",
	})
	resp, err := http.Post(stack.server.URL+matrixapi.RunPathV1, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		t.Fatalf("a sandbox without the capability must refuse the reference, got %d: %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), "digest=") {
		t.Fatalf("a refused run must deliver no credential, got %s", raw)
	}
}
