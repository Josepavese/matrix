package containersandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Josepavese/matrix/internal/logic/childenv"
)

// TestSmokeRealRuntimeFileMountIsReadableInTheGuest is issue #40's mechanism:
// a Matrix-owned runtime file is readable by the peer and its tool servers
// inside the sandbox, exactly at the path their environment names, without
// exposing any directory - and once the host withdraws it, the guest reads
// nothing.
func TestSmokeRealRuntimeFileMountIsReadableInTheGuest(t *testing.T) {
	engine := os.Getenv("MATRIX_REAL_CONTAINER_ENGINE")
	if engine == "" {
		t.Skip("set MATRIX_REAL_CONTAINER_ENGINE for a real runtime file mount proof")
	}
	dir := t.TempDir()
	authority := filepath.Join(dir, "run-authority.json")
	if err := os.WriteFile(authority, []byte(`{"run_id":"run-proof"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// The guest process reads the association at its own path and records what
	// it saw in the persistent session state, which the host reads back.
	workspace, state := t.TempDir(), t.TempDir()
	command := "/bin/sh"
	transport, err := Start(context.Background(), Launch{
		Policy: testPolicy(engine, state), Workspace: workspace, Identity: "projection-proof",
		Command: command, Args: []string{"-c", "(cat " + authority + " > /home/matrix/proof 2>/dev/null || printf DENIED > /home/matrix/proof); sleep 2"},
		FileMounts: []string{authority},
	})
	if err != nil {
		t.Fatal(err)
	}
	proof := filepath.Join(StateDirectory(state, workspace, "projection-proof", command), "proof")
	deadline := time.Now().Add(15 * time.Second)
	var seen string
	for {
		data, err := os.ReadFile(proof)
		if err == nil {
			seen = string(data)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the guest did not record its read: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if seen != `{"run_id":"run-proof"}` {
		t.Fatalf("the association must be readable in the guest at its own path: %q", seen)
	}

	// The run's stop ends the projection: the container is retired and the
	// host withdraws the file, so nothing reads the association after it.
	if err := transport.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(authority); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(authority); !os.IsNotExist(err) {
		t.Fatalf("the withdrawn association must be gone: %v", err)
	}
	// A launch without the approved file refuses instead of starting open.
	workspace, state = t.TempDir(), t.TempDir()
	if _, err := Start(context.Background(), Launch{
		Policy: testPolicy(engine, state), Workspace: workspace, Identity: "projection-proof",
		Command: command, Args: []string{"-c", "sleep 2"},
		FileMounts: []string{authority},
	}); err == nil {
		t.Fatal("a launch whose association is absent must refuse")
	}
}

// TestSmokeRealGuestEvidenceBindsTheStoreGeneration is issue #44's mechanism:
// the guest executable is hashed before the run and bound to the approved
// identity - absent or mismatched evidence refuses the container.
func TestSmokeRealGuestEvidenceBindsTheStoreGeneration(t *testing.T) {
	engine := os.Getenv("MATRIX_REAL_CONTAINER_ENGINE")
	if engine == "" {
		t.Skip("set MATRIX_REAL_CONTAINER_ENGINE for a real guest evidence proof")
	}
	workspace, state := t.TempDir(), t.TempDir()
	// The approved identity of a file the image really carries.
	probe, err := Start(context.Background(), Launch{
		Policy: testPolicy(engine, state), Workspace: workspace, Identity: "evidence-probe",
		Command: "/bin/sh", Args: []string{"-c", "sleep 2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	raw, err := engineCommand(context.Background(), probe.engine, childenv.Environment(), "cp", probe.name+":/etc/os-release", "-")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	approved := hex.EncodeToString(sum[:])

	start := func(evidence []GuestFileEvidence) error {
		workspace, state := t.TempDir(), t.TempDir()
		transport, err := Start(context.Background(), Launch{
			Policy: testPolicy(engine, state), Workspace: workspace, Identity: "evidence-proof",
			Command: "/bin/sh", Args: []string{"-c", "sleep 2"},
			GuestFileEvidence: evidence,
		})
		if err != nil {
			return err
		}
		return transport.Close()
	}

	// The approved identity passes.
	if err := start([]GuestFileEvidence{{Path: "/etc/os-release", SHA256: approved}}); err != nil {
		t.Fatalf("the approved guest identity must pass: %v", err)
	}
	// A mismatched identity refuses the container.
	if err := start([]GuestFileEvidence{{Path: "/etc/os-release", SHA256: "0000000000000000000000000000000000000000000000000000000000000000"}}); err == nil {
		t.Fatal("a mismatched guest identity must refuse")
	}
	// Absent evidence refuses too - the guest carries no approved file.
	if err := start([]GuestFileEvidence{{Path: "/etc/matrix-not-present", SHA256: approved}}); err == nil {
		t.Fatal("absent guest evidence must refuse")
	}
}

// TestSmokeRealEnforcedLimitsComeFromTheKernel is issue #50's acceptance: the
// same user and fixture on cgroup v2 observe all four limits in the kernel's
// own record - a compatibility API response is never the proof.
func TestSmokeRealEnforcedLimitsComeFromTheKernel(t *testing.T) {
	engine := os.Getenv("MATRIX_REAL_CONTAINER_ENGINE")
	if engine == "" {
		t.Skip("set MATRIX_REAL_CONTAINER_ENGINE for a real enforced limits proof")
	}
	workspace, state := t.TempDir(), t.TempDir()
	transport, err := Start(context.Background(), Launch{
		Policy: testPolicy(engine, state), Workspace: workspace, Identity: "limits-proof",
		Command: "/bin/sh", Args: []string{"-c", "sleep 20"},
	})
	if err != nil {
		t.Fatalf("the requested boundary must start: %v", err)
	}
	defer transport.Close()

	pidOutput, err := engineCommand(context.Background(), transport.engine, childenv.Environment(), "inspect", "--format", "{{.State.Pid}}", transport.name)
	if err != nil {
		t.Fatal(err)
	}
	group, err := cgroupV2Path(strings.TrimSpace(string(pidOutput)))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"memory.max":      "67108864",
		"memory.swap.max": "0",
		"cpu.max":         "100000 100000",
		"pids.max":        "32",
	}
	for file, expected := range want {
		raw, err := os.ReadFile(filepath.Join(group, file))
		if err != nil {
			t.Fatalf("the kernel must record the enforced limits: %v", err)
		}
		if got := strings.TrimSpace(string(raw)); got != expected {
			t.Fatalf("the kernel records %s=%q, want %q", file, got, expected)
		}
	}
}
