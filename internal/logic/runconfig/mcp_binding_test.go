package runconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeMCPBindingName(t *testing.T) {
	if _, err := NormalizeMCPBindingName("Fixture Tools!"); err == nil {
		t.Fatal("a selection name must be a name, not free text")
	}
	if got, err := NormalizeMCPBindingName(" fixture-tools "); err != nil || got != "fixture-tools" {
		t.Fatalf("trimmed name = %q, %v", got, err)
	}
}

func TestNormalizeMCPBindingRefusesAmbiguousDefinitions(t *testing.T) {
	if _, err := NormalizeMCPBinding(MCPBinding{Name: "tools"}); err == nil {
		t.Fatal("a definition must pin command or url")
	}
	if _, err := NormalizeMCPBinding(MCPBinding{Name: "tools", Command: "server", URL: "https://x"}); err == nil {
		t.Fatal("command and url together must be refused")
	}
	if _, err := NormalizeMCPBinding(MCPBinding{Name: "tools", Command: "server", Env: [][2]string{{MCPBindingEnvName, "/tmp/x"}}}); err == nil {
		t.Fatal("the run association name is runtime-owned and must not be defined")
	}
	binding, err := NormalizeMCPBinding(MCPBinding{Name: "tools", Command: "/opt/server", Env: [][2]string{{"TOKEN", "static"}}})
	if err != nil || binding.Name != "tools" {
		t.Fatalf("a pinned definition must normalize: %+v %v", binding, err)
	}
}

func TestRunContextLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "context.json")
	context := NewRunContext("run-1", "opencode", time.Now())
	if err := WriteRunContext(path, context); err != nil {
		t.Fatal(err)
	}
	got, err := ReadRunContext(path)
	if err != nil || got.RunID != "run-1" {
		t.Fatalf("read = %+v, %v", got, err)
	}
	// A retained server is rebound to the next run: the file never keeps the
	// previous run's identity.
	next := NewRunContext("run-2", "opencode", time.Now())
	if err := WriteRunContext(path, next); err != nil {
		t.Fatal(err)
	}
	got, err = ReadRunContext(path)
	if err != nil || got.RunID != "run-2" || got.AuthorityKey == context.AuthorityKey {
		t.Fatalf("rebind = %+v, %v", got, err)
	}
	// The end state is absence: a stale call finds no authority and is denied.
	if err := RemoveRunContext(path); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRunContext(path); !os.IsNotExist(err) {
		t.Fatalf("a withdrawn run association must be absent, got %v", err)
	}
	if err := RemoveRunContext(path); err != nil {
		t.Fatalf("withdrawing twice must succeed: %v", err)
	}
	// Owner-only permissions: the file states who may act and must not be
	// writable by the work it authorizes.
	if err := WriteRunContext(path, NewRunContext("run-3", "opencode", time.Now())); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("run association permissions = %o, want 600", perm)
	}
	if strings.Contains(info.Name(), "..") {
		t.Fatal("the path must be plain")
	}
}

func TestMCPBindingEveryRefusalPath(t *testing.T) {
	if _, err := NormalizeMCPBindingName(""); err == nil {
		t.Fatal("an empty selection must be refused")
	}
	if _, err := NormalizeMCPBindingName(strings.Repeat("a", MCPBindingNameMaxBytes+1)); err == nil {
		t.Fatal("an oversized selection must be refused")
	}
	if _, err := NormalizeMCPBinding(MCPBinding{Name: "Bad Name", Command: "server"}); err == nil {
		t.Fatal("an invalid name must refuse the definition")
	}
	if _, err := NormalizeMCPBinding(MCPBinding{Name: "tools", Command: "server", Args: []string{"bad\x00arg"}}); err == nil {
		t.Fatal("a NUL in args must be refused")
	}
	if _, err := NormalizeMCPBinding(MCPBinding{Name: "tools", Command: "relative/server"}); err == nil {
		t.Fatal("a relative command must be refused")
	}
	if _, err := NormalizeMCPBinding(MCPBinding{Name: "tools", URL: "ftp://x"}); err == nil {
		t.Fatal("a non-http url must be refused")
	}
	if _, err := NormalizeMCPBinding(MCPBinding{Name: "tools", Command: "server", Env: [][2]string{{"BAD NAME", "v"}}}); err == nil {
		t.Fatal("a malformed env name must be refused")
	}
}

func TestRunContextRefusalPaths(t *testing.T) {
	if err := WriteRunContext("", NewRunContext("run", "agent", time.Now())); err == nil {
		t.Fatal("an empty path must be refused")
	}
	path := filepath.Join(t.TempDir(), "context.json")
	if err := WriteRunContext(path, RunContext{}); err == nil {
		t.Fatal("a context that names no run must be refused")
	}
	if err := RemoveRunContext(""); err != nil {
		t.Fatalf("an empty path withdraws nothing and must succeed: %v", err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRunContext(path); err == nil {
		t.Fatal("a context that names no run must read as no authority")
	}
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRunContext(path); err == nil {
		t.Fatal("an unreadable context must read as no authority")
	}
	if _, err := ReadRunContext(filepath.Join(t.TempDir(), "absent.json")); err == nil {
		t.Fatal("a missing file must read as no authority")
	}
}

func TestRunContextStorageFailurePaths(t *testing.T) {
	dir := t.TempDir()
	// A write whose parent does not exist fails and is reported.
	if err := WriteRunContext(filepath.Join(dir, "absent", "context.json"), NewRunContext("run", "agent", time.Now())); err == nil {
		t.Fatal("an unwritable location must be reported")
	}
	// A withdraw of something that is not a removable file fails and is
	// reported: absence is the end state, but a refusal to reach it is not.
	nested := filepath.Join(dir, "blocker")
	if err := os.MkdirAll(filepath.Join(nested, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := RemoveRunContext(nested); err == nil {
		t.Fatal("a failed withdraw must be reported")
	}
}
