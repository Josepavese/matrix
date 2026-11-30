package agentmgr

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/agentcfg"
	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/Josepavese/matrix/internal/providers/agents"
)

type executableDiscoveryOnly struct{ middleware.Process }

func (executableDiscoveryOnly) HasExecutable(string) bool { return true }

func TestStartAllDefersACPStdioAndReplacesPreviousStartupObservation(t *testing.T) {
	storage := memstore.New()
	const id = "fixture"
	config := agentcfg.Config{Command: "fixture-command", Kind: "acp", Transport: "stdio"}
	if err := agentcfg.SaveEntry(storage, id, agentcfg.Entry{Config: config}); err != nil {
		t.Fatal(err)
	}
	if err := SaveRuntimeState(storage, RuntimeState{
		AgentID: id, Status: "initialize_failed", Error: "previous startup failed",
	}); err != nil {
		t.Fatal(err)
	}
	reg, err := NewRegistry(nil, storage)
	if err != nil {
		t.Fatal(err)
	}
	process := executableDiscoveryOnly{}
	supervisor := NewSupervisor(process, nil, storage, reg)
	if err := supervisor.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	report, err := BuildRuntimeReport(RuntimeReportRequest{
		Store: storage, Registry: reg, Process: process, AgentID: id,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "deferred_on_demand" || report.PID != 0 || len(report.Warnings) != 0 {
		t.Fatalf("unexpected startup report: %+v", report)
	}
	endpoint, err := supervisor.GetAgentEndpoint(id)
	if err != nil || endpoint.Command != config.Command || endpoint.Transport != config.Transport {
		t.Fatalf("first-use endpoint = %+v, %v", endpoint, err)
	}
}

func TestDisabledAgentRejectsRoutingBeforeAndAfterClientWarmup(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "mock-agent")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	command := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "github.com/Josepavese/matrix/cmd/mock-agent")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build mock agent: %v\n%s", err, output)
	}

	freezeRegistryTTL(t, 0)
	storage := memstore.New()
	const id = "fixture"
	registerAgent(t, storage, id, binary, false)
	registry, err := NewRegistry(nil, storage)
	if err != nil {
		t.Fatal(err)
	}
	router := agents.NewRouter(NewSupervisor(nil, nil, storage, registry))
	t.Cleanup(router.Close)
	request := middleware.RouteRequest{AgentID: id, LogicalSessionID: "test", Message: "ping", WorkspacePath: t.TempDir()}
	assertInactive := func() {
		t.Helper()
		_, _, _, _, err := router.Route(t.Context(), request)
		if err == nil || !strings.Contains(err.Error(), "inactive") {
			t.Fatalf("disabled route returned %v", err)
		}
	}
	assertInactive()

	registerAgent(t, storage, id, binary, true)
	if text, _, _, _, err := router.Route(t.Context(), request); err != nil || text != "I am a mock agent responding via stdio." {
		t.Fatalf("enabled route = %q, %v", text, err)
	}
	registerAgent(t, storage, id, binary, false)
	assertInactive()
}
