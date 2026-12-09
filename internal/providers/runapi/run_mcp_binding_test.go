package runapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/middleware"
)

func TestRunMCPBindingRequiresLocalACPStdioEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name     string
		endpoint middleware.ProtocolEndpoint
		status   int
	}{
		{"local acp stdio", middleware.ProtocolEndpoint{Kind: "acp", Transport: "stdio"}, http.StatusCreated},
		{"remote target", middleware.ProtocolEndpoint{Kind: "acp", Transport: "http"}, http.StatusConflict},
		{"other protocol", middleware.ProtocolEndpoint{Kind: "a2a"}, http.StatusConflict},
		{"sandboxed target", middleware.ProtocolEndpoint{Kind: "acp", Transport: "stdio", Sandbox: &middleware.SandboxPolicy{}}, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := &runTestRouter{}
			server := NewServer(router).WithTraceStorage(memstore.New()).WithEndpointResolver(credentialTestResolver{endpoint: tc.endpoint}).WithRunAuthorityDir(t.TempDir())
			w := postRun(t, server, map[string]interface{}{
				"channel_id":     "mcp-channel",
				"agent_id":       "opencode",
				"input":          "run",
				"workspace_path": t.TempDir(),
				"mcp_binding":    "fixture-tools",
			})
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body.String())
			}
		})
	}
}

func TestRunMCPBindingNameIsNormalized(t *testing.T) {
	router := &runTestRouter{}
	server := NewServer(router).WithTraceStorage(memstore.New())
	w := postRun(t, server, map[string]interface{}{
		"channel_id":     "mcp-channel",
		"agent_id":       "opencode",
		"input":          "run",
		"workspace_path": t.TempDir(),
		"mcp_binding":    "Fixture Tools!",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("a non-name selection must be refused at the request, got %d: %s", w.Code, w.Body.String())
	}
}

func TestBindRunAuthorityRefusesOverlapAndWithdraws(t *testing.T) {
	server := &Server{runAuthorityDir: t.TempDir(), runAuthorityOwners: map[string]string{}}
	req := runRequest{MCPBinding: "fixture-tools", WorkspacePath: t.TempDir()}

	bound, err := server.bindRunAuthority(req, "opencode", "run-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.bindRunAuthority(req, "opencode", "run-b"); err == nil || !strings.Contains(err.Error(), "run-a") {
		t.Fatalf("an overlapping run must be refused with the owner named, got %v", err)
	}
	// The owner rebinds its own binding without conflict.
	if _, err := server.bindRunAuthority(req, "opencode", "run-a"); err != nil {
		t.Fatalf("rebinding the same run must succeed: %v", err)
	}
	server.withdrawRunAuthority(bound)
	// The end state is absence: the next run can bind and a stale read finds
	// no authority.
	if _, err := server.bindRunAuthority(req, "opencode", "run-b"); err != nil {
		t.Fatalf("a withdrawn binding must serve the next run: %v", err)
	}
	if _, err := server.bindRunAuthority(runRequest{MCPBinding: "fixture-tools", WorkspacePath: req.WorkspacePath}, "opencode", "run-c"); err == nil {
		t.Fatal("the binding is held again and must refuse the third run")
	}
}

func TestBindRunAuthorityFailsClosedWithoutDirectory(t *testing.T) {
	server := &Server{runAuthorityOwners: map[string]string{}}
	if _, err := server.bindRunAuthority(runRequest{MCPBinding: "fixture-tools", WorkspacePath: t.TempDir()}, "opencode", "run-a"); err == nil {
		t.Fatal("no runtime directory must fail closed")
	}
}
