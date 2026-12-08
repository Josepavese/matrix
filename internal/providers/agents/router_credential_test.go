package agents

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/middleware"
)

type credentialResolver struct {
	endpoint middleware.ProtocolEndpoint
}

func (r credentialResolver) GetAgentEndpoint(string) (middleware.ProtocolEndpoint, error) {
	return r.endpoint, nil
}

type credentialCaptureFactory struct {
	endpoints []middleware.ProtocolEndpoint
	client    middleware.ConversationClient
}

func (f *credentialCaptureFactory) NewClient(_ context.Context, endpoint middleware.ProtocolEndpoint, _ middleware.ConversationFactoryDeps) (middleware.ConversationClient, error) {
	f.endpoints = append(f.endpoints, endpoint)
	return f.client, nil
}

type credentialStaticClient struct{ closed bool }

func (c *credentialStaticClient) ExecuteTurn(context.Context, middleware.ConversationTurn) (middleware.ConversationResult, error) {
	return middleware.ConversationResult{}, nil
}
func (c *credentialStaticClient) Close() error { c.closed = true; return nil }

func newCredentialRouter(t *testing.T, env []string, pin string) (*Router, *credentialCaptureFactory, string) {
	t.Helper()
	dir := t.TempDir()
	sealed := filepath.Join(dir, "owner.key")
	if err := os.WriteFile(sealed, []byte("synthetic-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	factory := &credentialCaptureFactory{client: &credentialStaticClient{}}
	router := NewRouter(credentialResolver{endpoint: middleware.ProtocolEndpoint{
		Kind: middleware.ProtocolKindACP, Transport: "stdio", Command: "agent", Env: env,
	}})
	router.factory[middleware.ProtocolKindACP] = factory
	policy, err := middleware.ParseCredentialEnvPolicy(pin)
	if err != nil {
		t.Fatal(err)
	}
	router.SetCredentialEnv(policy)
	t.Cleanup(func() { router.Close() })
	return router, factory, sealed
}

func TestRouterBindsRunCredentialToTheOneShotChild(t *testing.T) {
	router, factory, sealed := newCredentialRouter(t,
		[]string{"DEEPSEEK_API_KEY_FILE=/persistent/override", "PATH=/usr/bin"}, `["DEEPSEEK_API_KEY_FILE"]`)
	credential := runCredential{env: "DEEPSEEK_API_KEY_FILE", path: sealed}

	client, release, err := router.acquireRouteClient(context.Background(), "acp", clientLaunch{cwd: t.TempDir(), credential: credential})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if client == nil {
		t.Fatal("expected a client")
	}
	if len(factory.endpoints) != 1 {
		t.Fatalf("expected one launch, got %d", len(factory.endpoints))
	}
	env := factory.endpoints[0].Env
	var entries []string
	for _, entry := range env {
		if strings.HasPrefix(entry, "DEEPSEEK_API_KEY_FILE=") {
			entries = append(entries, entry)
		}
	}
	if len(entries) != 1 || entries[0] != "DEEPSEEK_API_KEY_FILE="+sealed {
		t.Fatalf("the runtime entry must be the run's reference alone, got %v", entries)
	}
	found := false
	for _, entry := range env {
		if entry == "PATH=/usr/bin" {
			found = true
		}
	}
	if !found {
		t.Fatalf("unrelated configuration must survive, got %v", env)
	}
}

func TestRouterRefusesRunCredentialOutsideThePinnedNames(t *testing.T) {
	for _, tc := range []struct {
		name string
		pin  string
		env  string
	}{
		{"no pin at all", "", "DEEPSEEK_API_KEY_FILE"},
		{"unpinned name", `["OPENAI_API_KEY_FILE"]`, "DEEPSEEK_API_KEY_FILE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router, factory, sealed := newCredentialRouter(t, nil, tc.pin)
			_, _, err := router.acquireRouteClient(context.Background(), "acp", clientLaunch{cwd: t.TempDir(),
				credential: runCredential{env: tc.env, path: sealed}})
			if err == nil {
				t.Fatal("the launch must fail closed")
			}
			if len(factory.endpoints) != 0 {
				t.Fatal("no child may start for a refused reference")
			}
		})
	}
}

func TestRouterRefusesUnsealedCredentialFile(t *testing.T) {
	router, factory, sealed := newCredentialRouter(t, nil, `["DEEPSEEK_API_KEY_FILE"]`)
	group := filepath.Join(filepath.Dir(sealed), "group.key")
	if err := os.WriteFile(group, []byte("synthetic-secret\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{group, filepath.Join(filepath.Dir(sealed), "missing.key")} {
		if _, _, err := router.acquireRouteClient(context.Background(), "acp", clientLaunch{cwd: t.TempDir(),
			credential: runCredential{env: "DEEPSEEK_API_KEY_FILE", path: path}}); err == nil {
			t.Fatalf("reference %s must be refused", path)
		}
	}
	if len(factory.endpoints) != 0 {
		t.Fatal("no child may start for a refused reference")
	}
}

// TestRouterKeepsCredentialClientsOutOfOtherRuns is the isolation the issue
// requires: a second run cannot resolve the first run's reference.
func TestRouterKeepsCredentialClientsOutOfOtherRuns(t *testing.T) {
	router, factory, sealed := newCredentialRouter(t, nil, `["DEEPSEEK_API_KEY_FILE"]`)
	workspace := t.TempDir()

	if _, _, err := router.acquireRouteClient(context.Background(), "acp", clientLaunch{cwd: workspace,
		credential: runCredential{env: "DEEPSEEK_API_KEY_FILE", path: sealed}}); err != nil {
		t.Fatal(err)
	}
	// A second run in the same workspace, without a reference, gets its own
	// child and never sees the bound one.
	client, release, err := router.acquireRouteClient(context.Background(), "acp", clientLaunch{cwd: workspace})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if len(factory.endpoints) != 2 {
		t.Fatalf("the second run must start its own child, got %d launches", len(factory.endpoints))
	}
	for _, entry := range factory.endpoints[1].Env {
		if strings.HasPrefix(entry, "DEEPSEEK_API_KEY_FILE=") {
			t.Fatalf("the unbound run must see no credential entry, got %v", entry)
		}
	}
	// The workspace-wide lookup serves ordinary runs only.
	reused, ok := router.lookupReusableClientForAgentWorkspace("acp", workspace)
	if !ok || reused != client {
		t.Fatal("the unbound run's own client is what workspace reuse must return")
	}
	// And the bound client is a distinct process for its run alone.
	if len(factory.endpoints) != 2 {
		t.Fatal("no third launch may appear")
	}
}
