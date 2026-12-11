package runconfig

import (
	"encoding/json"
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
	context := NewRunContext("run-1", "opencode", "", time.Now())
	if err := WriteRunContext(path, context); err != nil {
		t.Fatal(err)
	}
	got, err := ReadRunContext(path)
	if err != nil || got.RunID != "run-1" {
		t.Fatalf("read = %+v, %v", got, err)
	}
	// A retained server is rebound to the next run: the file never keeps the
	// previous run's identity.
	next := NewRunContext("run-2", "opencode", "", time.Now())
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
	if err := WriteRunContext(path, NewRunContext("run-3", "opencode", "", time.Now())); err != nil {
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
	if err := WriteRunContext("", NewRunContext("run", "agent", "", time.Now())); err == nil {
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
	if err := WriteRunContext(filepath.Join(dir, "absent", "context.json"), NewRunContext("run", "agent", "", time.Now())); err == nil {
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

func TestRunContextCarriesTheValidatedCallerRef(t *testing.T) {
	now := time.Date(2026, 12, 9, 20, 0, 0, 0, time.UTC)
	with := NewRunContext("run-1", "opencode", "caller-A", now)
	if with.CallerRef != "caller-A" {
		t.Fatalf("caller ref must round-trip, got %q", with.CallerRef)
	}
	without := NewRunContext("run-1", "opencode", "", now)
	if without.CallerRef != "" {
		t.Fatalf("an absent caller ref stays absent, got %q", without.CallerRef)
	}
	// The authority key covers the full bound identity: a different caller is
	// a different authorization.
	if with.AuthorityKey == without.AuthorityKey {
		t.Fatal("the authority key must attest the caller reference too")
	}
	// An invalid reference never enters the association.
	invalid := NewRunContext("run-1", "opencode", "bad\x00ref", now)
	if invalid.CallerRef != "" {
		t.Fatalf("an invalid caller ref must not enter the association, got %q", invalid.CallerRef)
	}
	encoded, err := json.Marshal(with)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"caller_ref":"caller-A"`) {
		t.Fatalf("the protected association must carry the reference: %s", encoded)
	}
}

func TestNormalizeMCPBindingSocketRules(t *testing.T) {
	approved, err := NormalizeMCPBinding(MCPBinding{Name: "tools", Command: "/bin/tools", Socket: " /run/matrix/tools.sock "})
	if err != nil || approved.Socket != "/run/matrix/tools.sock" {
		t.Fatalf("an absolute socket path is admitted and trimmed: %+v %v", approved, err)
	}
	if _, err := NormalizeMCPBinding(MCPBinding{Name: "tools", Command: "/bin/tools", Socket: "run/tools.sock"}); err == nil {
		t.Fatal("a relative socket path must be refused")
	}
	plain, err := NormalizeMCPBinding(MCPBinding{Name: "tools", Command: "/bin/tools"})
	if err != nil || plain.Socket != "" {
		t.Fatalf("a binding without a socket keeps its rules: %+v %v", plain, err)
	}
}
