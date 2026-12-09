package integration

import (
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/runtrace"
)

func subagentEvents(t *testing.T, stack modelStack, runID string) []runtrace.Event {
	t.Helper()
	events, err := stack.trace.LoadEvents(runID, 400)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func metaString(event runtrace.Event, key string) string {
	value, _ := event.Metadata[key].(string)
	return value
}

// TestInteropSubagentEventsAttributeChildrenOnBothGenerations is issue #37's
// acceptance: a peer that owns subagents announces two children, their updates
// interleave while the parent waits, and the run feed carries the structured
// parent/child relationships, the reported child states and the directed
// message attribution - while the root prompt settles on the root's own
// distinct result, not on any child's idle or failure.
func TestInteropSubagentEventsAttributeChildrenOnBothGenerations(t *testing.T) {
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
				"channel_id":     "subagent.channel",
				"agent_id":       "opencode",
				"workspace_path": t.TempDir(),
				"input":          "__SUBAGENT_TEST__",
			})
			runID, _ := result["run_id"].(string)
			events := subagentEvents(t, stack, runID)

			var announces, patches []runtrace.Event
			var directed, childActivity []runtrace.Event
			rootAnswerDigest := runtrace.DigestString("root answer after the children")
			rootAnswer := false
			for _, event := range events {
				switch event.Kind {
				case "agent.subagent.update":
					if metaString(event, "update_kind") == "announce" {
						announces = append(announces, event)
					} else {
						patches = append(patches, event)
					}
				case "agent.subagent.message":
					directed = append(directed, event)
				}
				// Activity that belongs to a child's own transcript: its
				// session is the child and its parent owns it.
				if parent := metaString(event, "parent_session_id"); parent != "" && metaString(event, "session_id") != parent {
					childActivity = append(childActivity, event)
				}
				if event.ContentDigest == rootAnswerDigest && metaString(event, "parent_session_id") == "" {
					rootAnswer = true
				}
			}

			// The parent announces both children, and the relationship is
			// structured: parent, child and the reported state.
			if len(announces) != 2 {
				t.Fatalf("want two child announcements, got %d: %+v", len(announces), announces)
			}
			seen := map[string]bool{}
			for _, event := range announces {
				child := metaString(event, "subagent_session_id")
				seen[child] = true
				if metaString(event, "parent_session_id") == "" || metaString(event, "session_id") == metaString(event, "subagent_session_id") {
					t.Fatalf("the announcement must carry parent and child: %+v", event.Metadata)
				}
				if metaString(event, "subagent_state") != "running" {
					t.Fatalf("the announcement reports the running child: %+v", event.Metadata)
				}
			}
			if !seen["mock-child-a"] || !seen["mock-child-b"] {
				t.Fatalf("both children must be announced: %+v", seen)
			}

			// The children's reported states arrive as patches: one ends
			// cleanly, one fails - and neither settles the root prompt.
			if len(patches) < 2 {
				t.Fatalf("want the children's state patches, got %+v", patches)
			}
			outcome := map[string]string{}
			failed := map[string]bool{}
			for _, event := range patches {
				outcome[metaString(event, "subagent_session_id")] = metaString(event, "subagent_stop_reason")
				if metaString(event, "subagent_error") != "" {
					failed[metaString(event, "subagent_session_id")] = true
				}
			}
			if outcome["mock-child-b"] != "end_turn" || !failed["mock-child-a"] {
				t.Fatalf("the reported child outcomes must be kept: %+v %+v", outcome, failed)
			}

			// Directed messages keep their sender and recipient.
			if len(directed) != 1 {
				t.Fatalf("want one directed message, got %+v", directed)
			}
			if metaString(directed[0], "recipient_session_id") != "mock-child-b" || metaString(directed[0], "sender_session_id") == "" {
				t.Fatalf("the directed message must be attributed: %+v", directed[0].Metadata)
			}

			// Child activity stays distinguishable from the root's transcript.
			if len(childActivity) == 0 {
				t.Fatalf("the children's own activity must carry attribution")
			}
			for _, event := range childActivity {
				if metaString(event, "parent_session_id") == "" || metaString(event, "session_id") == metaString(event, "parent_session_id") {
					t.Fatalf("child activity must name child and parent: %+v", event.Metadata)
				}
			}

			// The root prompt settles on the root's own distinct answer.
			if !rootAnswer {
				t.Fatalf("the root's distinct answer must be recorded, got %d events", len(events))
			}
		})
	}
}

// TestInteropSubagentSurfaceStaysAbsentWithoutTheProviderSurface keeps the
// ordinary path honest: a peer that never exposes subagents produces no
// subagent events, and its run stays exactly as it was.
func TestInteropSubagentSurfaceStaysAbsentWithoutTheProviderSurface(t *testing.T) {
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
				"channel_id":     "plain.channel",
				"agent_id":       "opencode",
				"workspace_path": t.TempDir(),
				"input":          "an ordinary request",
			})
			runID, _ := result["run_id"].(string)
			for _, event := range subagentEvents(t, stack, runID) {
				if strings.HasPrefix(event.Kind, "agent.subagent.") || metaString(event, "parent_session_id") != "" {
					t.Fatalf("an ordinary run carries no subagent surface: %+v", event)
				}
			}
		})
	}
}
