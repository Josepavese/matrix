package integration

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/providers/matrixapi"
)

// TestInteropMCPBindingRunAssociationIsAuthoritative is issue #38's
// acceptance: an operator-approved binding is mounted through ACP for an
// authorized run, and the mounted server sees the run association of exactly
// that run at invocation time - outside model input and tool arguments.
func TestInteropMCPBindingRunAssociationIsAuthoritative(t *testing.T) {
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
			workspace := t.TempDir()

			result := httpRun(t, stack.server.URL, map[string]interface{}{
				"channel_id":     "mcp.channel",
				"agent_id":       "opencode",
				"workspace_path": workspace,
				"input":          "__MCP_BINDING_TEST__",
				"mcp_binding":    "fixture-tools",
			})
			runID, _ := result["run_id"].(string)
			output, _ := result["output"].(string)
			if !strings.Contains(output, "run_context=authorized run_id="+runID) {
				t.Fatalf("the mounted server must see this run's authority at invocation, got %q", output)
			}
			if !strings.Contains(output, "mount=fixture-tools mount_run_context=true") {
				t.Fatalf("the binding must be mounted with the run association, got %q", output)
			}
		})
	}
}

// TestInteropMCPBindingRebindsAcrossRunsAndWithdrawsAtRunEnd pins the
// authority lifecycle: a server retained across runs is rebound to the current
// run and never carries a previous one, and the end state of a run is no
// authority at all.
func TestInteropMCPBindingRebindsAcrossRunsAndWithdrawsAtRunEnd(t *testing.T) {
	stack := newModelStack(t)
	defer stack.server.Close()
	workspace := t.TempDir()

	run := func(channel, input string) (string, string) {
		result := httpRun(t, stack.server.URL, map[string]interface{}{
			"channel_id":     channel,
			"agent_id":       "opencode",
			"workspace_path": workspace,
			"input":          input,
			"mcp_binding":    "fixture-tools",
		})
		runID, _ := result["run_id"].(string)
		output, _ := result["output"].(string)
		return runID, output
	}

	runA, outputA := run("mcp.channel.a", "__MCP_BINDING_TEST__")
	runB, outputB := run("mcp.channel.b", "__MCP_BINDING_TEST__")

	if !strings.Contains(outputA, "run_id="+runA) || !strings.Contains(outputB, "run_id="+runB) {
		t.Fatalf("each run must see its own authority: A=%q B=%q", outputA, outputB)
	}
	if strings.Contains(outputB, "run_id="+runA) {
		t.Fatalf("a retained server must not carry a previous run's authority: %q", outputB)
	}

	// The end state of both runs is absence: a call now finds no authority.
	entries, err := os.ReadDir(stack.authorityDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			t.Fatalf("run association must be withdrawn at run end, found %s", entry.Name())
		}
	}
}

// TestInteropMCPBindingRefusesUnknownBinding keeps the selection honest: a
// name the operator never approved fails explicitly and mounts nothing.
func TestInteropMCPBindingRefusesUnknownBinding(t *testing.T) {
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
				"channel_id":     "mcp.channel",
				"agent_id":       "opencode",
				"workspace_path": t.TempDir(),
				"input":          "__MCP_BINDING_TEST__",
				"mcp_binding":    "missing-tools",
			}, &result)
			failed := status < http.StatusOK || status >= http.StatusMultipleChoices
			if state, _ := result["status"].(string); state == "failed" {
				failed = true
			}
			if !failed {
				t.Fatalf("an unapproved binding must fail explicitly, got %d: %+v", status, result)
			}
			encoded, _ := json.Marshal(result)
			if !strings.Contains(string(encoded), "missing-tools") {
				t.Fatalf("the refusal must name the binding, got %s", encoded)
			}
		})
	}
}

// TestInteropCallerRefIsCarriedOnlyInTheProtectedAssociation is issue #43's
// acceptance: the submitter's validated opaque reference reaches the mounted
// server through the protected run association on the first call, is replaced
// exactly like run identity across consecutive runs on one session, and
// belongs to nothing else Matrix records.
func TestInteropCallerRefIsCarriedOnlyInTheProtectedAssociation(t *testing.T) {
	stack := newModelStack(t)
	defer stack.server.Close()
	workspace := t.TempDir()

	runIDs := make([]string, 0, 3)
	run := func(callerRef string) string {
		payload := map[string]interface{}{
			"channel_id":     "caller.channel",
			"agent_id":       "opencode",
			"workspace_path": workspace,
			"input":          "__MCP_BINDING_TEST__",
			"mcp_binding":    "fixture-tools",
		}
		if callerRef != "" {
			payload["caller_ref"] = callerRef
		}
		result := httpRun(t, stack.server.URL, payload)
		output, _ := result["output"].(string)
		runID, _ := result["run_id"].(string)
		runIDs = append(runIDs, runID)
		return output
	}

	outputA := run("caller-A")
	outputB := run("caller-B")
	outputC := run("")

	// Two consecutive runs on one session carry their own reference into the
	// protected association - proved by digest, never echoed raw - and a run
	// without one reports it absent.
	digestA := callerDigest("caller-A")
	digestB := callerDigest("caller-B")
	if !strings.Contains(outputA, "caller_ref_digest="+digestA) || !strings.Contains(outputB, "caller_ref_digest="+digestB) {
		t.Fatalf("each run's association must carry its own caller reference: %q / %q", outputA, outputB)
	}
	if strings.Contains(outputA, digestB) || strings.Contains(outputB, digestA) {
		t.Fatalf("a retained server must never see a previous run's reference: %q / %q", outputA, outputB)
	}
	if !strings.Contains(outputC, "caller_ref=absent") {
		t.Fatalf("an absent reference reports itself absent, got %q", outputC)
	}
	// The raw reference belongs to no public surface: neither the outputs nor
	// the run trace ever carry it, even though the protected association does.
	for _, output := range []string{outputA, outputB} {
		if strings.Contains(output, "caller-A") || strings.Contains(output, "caller-B") {
			t.Fatalf("normal output must not carry the raw reference: %q", output)
		}
	}
	for _, runID := range runIDs {
		events, err := stack.trace.LoadEvents(runID, 200)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			encoded, _ := json.Marshal(event)
			if strings.Contains(string(encoded), "caller-A") || strings.Contains(string(encoded), "caller-B") {
				t.Fatalf("the public trace must not carry the raw reference: %s", encoded)
			}
		}
	}
}

// callerDigest is the fixture's proof shape: the association carries the
// value, every observable surface only its digest.
func callerDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:6])
}
