package agents

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/providerfailure"
	"github.com/Josepavese/matrix/internal/middleware"
)

type capabilityCaptureClient struct {
	report middleware.ProviderCapabilityReport
}

func (c *capabilityCaptureClient) ExecuteTurn(context.Context, middleware.ConversationTurn) (middleware.ConversationResult, error) {
	return middleware.ConversationResult{}, nil
}
func (c *capabilityCaptureClient) Close() error { return nil }
func (c *capabilityCaptureClient) Alive() bool  { return true }
func (c *capabilityCaptureClient) ProtocolCapabilities() middleware.ProviderCapabilityReport {
	return c.report
}

type capabilityWorkspaceFactory struct {
	client *capabilityCaptureClient
	cwd    string
}

func (f *capabilityWorkspaceFactory) NewClient(_ context.Context, _ middleware.ProtocolEndpoint, deps middleware.ConversationFactoryDeps) (middleware.ConversationClient, error) {
	f.cwd = deps.Cwd
	return f.client, nil
}

// TestCapabilitiesProbeUsesAdmittedWorkspaceForColdSandboxedClient pins issue
// #54's routing half: with the daemon cwd overlapping sandbox state, a cold
// capability probe must start in the admitted run workspace instead.
func TestCapabilitiesProbeUsesAdmittedWorkspaceForColdSandboxedClient(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "sandbox-state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	factory := &capabilityWorkspaceFactory{client: &capabilityCaptureClient{report: middleware.ProviderCapabilityReport{
		Content: map[string]middleware.CapabilityDescriptor{"image": {Name: "image", Supported: true}},
	}}}
	router := NewRouter(capabilityEndpointResolver{endpoint: middleware.ProtocolEndpoint{
		Kind: middleware.ProtocolKindACP, Transport: "stdio", Command: "agent",
		Sandbox: &middleware.SandboxPolicy{Container: &middleware.ContainerSandbox{
			Engine: "unused", Image: "cached:linux", WorkspaceAccess: "read-only", Network: "none",
			StateDir: state, User: "1000:1000", MemoryBytes: 64 << 20, CPUs: 1, Pids: 32,
		}},
	}})
	defer router.Close()
	router.SetFS(nil, home)
	router.factory[middleware.ProtocolKindACP] = factory

	report, err := router.AgentCapabilitiesForWorkspace(context.Background(), "agent", workspace)
	if err != nil {
		t.Fatal(err)
	}
	if factory.cwd != workspace {
		t.Fatalf("cold capability probe started in %q, want admitted workspace %q", factory.cwd, workspace)
	}
	if !report.Content["image"].Supported {
		t.Fatal("capability report lost")
	}
}

type capabilityEndpointResolver struct {
	endpoint middleware.ProtocolEndpoint
}

func (r capabilityEndpointResolver) GetAgentEndpoint(string) (middleware.ProtocolEndpoint, error) {
	return r.endpoint, nil
}

// TestSandboxLaunchRefusalIsTyped keeps the non-overlap guard and checks that
// the launch failure is a provider preflight diagnostic, not an untyped error.
func TestSandboxLaunchRefusalIsTyped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake engine is a POSIX shell script")
	}
	home := t.TempDir()
	state := filepath.Join(home, "sandbox-state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	engine := filepath.Join(t.TempDir(), "fake-engine")
	script := `#!/bin/sh
case "$1" in
  info) printf '{"OSType":"linux"}' ;;
  image) printf '{"Id":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","Os":"linux"}' ;;
  context) printf 'unix:///var/run/docker.sock' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(engine, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	endpoint := middleware.ProtocolEndpoint{
		Kind: middleware.ProtocolKindACP, Transport: "stdio", Command: "agent",
		Sandbox: &middleware.SandboxPolicy{Container: &middleware.ContainerSandbox{
			Engine: engine, Image: "cached:linux", WorkspaceAccess: "read-only", Network: "none",
			StateDir: state, User: "1000:1000", MemoryBytes: 64 << 20, CPUs: 1, Pids: 32,
		}},
	}
	_, err := (&acpConversationFactory{}).NewClient(context.Background(), endpoint, middleware.ConversationFactoryDeps{Cwd: home, AgentID: "agent"})
	if err == nil {
		t.Fatal("overlapping sandbox state and workspace must refuse")
	}
	failure, ok := providerfailure.As(err)
	if !ok || failure.Code != providerfailure.PreflightFailed || failure.Phase != "launch" {
		t.Fatalf("launch refusal must be typed, got %v", err)
	}
	if !strings.Contains(failure.Diagnostics["provider_error"], "sandbox state and workspace must be separate directories") {
		t.Fatalf("launch diagnostic lost: %+v", failure.Diagnostics)
	}
}
