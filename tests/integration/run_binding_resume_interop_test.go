package integration

import (
	"strings"
	"testing"
)

// TestInteropMCPBindingSurvivesStrictDurableResume is issue #41's regression:
// the run's selected binding must be carried through the strict resume, so a
// resumed session sees the same mount as the session it was authorized for -
// while each run still gets its own process and its own run association, and a
// run without the binding gets no mount at all.
func TestInteropMCPBindingSurvivesStrictDurableResume(t *testing.T) {
	stack := newModelStack(t)
	defer stack.server.Close()
	workspace := t.TempDir()
	// The issue's scenario: each run carries its own process-bound reference,
	// so each run is its own process lifetime on the durable session.
	refA := sealedCredential(t, workspace, "owner-a.key", "synthetic-resume-secret-A\n")
	refB := sealedCredential(t, workspace, "owner-b.key", "synthetic-resume-secret-B\n")
	refC := sealedCredential(t, workspace, "owner-c.key", "synthetic-resume-secret-C\n")

	run := func(binding bool, ref string) string {
		payload := map[string]interface{}{
			"channel_id":     "binding.resume.channel",
			"agent_id":       "opencode",
			"workspace_path": workspace,
			"input":          "__RESUME_CREDENTIAL_TEST__",
			"credential_ref": map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": ref},
		}
		if binding {
			payload["mcp_binding"] = "fixture-tools"
		}
		result := httpRun(t, stack.server.URL, payload)
		output, _ := result["output"].(string)
		return output
	}

	outputA := run(true, refA)
	outputB := run(true, refB)
	outputC := run(false, refC)

	// Both binding runs carry the mount and their own run association, on one
	// durable session resumed by the second run.
	for _, output := range []string{outputA, outputB} {
		if !strings.Contains(output, "mount=fixture-tools mount_run_context=true") {
			t.Fatalf("a binding run must carry its mount, got %q", output)
		}
		if !strings.Contains(output, "run_context=authorized") {
			t.Fatalf("a binding run must carry its run association, got %q", output)
		}
	}
	if fieldOf(outputA, "session:") == "" || fieldOf(outputA, "session:") != fieldOf(outputB, "session:") {
		t.Fatalf("both runs must share one durable session: %q / %q", outputA, outputB)
	}
	if fieldOf(outputB, "resumed_session:") != fieldOf(outputA, "session:") {
		t.Fatalf("the second run must resume the first run's session exactly: %q", outputB)
	}
	if fieldOf(outputA, "process:") == fieldOf(outputB, "process:") {
		t.Fatalf("each run must get its own process: %q / %q", outputA, outputB)
	}
	// A run without the binding gets no mount.
	if !strings.Contains(outputC, "mount=none") {
		t.Fatalf("a run without the binding must get no mount, got %q", outputC)
	}
}
