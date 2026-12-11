package containersandbox

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestSmokeRealRetirementRemovesOwnedStoppedContainers is issue #46's
// mechanism proof on a real engine: the retirement phase removes every
// container this owner created - including the stopped ones a completed
// session leaves behind - and leaves containers owned by others in custody.
func TestSmokeRealRetirementRemovesOwnedStoppedContainers(t *testing.T) {
	engine := os.Getenv("MATRIX_REAL_CONTAINER_ENGINE")
	if engine == "" {
		t.Skip("set MATRIX_REAL_CONTAINER_ENGINE for a real cached-image retirement proof")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A container owned by somebody else stays in custody throughout.
	foreign, err := engineCommand(context.Background(), engine, nil, "run", "--detach", "--pull", "never", testPolicy(engine, t.TempDir()).Image, "/bin/sh", "-c", "sleep 30")
	if err != nil {
		t.Fatal(err)
	}
	foreignID := string(foreign)
	defer func() { _, _ = engineCommand(context.Background(), engine, nil, "rm", "--force", foreignID) }()
	if _, err := engineCommand(context.Background(), engine, nil, "inspect", foreignID); err != nil {
		t.Fatal("custody container missing at start")
	}

	// Two completed sessions, exactly as a finished run leaves them: the
	// fixture process exits and its container stops.
	owned := make([]*Transport, 0, 2)
	for _, identity := range []string{"retire-proof-a", "retire-proof-b"} {
		workspace, state := t.TempDir(), t.TempDir()
		transport, err := Start(ctx, Launch{
			Policy:    testPolicy(engine, state),
			Workspace: workspace,
			Identity:  identity,
			Command:   "/bin/sh",
			Args:      []string{"-c", "printf done; sleep 2"},
		})
		if err != nil {
			t.Fatal(err)
		}
		owned = append(owned, transport)
		deadline := time.Now().Add(8 * time.Second)
		for {
			if _, err := engineCommand(context.Background(), engine, nil, "inspect", transport.name); err != nil {
				t.Fatal("owned container missing before completion", identity)
			}
			out, _ := engineCommand(context.Background(), engine, nil, "inspect", "--format", "{{.State.Status}}", transport.name)
			if string(out) == "exited\n" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("fixture session did not complete", identity)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	// The retirement phase closes the owner's transports; the daemon's
	// shutdown join (cmd/matrix) waits for exactly this before exiting.
	for _, transport := range owned {
		if err := transport.Close(); err != nil {
			t.Fatal("retirement reported failure", err)
		}
	}
	for _, transport := range owned {
		if _, err := engineCommand(context.Background(), engine, nil, "inspect", transport.name); err == nil {
			t.Fatal("owned stopped container remains after retirement", transport.name)
		}
	}

	// Custody: the container owned by another run is untouched.
	if _, err := engineCommand(context.Background(), engine, nil, "inspect", foreignID); err != nil {
		t.Fatal("retirement removed a container it did not own")
	}
}
