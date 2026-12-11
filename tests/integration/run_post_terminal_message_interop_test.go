package integration

import (
	"strings"
	"testing"
)

// TestInteropPostTerminalSeparateMessageStaysOutOfTheFinal is issue #48's
// acceptance: the foreground final stays byte-for-byte when a separate message
// arrives after the ACP v1 terminal response. The later unrelated activity is
// surfaced on its own message attribution and never changes the completed
// run's answer; a late chunk of the same message keeps its documented tail
// behavior.
func TestInteropPostTerminalSeparateMessageStaysOutOfTheFinal(t *testing.T) {
	stack := newModelStack(t)
	defer stack.server.Close()
	workspace := t.TempDir()

	// The separate round: a second message id after the terminal response.
	result := httpRun(t, stack.server.URL, map[string]interface{}{
		"channel_id":     "post.terminal.channel",
		"agent_id":       "opencode",
		"workspace_path": workspace,
		"input":          "__POST_TERMINAL_TEST__",
	})
	runID, _ := result["run_id"].(string)
	output, _ := result["output"].(string)
	if !strings.Contains(output, "FOREGROUND_FINAL") {
		t.Fatalf("the foreground final must survive byte-for-byte, got %q", output)
	}
	if strings.Contains(output, "AUTONOMOUS_ROUND") {
		t.Fatalf("a separate round must never join the completed answer, got %q", output)
	}

	// The later activity is surfaced separately: the event feed carries it
	// under its own message attribution.
	events, err := stack.trace.LoadEvents(runID, 200)
	if err != nil {
		t.Fatal(err)
	}
	sawAttributed, sawFinal := false, false
	for _, event := range events {
		if strings.Contains(event.Kind, "message") && strings.Contains(event.Message, "AUTONOMOUS_ROUND") {
			sawAttributed = true
			if event.Metadata["message_id"] != "separate-goal-round" {
				t.Fatalf("the separate round must carry its own message id: %+v", event.Metadata)
			}
		}
		if event.Kind == "agent.message.final" && strings.Contains(event.Message, "FOREGROUND_FINAL") {
			sawFinal = true
			if strings.Contains(event.Message, "AUTONOMOUS_ROUND") {
				t.Fatalf("the final event must hold only the foreground answer: %q", event.Message)
			}
		}
	}
	if !sawAttributed {
		t.Fatal("the separate round must still surface, on its own attribution")
	}
	if !sawFinal {
		t.Fatal("the run must still publish its final")
	}

	// The control: a late chunk of the same message is the documented tail
	// and keeps its behavior.
	tail := httpRun(t, stack.server.URL, map[string]interface{}{
		"channel_id":     "post.terminal.tail.channel",
		"agent_id":       "opencode",
		"workspace_path": workspace,
		"input":          "__POST_TERMINAL_TAIL_TEST__",
	})
	tailOutput, _ := tail["output"].(string)
	if !strings.Contains(tailOutput, "FOREGROUND_FINAL") || !strings.Contains(tailOutput, "AUTONOMOUS_TAIL") {
		t.Fatalf("the documented same-message tail keeps its behavior, got %q", tailOutput)
	}
}
