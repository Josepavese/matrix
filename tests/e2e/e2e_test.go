package e2e_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
)

var binPath string

func TestMain(m *testing.M) {
	// Retire what a killed run left behind before adding to it.
	sweepStaleE2EDirs()
	// Build the matrix binary for E2E testing
	tmpDir, err := os.MkdirTemp("", "matrix-e2e-*")
	if err != nil {
		os.Exit(1)
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }

	binPath = filepath.Join(tmpDir, "matrix")
	cmd := exec.Command("go", "build", "-o", binPath, "github.com/Josepavese/matrix/cmd/matrix")
	if out, err := cmd.CombinedOutput(); err != nil {
		_, _ = os.Stderr.Write(out)
		cleanup()
		os.Exit(1)
	}

	// Run tests
	code := testscript.RunMain(m, map[string]func() int{})
	cleanup()
	os.Exit(code)
}

// sweepStaleE2EDirs retires build workspaces an interrupted run left behind.
// The cleanup above covers every normal path; a killed run has none. A run
// owns its directory for minutes, so only day-old directories are swept and a
// concurrent run is never touched.
func sweepStaleE2EDirs() {
	matches, err := filepath.Glob(filepath.Join(os.TempDir(), "matrix-e2e-*"))
	if err != nil {
		return
	}
	for _, dir := range matches {
		if info, err := os.Stat(dir); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(dir)
		}
	}
}

func TestScripts(t *testing.T) {
	testscript.Run(t, testscript.Params{
		Dir: ".",
		Setup: func(env *testscript.Env) error {
			// Add the temp directory containing the 'matrix' binary to PATH
			env.Setenv("PATH", filepath.Dir(binPath)+string(os.PathListSeparator)+os.Getenv("PATH"))
			env.Setenv("MATRIX_HOME", filepath.Join(env.WorkDir, ".matrix-home"))
			return nil
		},
	})
}
