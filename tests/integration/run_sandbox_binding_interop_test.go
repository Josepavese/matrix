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

// TestInteropSandboxAdmitsNamedBindingInsideItsBoundary is issue #40's
// acceptance: a sandboxed ACP worker runs the operator-approved binding under
// the explicit boundary that admits it by name - the sandbox, the native
// read-only policy and the terminal path stay in force - across two runs on
// one session, each with its own run association; a boundary that does not
// admit the binding refuses the run explicitly, and a run without the binding
// gets no mount at all.
func TestInteropSandboxAdmitsNamedBindingInsideItsBoundary(t *testing.T) {
	sandbox := &middleware.SandboxPolicy{
		NativeContract: "opencode-permission-v1",
		NativeProfile:  "read-only",
		MCPBindings:    []string{"fixture-tools"},
	}
	stack := newModelStackSandbox(t, sandbox)
	defer stack.server.Close()
	workspace := t.TempDir()

	run := func(binding bool) (string, string) {
		payload := map[string]interface{}{
			"channel_id":     "sandbox.binding.channel",
			"agent_id":       "opencode",
			"workspace_path": workspace,
			"input":          "__MCP_BINDING_TEST__",
		}
		if binding {
			payload["mcp_binding"] = "fixture-tools"
		}
		result := httpRun(t, stack.server.URL, payload)
		output, _ := result["output"].(string)
		runID, _ := result["run_id"].(string)
		return runID, output
	}

	runA, outputA := run(true)
	runB, outputB := run(true)
	_, outputC := run(false)

	// The synthetic read executes on both runs inside the sandboxed worker,
	// each with its own authoritative run association; the write is denied
	// because the binding publishes one read action only.
	for _, output := range []string{outputA, outputB} {
		if !strings.Contains(output, "mount=fixture-tools mount_run_context=true") {
			t.Fatalf("the admitted binding must be mounted inside the boundary, got %q", output)
		}
		if !strings.Contains(output, "run_context=authorized") {
			t.Fatalf("the run association must authorize the call, got %q", output)
		}
		if !strings.Contains(output, "read=ok write=denied") {
			t.Fatalf("the read-only action set must answer read ok and write denied, got %q", output)
		}
	}
	if runA == runB || strings.Contains(outputB, fieldOf(outputA, "run_id=")) {
		t.Fatalf("each run must carry its own association: %q / %q", outputA, outputB)
	}
	// A run without the binding gets no mount.
	if !strings.Contains(outputC, "mount=none") {
		t.Fatalf("a run without the binding must get no mount, got %q", outputC)
	}
}

// TestInteropSandboxRefusesBindingOutsideItsBoundary keeps the refusal: a
// boundary that does not explicitly admit the named binding fails the run at
// the mount, naming the boundary condition.
func TestInteropSandboxRefusesBindingOutsideItsBoundary(t *testing.T) {
	sandbox := &middleware.SandboxPolicy{
		NativeContract: "opencode-permission-v1",
		NativeProfile:  "read-only",
		MCPBindings:    []string{"other-tools"},
	}
	stack := newModelStackSandbox(t, sandbox)
	defer stack.server.Close()
	workspace := t.TempDir()

	body, _ := json.Marshal(map[string]interface{}{
		"channel_id":     "sandbox.refuse.channel",
		"agent_id":       "opencode",
		"workspace_path": workspace,
		"input":          "__MCP_BINDING_TEST__",
		"mcp_binding":    "fixture-tools",
	})
	resp, err := http.Post(stack.server.URL+matrixapi.RunPathV1, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		t.Fatalf("a binding outside the boundary must fail, got %d: %s", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "boundary") {
		t.Fatalf("the refusal must name the boundary condition, got %s", raw)
	}
	if strings.Contains(string(raw), "run_context=authorized") {
		t.Fatalf("nothing must execute outside the boundary: %s", raw)
	}
}
