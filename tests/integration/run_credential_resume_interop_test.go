package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/providers/matrixapi"
)

// TestInteropDurableSessionResumesWithAFreshProcessAndCredential is issue
// #39's acceptance on the live run surface: one durable session is resumed
// exactly across two runs, each run gets its own process lifetime and its own
// run credential, and nothing readable is left behind by either.
func TestInteropDurableSessionResumesWithAFreshProcessAndCredential(t *testing.T) {
	stack := newCredentialStack(t)
	defer stack.server.Close()
	dir := t.TempDir()
	secretA := "synthetic-resume-secret-A\n"
	secretB := "synthetic-resume-secret-B\n"
	pathA := sealedCredential(t, dir, "owner-a.key", secretA)
	pathB := sealedCredential(t, dir, "owner-b.key", secretB)
	// The fixture pins the persisted session after the first run: the second
	// run must resume exactly that session or fail.
	pinPath := filepath.Join(dir, "expected-session")

	run := func(refPath string) (string, string) {
		result := httpRun(t, stack.server.URL, map[string]interface{}{
			"channel_id":     "durable.channel",
			"agent_id":       "opencode",
			"workspace_path": dir,
			"input":          "__RESUME_CREDENTIAL_TEST__",
			"credential_ref": map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": refPath},
		})
		output, _ := result["output"].(string)
		runID, _ := result["run_id"].(string)
		return runID, output
	}

	runA, outputA := run(pathA)

	// Run 1 created the session; pin it as the persisted session the next
	// run is allowed to resume.
	sessionA := fieldOf(outputA, "session:")
	if sessionA == "" || sessionA == "none" {
		t.Fatalf("run A must report the session it created, got %q", outputA)
	}
	if err := os.WriteFile(pinPath, []byte(sessionA+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runB, outputB := run(pathB)
	t.Logf("run A: %s", outputA)
	t.Logf("run B: %s", outputB)

	// The same remote session is resumed exactly - never a replacement.
	if fieldOf(outputB, "resumed_session:") != sessionA || fieldOf(outputB, "session:") != sessionA {
		t.Fatalf("run B must resume exactly %q, got %q", sessionA, outputB)
	}
	// Two distinct process lifetimes and two distinct credential exposures.
	if fieldOf(outputA, "process:") == fieldOf(outputB, "process:") {
		t.Fatalf("each run must get its own process: %q / %q", outputA, outputB)
	}
	digestA, digestB := fieldOf(outputA, "digest="), fieldOf(outputB, "digest=")
	if digestA == "" || digestB == "" || digestA == digestB {
		t.Fatalf("each run must get its own credential exposure: %q / %q", outputA, outputB)
	}
	if fieldOf(outputA, "digest=") != syntheticDigest(secretA) || fieldOf(outputB, "digest=") != syntheticDigest(secretB) {
		t.Fatalf("the exposures must be the runs' own references: %q / %q", outputA, outputB)
	}
	// No readable secret is recorded anywhere: the value never enters Matrix.
	for _, output := range []string{outputA, outputB} {
		if strings.Contains(output, "synthetic-resume-secret") {
			t.Fatalf("the credential value must never appear: %q", output)
		}
	}
	// The association is attributable: distinct runs, one session.
	if runA == runB {
		t.Fatal("two runs must be two runs")
	}
}

// TestInteropDurableResumeRefusesUnsupportedAndForeignSessions exercises the
// refusals: a peer that does not support resume fails the run explicitly, and
// a stale or foreign association is refused - never silently replaced by a
// different session.
func TestInteropDurableResumeRefusesUnsupportedAndForeignSessions(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		fail string
	}{
		{"unsupported resume", []string{"MOCK_REJECT_RESUME=true"}, "does not support resuming"},
		{"stale or foreign association", []string{"MOCK_EXPECTED_SESSION_FILE="}, "no such session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			env := tc.env
			if strings.HasSuffix(env[0], "=") {
				// A pin file naming a session that is not the one requested:
				// the association is foreign and must be refused.
				pin := filepath.Join(dir, "foreign-session")
				if err := os.WriteFile(pin, []byte("sess-foreign\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				env = []string{"MOCK_EXPECTED_SESSION_FILE=" + pin}
			}
			stack := newCredentialStackEnv(t, env...)
			defer stack.server.Close()
			path := sealedCredential(t, dir, "owner.key", "synthetic-resume-secret\n")

			// The first run establishes the association by creating the
			// session; the refusal is about resuming it.
			httpRun(t, stack.server.URL, map[string]interface{}{
				"channel_id":     "durable.channel",
				"agent_id":       "opencode",
				"workspace_path": dir,
				"input":          "__RESUME_CREDENTIAL_TEST__",
				"credential_ref": map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": path},
			})

			var result map[string]interface{}
			status := postJSON(t, stack.server.URL+matrixapi.RunPathV1, map[string]interface{}{
				"channel_id":     "durable.channel",
				"agent_id":       "opencode",
				"workspace_path": dir,
				"input":          "__RESUME_CREDENTIAL_TEST__",
				"credential_ref": map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": path},
			}, &result)
			failed := status < 200 || status >= 300
			if state, _ := result["status"].(string); state == "failed" {
				failed = true
			}
			if !failed {
				t.Fatalf("a refused resume must fail the run explicitly, got %d: %+v", status, result)
			}
			encoded, _ := json.Marshal(result)
			if strings.Contains(string(encoded), "resumed_session:sess-") {
				t.Fatalf("a refused resume must not report a resumed session: %s", encoded)
			}
			if strings.Contains(string(encoded), "synthetic-resume-secret") {
				t.Fatalf("the credential value must never appear: %s", encoded)
			}
		})
	}
}

// fieldOf reads the value after a marker in the fixture report, up to the next
// space.
func fieldOf(output, marker string) string {
	_, rest, ok := strings.Cut(output, marker)
	if !ok {
		return ""
	}
	value, _, _ := strings.Cut(rest, " ")
	return strings.TrimSpace(value)
}
