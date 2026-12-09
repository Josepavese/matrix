package integration

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/providers/matrixapi"
)

// TestInteropExpectedLogicalSessionPinsExactRouting is issue #45's acceptance:
// a governed caller pins the exact logical session it read back, and dispatch
// proves the match - channel binding, agent and canonical workspace - before
// any prompt, provider credential or MCP mount. A changed or foreign active
// session fails with zero provider prompts, and without a pin the ordinary
// workspace-affinity behavior is untouched.
func TestInteropExpectedLogicalSessionPinsExactRouting(t *testing.T) {
	stack := newModelStack(t)
	defer stack.server.Close()
	workspace := t.TempDir()

	// Two governed channels on one registered workspace, each with its own
	// explicit logical session and its own history.
	created := map[string]string{}
	for _, channel := range []string{"pin.channel-a", "pin.channel-b"} {
		result := httpSessionAction(t, stack.server.URL, map[string]interface{}{
			"action":         "new",
			"channel_id":     channel,
			"agent_id":       "opencode",
			"workspace_path": workspace,
		})
		created[channel] = result.ActiveSessionID
	}
	if created["pin.channel-a"] == "" || created["pin.channel-a"] == created["pin.channel-b"] {
		t.Fatalf("each channel must own its session: %+v", created)
	}

	run := func(channel, pin string) (int, string, string) {
		payload := map[string]interface{}{
			"channel_id":     channel,
			"agent_id":       "opencode",
			"workspace_path": workspace,
			"input":          "__MCP_BINDING_TEST__",
			"mcp_binding":    "fixture-tools",
		}
		if pin != "" {
			payload["expected_logical_session_id"] = pin
		}
		var result map[string]interface{}
		status := postJSON(t, stack.server.URL+matrixapi.RunPathV1, payload, &result)
		output, _ := result["output"].(string)
		runID, _ := result["run_id"].(string)
		return status, runID, output
	}

	// Each pinned run lands in its own session's history.
	for _, channel := range []string{"pin.channel-a", "pin.channel-b"} {
		status, runID, output := run(channel, created[channel])
		if status != 201 || !strings.Contains(output, "run_context=authorized") {
			t.Fatalf("the pinned run must dispatch, got %d %q", status, output)
		}
		if runID == "" {
			t.Fatal("a dispatched run has an identity")
		}
	}

	// A foreign pin and a changed active session both fail before the prompt:
	// zero provider prompts reach the agent.
	for name, tc := range map[string]struct {
		channel, pin string
	}{
		"foreign session":        {"pin.channel-a", "sess-foreign"},
		"changed active session": {"pin.channel-a", created["pin.channel-b"]},
	} {
		status, runID, output := run(tc.channel, tc.pin)
		if status == 201 || strings.Contains(output, "run_context=authorized") {
			t.Fatalf("%s must be refused before dispatch, got %d %q", name, status, output)
		}
		if runID != "" {
			events, err := stack.trace.LoadEvents(runID, 200)
			if err != nil {
				t.Fatal(err)
			}
			for _, event := range events {
				// The planner and the local routing record may describe what
				// would have been dispatched; what must not exist is provider
				// wire activity - no session or prompt ever reached the agent.
				if strings.HasPrefix(event.ProtocolMethod, "session/") {
					encoded, _ := json.Marshal(event)
					t.Fatalf("%s must produce zero provider prompts: %s", name, encoded)
				}
			}
		}
	}

	// The channel's active session changes; a run pinned to the previous one
	// is refused, while an unpinned run still follows the workspace affinity.
	replaced := httpSessionAction(t, stack.server.URL, map[string]interface{}{
		"action":     "new",
		"channel_id": "pin.channel-a",
		"agent_id":   "opencode",
	})
	if replaced.ActiveSessionID == created["pin.channel-a"] {
		t.Fatal("the fixture must change the active session")
	}
	if status, _, _ := run("pin.channel-a", created["pin.channel-a"]); status == 201 {
		t.Fatal("a pin to a replaced session must be refused")
	}
	if status, _, output := run("pin.channel-a", ""); status != 201 || !strings.Contains(output, "run_context=authorized") {
		t.Fatalf("without a pin, workspace affinity applies unchanged, got %d %q", status, output)
	}
}
