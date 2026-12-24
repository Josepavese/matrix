package session

import (
	"context"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/middleware"
)

func (m *mockRouter) SetAgentSessionTitle(_ context.Context, agentID, remoteSessionID, title string) (string, error) {
	m.titleCalls = append(m.titleCalls, agentID+"|"+remoteSessionID+"|"+title)
	if m.titleErr != nil {
		return "", m.titleErr
	}
	return strings.TrimSpace(title), nil
}

func (m *mockRouter) AgentSessionOptions(_ context.Context, _ string, _ string, req middleware.SessionOptionsRequest) (*middleware.SessionOptionsSnapshot, error) {
	m.optionsReq = append(m.optionsReq, req)
	if m.optionsErr != nil {
		return nil, m.optionsErr
	}
	if m.optionsResult != nil {
		return m.optionsResult, nil
	}
	return &middleware.SessionOptionsSnapshot{}, nil
}

func TestSessionActionTitleUpdatesRemoteTitleAndMirror(t *testing.T) {
	storage := &mockStorage{data: map[string][]byte{"system.configured": []byte("true")}}
	router := &mockRouter{}
	mgr := NewManager(storage, router, newTestWizard(storage), nil)
	sessionID, err := mgr.GetOrCreateSession("telegram-title", "codex")
	if err != nil {
		t.Fatalf("GetOrCreateSession: %v", err)
	}
	meta, found, err := mgr.loadSessionMeta(sessionID)
	if err != nil || !found {
		t.Fatalf("loadSessionMeta: found=%v err=%v", found, err)
	}
	meta.AgentSessionID = "remote-title-1"
	if err := mgr.saveSessionMeta(meta); err != nil {
		t.Fatalf("saveSessionMeta: %v", err)
	}
	result, err := mgr.HandleSessionActionTyped(context.Background(), middleware.SessionActionRequest{
		ChannelID: "telegram-title", Action: "title", Target: "  Focused work  ",
	})
	if err != nil {
		t.Fatalf("title action: %v", err)
	}
	if len(router.titleCalls) != 1 || router.titleCalls[0] != "codex|remote-title-1|Focused work" {
		t.Fatalf("title call = %#v", router.titleCalls)
	}
	if result.Session == nil || result.Session.Title != "Focused work" || result.Message == "" {
		t.Fatalf("title result = %#v", result)
	}
	updated, found, err := mgr.loadSessionMeta(sessionID)
	if err != nil || !found || updated.RemoteTitle != "Focused work" {
		t.Fatalf("mirrored title = %#v found=%v err=%v", updated.RemoteTitle, found, err)
	}
	rendered, err := mgr.handleSessionCommand(context.Background(), "telegram-title", "/session title Chat title")
	if err != nil || !strings.Contains(rendered, "Chat title") {
		t.Fatalf("chat title render = %q err=%v", rendered, err)
	}
}

func TestSessionActionOptionsReturnsProviderSnapshot(t *testing.T) {
	storage := &mockStorage{data: map[string][]byte{"system.configured": []byte("true")}}
	router := &mockRouter{
		optionsResult: &middleware.SessionOptionsSnapshot{
			ConfigOptions: []middleware.ConfigOption{{ID: "model", Name: "Model", Current: "mock-model"}},
		},
	}
	mgr := NewManager(storage, router, newTestWizard(storage), nil)
	sessionID, err := mgr.GetOrCreateSession("telegram-options", "codex")
	if err != nil {
		t.Fatalf("GetOrCreateSession: %v", err)
	}
	meta, _, _ := mgr.loadSessionMeta(sessionID)
	meta.WorkspacePath = "/workspace/options"
	meta.AgentSessionID = "remote-options-1"
	if err := mgr.saveSessionMeta(meta); err != nil {
		t.Fatalf("saveSessionMeta: %v", err)
	}
	result, err := mgr.HandleSessionActionTyped(context.Background(), middleware.SessionActionRequest{
		ChannelID: "telegram-options", Action: "options",
	})
	if err != nil {
		t.Fatalf("options action: %v", err)
	}
	if result.SessionOptions == nil || len(result.SessionOptions.ConfigOptions) != 1 ||
		!strings.Contains(result.Message, "Model: mock-model") {
		t.Fatalf("options result = %#v", result)
	}
	if len(router.optionsReq) != 1 || router.optionsReq[0].WorkspacePath != "/workspace/options" ||
		router.optionsReq[0].RemoteSessionID != "remote-options-1" {
		t.Fatalf("options request = %#v", router.optionsReq)
	}
}
