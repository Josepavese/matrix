package containersandbox

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Josepavese/matrix/internal/logic/childenv"
)

// fakeEngine writes a stand-in engine CLI: every phase it answers is named by
// the first argument, and each one either works, refuses or hangs.
func fakeEngine(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in engine is a shell script")
	}
	path := filepath.Join(t.TempDir(), "fake-engine")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEngineDeadlineIsPhaseSpecific(t *testing.T) {
	if got := engineDeadline([]string{"create", "--name", "matrix-sandbox-x"}); got != engineCreateTimeout {
		t.Fatalf("creation carries the cold storage preparation, got %s", got)
	}
	for _, args := range [][]string{{"inspect"}, {"image", "inspect"}, {"info"}, {"exec"}, {"rm"}, {"context", "inspect"}, nil} {
		if got := engineDeadline(args); got != engineCommandTimeout {
			t.Fatalf("phase %v is a cheap engine read, got %s", args, got)
		}
	}
}

func TestEngineFailureNamesWhatEndedTheCall(t *testing.T) {
	cases := []struct {
		name      string
		parentErr error
		runErr    error
		want      string
	}{
		{"caller cancellation", context.Canceled, context.Canceled, "cancelled (create)"},
		{"caller deadline", context.DeadlineExceeded, context.DeadlineExceeded, "cancelled (create)"},
		{"phase deadline", nil, context.DeadlineExceeded, "create exceeded its 5m0s deadline"},
		{"engine refusal", nil, os.ErrInvalid, "operation failed (create)"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := engineFailure([]string{"create"}, testCase.parentErr, testCase.runErr, engineCreateTimeout)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("must report %q, got %v", testCase.want, err)
			}
			if testCase.name == "phase deadline" && !strings.Contains(err.Error(), "per-UID storage") {
				t.Fatalf("a cold preparation deadline must name the work it waited for, got %v", err)
			}
		})
	}
}

func TestEngineCommandReportsARefusalAndACancellation(t *testing.T) {
	engine := fakeEngine(t, `
case "$1" in
  refuse) echo "rejected" >&2; exit 3 ;;
  hang) sleep 30 ;;
  work) exit 0 ;;
esac`)

	if _, err := engineCommand(context.Background(), engine, childenv.Environment(), "refuse"); err == nil || !strings.Contains(err.Error(), "operation failed (refuse)") {
		t.Fatalf("an engine refusal must stay an operation failure, got %v", err)
	}
	if _, err := engineCommand(context.Background(), engine, childenv.Environment(), "work"); err != nil {
		t.Fatalf("a working phase must succeed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	_, err := engineCommand(ctx, engine, childenv.Environment(), "hang")
	if err == nil || !strings.Contains(err.Error(), "cancelled (hang)") {
		t.Fatalf("the caller's cancellation must end the call, got %v", err)
	}
	if time.Since(started) > 10*time.Second {
		t.Fatal("cancellation must not wait for the phase deadline")
	}
}

// TestEngineCommandCreateOutlivesTheShortDeadline is issue #53's mechanism: a
// rootless engine prepares the image's per-UID storage on create, and that work
// lawfully outlives the deadline every other phase keeps.
func TestEngineCommandCreateOutlivesTheShortDeadline(t *testing.T) {
	if os.Getenv("MATRIX_REAL_CONTAINER_ENGINE") == "" {
		t.Skip("set MATRIX_REAL_CONTAINER_ENGINE for a real engine timing proof")
	}
	engine := fakeEngine(t, `
case "$1" in
  create) sleep 17; exit 0 ;;
  *) exit 0 ;;
esac`)

	started := time.Now()
	if _, err := engineCommand(context.Background(), engine, childenv.Environment(), "create", "--name", "matrix-sandbox-x"); err != nil {
		t.Fatalf("a creation that outlives the short deadline must complete: %v", err)
	}
	if time.Since(started) < engineCommandTimeout {
		t.Fatal("the proof must run past the short deadline to discriminate it")
	}
}

// TestEngineCommandTimesOutWithAPhaseSpecificResult keeps the other side: a
// phase that hangs past its own deadline is reported as that phase's deadline,
// never as a rejected engine option.
func TestEngineCommandTimesOutWithAPhaseSpecificResult(t *testing.T) {
	if os.Getenv("MATRIX_REAL_CONTAINER_ENGINE") == "" {
		t.Skip("set MATRIX_REAL_CONTAINER_ENGINE for a real engine timing proof")
	}
	engine := fakeEngine(t, `
case "$1" in
  inspect) sleep 40 ;;
  *) exit 0 ;;
esac`)

	started := time.Now()
	_, err := engineCommand(context.Background(), engine, childenv.Environment(), "inspect", "--format", "{{json .State}}")
	if err == nil || !strings.Contains(err.Error(), "inspect exceeded its 15s deadline") {
		t.Fatalf("a hung phase must report its own deadline, got %v", err)
	}
	if time.Since(started) > 25*time.Second {
		t.Fatal("the phase deadline must end the call")
	}
}
