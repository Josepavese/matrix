package agentmgr

import (
	"testing"

	"github.com/Josepavese/matrix/internal/logic/agentcfg"
	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/middleware"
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
