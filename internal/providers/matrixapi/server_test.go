package matrixapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/logic/orchestration"
	"github.com/Josepavese/matrix/internal/logic/providerfailure"
	"github.com/Josepavese/matrix/internal/logic/workspace"
	"github.com/Josepavese/matrix/internal/middleware"
)

func newJSONRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

type mockSessionRouter struct {
	lastChannelID        string
	lastInput            string
	lastAgentID          string
	lastWorkspaceID      string
	lastWorkspacePath    string
	lastAction           string
	lastTarget           string
	lastEphemeral        bool
	lastCleanupPolicy    string
	lastAdditionalDirs   []string
	lastForceForgetLocal bool
	lastMakeActive       *bool
	lastRestoreParent    bool
	lastAsync            bool
	lastSessionInput     string
	lastIntentAgentID    string
	lastIntentNote       string
	response             string
	err                  error
	authResponse         string
	authErr              error
	typedResult          middleware.SessionActionResult
	workspaceTypedResult middleware.WorkspaceActionResult
	workspaceReadResult  middleware.WorkspaceReadResult
	intentTypedResult    middleware.IntentActionResult
	waitForContextDone   bool
}

func (m *mockSessionRouter) Route(ctx context.Context, channelID, agentID, input string, _ middleware.ThoughtNotifier) (string, error) {
	m.lastChannelID = channelID
	m.lastAgentID = agentID
	m.lastInput = input
	if m.waitForContextDone {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return m.response, m.err
}

func (m *mockSessionRouter) RouteConversation(ctx context.Context, req middleware.ConversationRequest) (string, error) {
	m.lastChannelID = req.ChannelID
	m.lastAgentID = req.AgentID
	m.lastInput = req.Input
	m.lastWorkspaceID = req.WorkspaceID
	m.lastWorkspacePath = req.WorkspacePath
	if m.waitForContextDone {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return m.response, m.err
}

func (m *mockSessionRouter) HandleSessionAction(_ context.Context, channelID, action, target string) (string, error) {
	m.lastChannelID = channelID
	m.lastAction = action
	m.lastTarget = target
	return m.response, m.err
}

func (m *mockSessionRouter) HandleSessionActionTyped(_ context.Context, req middleware.SessionActionRequest) (middleware.SessionActionResult, error) {
	m.lastChannelID = req.ChannelID
	m.lastAction = req.Action
	m.lastTarget = req.Target
	m.lastWorkspaceID = req.WorkspaceID
	if req.WorkspacePath != "" {
		m.lastWorkspacePath = req.WorkspacePath
	}
	m.lastEphemeral = req.Ephemeral
	m.lastCleanupPolicy = req.CleanupPolicy
	m.lastAdditionalDirs = append([]string(nil), req.AdditionalDirectories...)
	m.lastForceForgetLocal = req.ForceForgetLocal
	m.lastMakeActive = req.MakeActive
	m.lastRestoreParent = req.RestoreParent
	m.lastAsync = req.Async
	m.lastSessionInput = req.Input
	if m.typedResult.Action == "" {
		m.typedResult = middleware.SessionActionResult{Action: req.Action, Message: m.response}
	}
	return m.typedResult, m.err
}

func (m *mockSessionRouter) HandleAuthCallback(channelID, _, _ string) (string, error) {
	m.lastChannelID = channelID
	return m.authResponse, m.authErr
}

func (m *mockSessionRouter) HandleWorkspaceAction(_ context.Context, channelID, action, target string) (string, error) {
	m.lastChannelID = channelID
	m.lastAction = action
	m.lastTarget = target
	return m.response, m.err
}

func (m *mockSessionRouter) HandleWorkspaceActionTyped(_ context.Context, req middleware.WorkspaceActionRequest) (middleware.WorkspaceActionResult, error) {
	m.lastChannelID = req.ChannelID
	m.lastAction = req.Action
	m.lastTarget = req.Target
	if m.workspaceTypedResult.Action == "" {
		m.workspaceTypedResult = middleware.WorkspaceActionResult{Action: req.Action, Message: m.response}
	}
	return m.workspaceTypedResult, m.err
}

func (m *mockSessionRouter) HandleWorkspaceRead(_ context.Context, channelID, action, workspaceID string, _ int) (string, error) {
	m.lastChannelID = channelID
	m.lastAction = action
	m.lastWorkspaceID = workspaceID
	return m.response, m.err
}

func (m *mockSessionRouter) HandleWorkspaceReadTyped(_ context.Context, req middleware.WorkspaceReadRequest) (middleware.WorkspaceReadResult, error) {
	m.lastChannelID = req.ChannelID
	m.lastAction = req.Action
	m.lastWorkspaceID = req.WorkspaceID
	if m.workspaceReadResult.Action == "" {
		m.workspaceReadResult = middleware.WorkspaceReadResult{Action: req.Action, Message: m.response}
	}
	return m.workspaceReadResult, m.err
}

func (m *mockSessionRouter) HandleIntent(_ context.Context, channelID, intent, target string) (string, error) {
	m.lastChannelID = channelID
	m.lastAction = intent
	m.lastTarget = target
	return m.response, m.err
}

func (m *mockSessionRouter) HandleIntentTyped(_ context.Context, req middleware.IntentActionRequest) (middleware.IntentActionResult, error) {
	m.lastChannelID = req.ChannelID
	m.lastAction = req.Intent
	m.lastTarget = req.Target
	m.lastWorkspaceID = req.WorkspaceID
	m.lastIntentAgentID = req.AgentID
	m.lastIntentNote = req.Note
	if m.intentTypedResult.Intent == "" {
		m.intentTypedResult = middleware.IntentActionResult{Intent: req.Intent, Message: m.response}
	}
	return m.intentTypedResult, m.err
}

func setupServer(router *mockSessionRouter, apiKey string, defaultAgent string) (*Server, *http.ServeMux) {
	s := NewServer(router)
	if apiKey != "" {
		s.WithAPIKey(apiKey)
	}
	if defaultAgent != "" {
		s.WithDefaultAgent(defaultAgent)
	}
	mux := http.NewServeMux()
	s.RegisterRoutes(mux)
	return s, mux
}

func TestHandleRuns_MethodNotAllowed(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "", "")
	req := newJSONRequest(http.MethodDelete, RunPathV1, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", w.Code)
	}
}

func TestHandleRuns_InvalidJSON(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "", "")
	req := newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader([]byte("not json")))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleRuns_MissingFields(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "", "")
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1"})
	req := newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for missing input, got %d", w.Code)
	}
}

func TestHandleRuns_Unauthorized(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "secret-key", "")

	// No API key
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "input": "hi"})
	req := newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}

	// Wrong API key
	req = newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body))
	req.Header.Set("X-Matrix-Key", "wrong")
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 for wrong key, got %d", w.Code)
	}
}

func TestHandleRuns_Success(t *testing.T) {
	router := &mockSessionRouter{response: "Hello from agent"}
	// A real client can only name a workspace the vault already knows: the id
	// comes from `matrix workspace add`, which records the root the run resolves
	// to. The fixture registers it for the same reason production requires it.
	workspaceRoot := t.TempDir()
	storage := memstore.New()
	if err := workspace.SaveMeta(storage, workspace.Meta{ID: "billing-api", RootPath: workspaceRoot}); err != nil {
		t.Fatalf("register workspace billing-api: %v", err)
	}
	s, mux := setupServer(router, "secret-key", "")
	s.WithTraceStorage(storage)

	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "input": "hello", "agent_id": "gemini", "workspace_id": "billing-api", "workspace_path": workspaceRoot})
	req := newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body))
	req.Header.Set("X-Matrix-Key", "secret-key")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastChannelID != "ch1" {
		t.Errorf("expected channelID ch1, got %s", router.lastChannelID)
	}
	if router.lastAgentID != "gemini" {
		t.Errorf("expected agentID gemini, got %s", router.lastAgentID)
	}
	if router.lastWorkspaceID != "billing-api" {
		t.Errorf("expected workspaceID billing-api, got %s", router.lastWorkspaceID)
	}
	if router.lastWorkspacePath != workspaceRoot {
		t.Errorf("expected workspacePath %s, got %s", workspaceRoot, router.lastWorkspacePath)
	}

	var resp map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp["output"] != "Hello from agent" {
		t.Errorf("unexpected output: %s", resp["output"])
	}
	if resp["run_id"] == "" {
		t.Fatal("expected run_id in response")
	}
	if resp["trace_url"] == "" || resp["events_url"] == "" || resp["actions_url"] == "" {
		t.Fatalf("expected run observation urls, got %#v", resp)
	}
}

func TestHandleRuns_SetupRequiredIsStructuredConflict(t *testing.T) {
	router := &mockSessionRouter{err: errors.Join(middleware.ErrSetupRequired, errors.New("system.configured is false"))}
	_, mux := setupServer(router, "", "")

	body, _ := json.Marshal(map[string]string{"channel_id": "noema", "input": "hello", "agent_id": "opencode"})
	req := newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 setup required, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp["code"] != "SETUP_REQUIRED" {
		t.Fatalf("expected SETUP_REQUIRED, got %#v", resp)
	}
	if resp["run_id"] == "" {
		t.Fatal("expected run_id for failed trace")
	}
}

func TestHandleRunTraceAndEvents(t *testing.T) {
	router := &mockSessionRouter{response: "Hello from agent"}
	_, mux := setupServer(router, "", "")

	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "input": "hello", "agent_id": "gemini"})
	req := newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var created map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("response parse error: %v", err)
	}

	req = newJSONRequest(http.MethodGet, created["trace_url"], nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 trace, got %d: %s", w.Code, w.Body.String())
	}
	var trace struct {
		Schema string `json:"schema"`
		Run    struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"run"`
		Events []map[string]interface{} `json:"events"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &trace); err != nil {
		t.Fatalf("trace parse error: %v", err)
	}
	if trace.Schema != "matrix.agent_communication_run_trace.v0" {
		t.Fatalf("unexpected schema: %s", trace.Schema)
	}
	if trace.Run.ID != created["run_id"] || trace.Run.Status != "completed" {
		t.Fatalf("unexpected trace run: %#v", trace.Run)
	}
	if len(trace.Events) < 4 {
		t.Fatalf("expected run events, got %d", len(trace.Events))
	}

	req = newJSONRequest(http.MethodGet, created["events_url"], nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 events, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleRunTraceInlineFrontendProjection(t *testing.T) {
	router := &mockSessionRouter{response: "hello from opencode"}
	_, mux := setupServer(router, "", "")

	body, _ := json.Marshal(map[string]interface{}{
		"channel_id": "noema-realtest-opencode",
		"input":      "ping",
		"agent_id":   "opencode",
		"trace_policy": map[string]interface{}{
			"content_mode":          "inline",
			"redaction_profile":     "frontend",
			"include_protocol_meta": false,
		},
	})
	req := newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var created map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("response parse error: %v", err)
	}

	req = newJSONRequest(http.MethodGet, created["trace_url"], nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 trace, got %d: %s", w.Code, w.Body.String())
	}
	var trace struct {
		Events []struct {
			Kind         string         `json:"kind"`
			Message      string         `json:"message"`
			ProtocolMeta map[string]any `json:"protocol_meta"`
		} `json:"events"`
		Outcome struct {
			Summary    string `json:"summary"`
			SummaryRef string `json:"summary_ref"`
		} `json:"outcome"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &trace); err != nil {
		t.Fatalf("trace parse error: %v", err)
	}
	if trace.Outcome.Summary != "hello from opencode" {
		t.Fatalf("expected inline outcome summary, got %#v", trace.Outcome)
	}
	if trace.Outcome.SummaryRef == "" {
		t.Fatal("expected summary ref to remain available for audit")
	}
	for _, event := range trace.Events {
		if event.Kind != "agent.message.final" {
			continue
		}
		if event.Message != "hello from opencode" {
			t.Fatalf("expected inline final message, got %q", event.Message)
		}
		if event.ProtocolMeta != nil {
			t.Fatalf("expected protocol meta excluded, got %#v", event.ProtocolMeta)
		}
		return
	}
	t.Fatal("expected agent.message.final event")
}

func TestHandleRunActionsCancel(t *testing.T) {
	router := &mockSessionRouter{response: "ok"}
	_, mux := setupServer(router, "", "")

	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "input": "hello", "execution_mode": "async"})
	req := newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", w.Code, w.Body.String())
	}
	var created map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("response parse error: %v", err)
	}

	actionBody, _ := json.Marshal(map[string]string{"action": "cancel", "reason": "consumer_policy"})
	req = newJSONRequest(http.MethodPost, created["actions_url"], bytes.NewReader(actionBody))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202 cancel, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleRunsNoDefaultHardTimeout(t *testing.T) {
	router := &mockSessionRouter{response: "slow-ok"}
	_, mux := setupServer(router, "", "")

	body, _ := json.Marshal(map[string]interface{}{"channel_id": "ch1", "input": "hello"})
	req := newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201 without emergency timeout, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleRunsEmergencyKillTimeoutIsExplicit(t *testing.T) {
	router := &mockSessionRouter{waitForContextDone: true}
	_, mux := setupServer(router, "", "")

	body, _ := json.Marshal(map[string]interface{}{
		"channel_id":             "ch1",
		"input":                  "hello",
		"emergency_kill_seconds": 1,
	})
	req := newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("expected 504 emergency timeout, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleEventSinks(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "", "")
	body, _ := json.Marshal(map[string]interface{}{"url": "https://example.invalid/matrix-events", "event_kinds": []string{"run.completed"}})
	req := newJSONRequest(http.MethodPost, EventSinksPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp["id"] == "" {
		t.Fatalf("expected sink id, got %#v", resp)
	}
}

func TestHandleEventSinksRejectsLocalTargets(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "", "")

	for _, rawURL := range []string{"http://127.0.0.1/events", "http://localhost/events", "http://agent.localhost/events", "http://10.0.0.1/events"} {
		t.Run(rawURL, func(t *testing.T) {
			body, _ := json.Marshal(map[string]interface{}{"url": rawURL, "event_kinds": []string{"run.completed"}})
			req := newJSONRequest(http.MethodPost, EventSinksPathV1, bytes.NewReader(body))
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for local sink target, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestHandleRuns_DefaultAgent(t *testing.T) {
	router := &mockSessionRouter{response: "ok"}
	_, mux := setupServer(router, "", "gemini")

	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "input": "test"})
	req := newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if router.lastAgentID != "gemini" {
		t.Errorf("expected default agent 'gemini', got %s", router.lastAgentID)
	}
}

func TestHandleOpenRouterCallback_MissingParams(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "", "")

	req := newJSONRequest(http.MethodGet, OpenRouterCallbackV1, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleOpenRouterCallback_MethodNotAllowed(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "", "")
	req := newJSONRequest(http.MethodPost, OpenRouterCallbackV1+"?code=x&state=y", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", w.Code)
	}
}

func TestHandleOpenRouterCallback_Success(t *testing.T) {
	router := &mockSessionRouter{authResponse: "Auth OK"}
	_, mux := setupServer(router, "", "")

	req := newJSONRequest(http.MethodGet, OpenRouterCallbackV1+"?code=abc123&state=ch1", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if !bytes.Contains(w.Body.Bytes(), []byte("Auth OK")) {
		t.Errorf("response should contain auth result: %s", w.Body.String())
	}
}

func TestHandleSessionActions_MethodNotAllowed(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "", "")
	req := newJSONRequest(http.MethodGet, SessionActionPathV1, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", w.Code)
	}
}

func TestHandleSessionActions_InvalidJSON(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "", "")
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader([]byte("not json")))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleSessionActions_MissingFields(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "", "")
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1"})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleSessionActions_ForwardsWorkspaceID(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{Action: "status"}}
	_, mux := setupServer(router, "", "")
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "action": "status", "workspace_id": "billing-api"})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", w.Code)
	}
	if router.lastWorkspaceID != "billing-api" {
		t.Fatalf("expected workspace id to be forwarded, got %q", router.lastWorkspaceID)
	}
}

func TestHandleSessionActions_RejectsRelativeAdditionalDirectories(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{Action: "new"}}
	_, mux := setupServer(router, "", "")
	body, _ := json.Marshal(map[string]interface{}{
		"channel_id":             "ch1",
		"action":                 "new",
		"target":                 "claude",
		"additional_directories": []string{"relative-lib"},
	})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "" {
		t.Fatalf("router should not be called for invalid additional_directories")
	}
}

func TestHandleWorkspaceActions_Success(t *testing.T) {
	router := &mockSessionRouter{workspaceTypedResult: middleware.WorkspaceActionResult{
		Action:  "list",
		Message: "Configured workspaces",
		Workspaces: []middleware.WorkspaceEntry{
			{ID: "billing-api", RootPath: "/tmp/billing-api", Active: true},
		},
	}}
	_, mux := setupServer(router, "", "")
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "action": "list"})
	req := newJSONRequest(http.MethodPost, WorkspaceActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "list" {
		t.Fatalf("expected workspace action list, got %q", router.lastAction)
	}
	var resp middleware.WorkspaceActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if len(resp.Workspaces) != 1 || resp.Workspaces[0].ID != "billing-api" {
		t.Fatalf("unexpected workspace response: %+v", resp)
	}
}

func TestHandleIntents_Success(t *testing.T) {
	router := &mockSessionRouter{intentTypedResult: middleware.IntentActionResult{
		Intent:    "review",
		Message:   "Review mode enabled",
		Workspace: &middleware.WorkspaceEntry{ID: "billing-api", Active: true},
		Session:   &middleware.SessionEntry{LogicalSessionID: "sess-1", AgentID: "claude", WorkspaceID: "billing-api", Active: true},
	}}
	_, mux := setupServer(router, "", "")
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "intent": "review", "target": "billing-api"})
	req := newJSONRequest(http.MethodPost, IntentActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "review" || router.lastTarget != "billing-api" {
		t.Fatalf("unexpected routed intent: action=%q target=%q", router.lastAction, router.lastTarget)
	}
}

func TestHandleIntents_HandoffPayload(t *testing.T) {
	router := &mockSessionRouter{intentTypedResult: middleware.IntentActionResult{
		Intent:  "handoff",
		Message: "Handed off workspace billing-api to claude",
	}}
	_, mux := setupServer(router, "", "")
	body, _ := json.Marshal(map[string]string{
		"channel_id":   "ch1",
		"intent":       "handoff",
		"workspace_id": "billing-api",
		"agent_id":     "claude",
		"note":         "Please review the current patch.",
	})
	req := newJSONRequest(http.MethodPost, IntentActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "handoff" || router.lastWorkspaceID != "billing-api" || router.lastIntentAgentID != "claude" {
		t.Fatalf("unexpected handoff routing: action=%q workspace=%q agent=%q", router.lastAction, router.lastWorkspaceID, router.lastIntentAgentID)
	}
	if router.lastIntentNote != "Please review the current patch." {
		t.Fatalf("unexpected handoff note: %q", router.lastIntentNote)
	}
}

func TestHandleWorkspaceState_Success(t *testing.T) {
	router := &mockSessionRouter{workspaceReadResult: middleware.WorkspaceReadResult{
		Action: "state",
		State: &middleware.WorkspaceStateEntry{
			WorkspaceID:            "billing-api",
			ActiveLogicalSessionID: "sess-1",
			ActiveAgentID:          "claude",
			ActiveMode:             "review",
		},
	}}
	_, mux := setupServer(router, "", "")
	req := newJSONRequest(http.MethodGet, WorkspaceStatePathV1+"?workspace_id=billing-api", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "state" || router.lastWorkspaceID != "billing-api" {
		t.Fatalf("unexpected workspace state routing: action=%q workspace=%q", router.lastAction, router.lastWorkspaceID)
	}
}

func TestHandleWorkspaceTimeline_Success(t *testing.T) {
	router := &mockSessionRouter{workspaceReadResult: middleware.WorkspaceReadResult{
		Action: "timeline",
		Timeline: []middleware.WorkspaceTimelineEvent{
			{Type: "handoff.created", WorkspaceID: "billing-api"},
		},
	}}
	_, mux := setupServer(router, "", "")
	req := newJSONRequest(http.MethodGet, WorkspaceTimelinePathV1+"?channel_id=telegram.user123", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "timeline" || router.lastChannelID != "telegram.user123" {
		t.Fatalf("unexpected workspace timeline routing: action=%q channel=%q", router.lastAction, router.lastChannelID)
	}
}

func TestHandleWorkspaceDecisions_Success(t *testing.T) {
	router := &mockSessionRouter{workspaceReadResult: middleware.WorkspaceReadResult{
		Action:    "decisions",
		Decisions: []middleware.WorkspaceDecisionTrace{{Kind: "resume-workspace-session", Explanation: "Resumed an existing workspace session."}},
	}}
	_, mux := setupServer(router, "", "")
	req := newJSONRequest(http.MethodGet, WorkspaceDecisionsPathV1+"?workspace_id=billing-api&limit=5", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "decisions" || router.lastWorkspaceID != "billing-api" {
		t.Fatalf("unexpected workspace decisions routing: action=%q workspace=%q", router.lastAction, router.lastWorkspaceID)
	}
}

func TestHandleWorkspaceMemory_Success(t *testing.T) {
	router := &mockSessionRouter{workspaceReadResult: middleware.WorkspaceReadResult{
		Action: "memory",
		Memory: []middleware.WorkspaceMemoryTurn{{Role: "user", WorkspaceID: "billing-api"}},
	}}
	_, mux := setupServer(router, "", "")
	req := newJSONRequest(http.MethodGet, WorkspaceMemoryPathV1+"?workspace_id=billing-api&limit=5", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "memory" || router.lastWorkspaceID != "billing-api" {
		t.Fatalf("unexpected workspace memory routing: action=%q workspace=%q", router.lastAction, router.lastWorkspaceID)
	}
}

func TestHandleWorkspaceSnapshots_Success(t *testing.T) {
	router := &mockSessionRouter{workspaceReadResult: middleware.WorkspaceReadResult{
		Action:    "snapshots",
		Snapshots: []middleware.WorkspaceSnapshotEntry{{WorkspaceID: "billing-api", Title: "snapshot"}},
	}}
	_, mux := setupServer(router, "", "")
	req := newJSONRequest(http.MethodGet, WorkspaceSnapshotsPathV1+"?channel_id=telegram.user123", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "snapshots" || router.lastChannelID != "telegram.user123" {
		t.Fatalf("unexpected workspace snapshots routing: action=%q channel=%q", router.lastAction, router.lastChannelID)
	}
}

func TestHandleModes_Success(t *testing.T) {
	router := &mockSessionRouter{intentTypedResult: middleware.IntentActionResult{
		Intent:  "explain",
		Message: "Explain mode enabled",
	}}
	_, mux := setupServer(router, "", "")
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "mode": "explain", "target": "billing-api"})
	req := newJSONRequest(http.MethodPost, ModeActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "explain" || router.lastTarget != "billing-api" {
		t.Fatalf("unexpected routed mode action: action=%q target=%q", router.lastAction, router.lastTarget)
	}
}

func TestHandleOrchestrationCapabilities_Success(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "", "")
	req := newJSONRequest(http.MethodGet, OrchestrationProfileV1, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var profile orchestration.Profile
	if err := json.Unmarshal(w.Body.Bytes(), &profile); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if profile.Category != "local-first Agent Communication Matrix" {
		t.Fatalf("unexpected category: %q", profile.Category)
	}
	if len(profile.Capabilities) == 0 || len(profile.Surfaces) == 0 {
		t.Fatalf("expected orchestration capabilities and surfaces, got %+v", profile)
	}
	foundRuns := false
	for _, surface := range profile.Surfaces {
		if surface.ID == "http:/v1/runs" {
			foundRuns = true
			break
		}
	}
	if !foundRuns {
		t.Fatalf("expected http:/v1/runs surface in orchestration profile")
	}
}

func TestHandleSessionActions_Unauthorized(t *testing.T) {
	_, mux := setupServer(&mockSessionRouter{}, "secret-key", "")
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "action": "status"})

	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without key, got %d", w.Code)
	}

	req = newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	req.Header.Set("X-Matrix-Key", "wrong")
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong key, got %d", w.Code)
	}
}

func TestHandleSessionActions_Success(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{Action: "cancel", Message: "Canceled session: abc"}}
	_, mux := setupServer(router, "secret-key", "")

	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "action": "cancel", "target": "task-1"})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	req.Header.Set("X-Matrix-Key", "secret-key")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastChannelID != "ch1" || router.lastAction != "cancel" || router.lastTarget != "task-1" {
		t.Fatalf("unexpected action routing: channel=%s action=%s target=%s", router.lastChannelID, router.lastAction, router.lastTarget)
	}
	var resp middleware.SessionActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp.Action != "cancel" || resp.Message != "Canceled session: abc" {
		t.Fatalf("unexpected typed response: %+v", resp)
	}
}

func TestHandleSessionActions_ProviderFailureUsesTyped502(t *testing.T) {
	router := &mockSessionRouter{err: &providerfailure.Failure{
		Code: providerfailure.PreflightFailed, Message: "agent provider preflight failed",
		AgentID: "acp", Phase: "launch",
		Diagnostics: map[string]string{"provider_error": "sandbox state and workspace must be separate directories"},
	}}
	_, mux := setupServer(router, "secret-key", "")
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "action": "capabilities", "agent_id": "acp"})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	req.Header.Set("X-Matrix-Key", "secret-key")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("expected typed 502, got %d: %s", w.Code, w.Body.String())
	}
	var resp middleware.SessionActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || resp.Error.Code != "provider_failure" || resp.Error.Details["failure_code"] != providerfailure.PreflightFailed ||
		!strings.Contains(resp.Error.Details["provider_error"], "separate directories") {
		t.Fatalf("typed launch diagnostic missing: %+v", resp.Error)
	}
}

func TestHandleSessionActions_ListSuccess(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{Action: "list", Sessions: []middleware.SessionEntry{{LogicalSessionID: "s1", AgentID: "gemini", Active: true}}}}
	_, mux := setupServer(router, "", "")

	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "action": "list"})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "list" {
		t.Fatalf("expected action=list, got %s", router.lastAction)
	}
	var resp middleware.SessionActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp.Action != "list" || len(resp.Sessions) != 1 {
		t.Fatalf("unexpected typed list response: %+v", resp)
	}
}

func TestHandleSessionActions_StatusSuccess(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{
		Action:          "status",
		ActiveSessionID: "s1",
		Session:         &middleware.SessionEntry{LogicalSessionID: "s1", AgentID: "gemini", Active: true},
	}}
	_, mux := setupServer(router, "", "")

	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "action": "status"})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "status" {
		t.Fatalf("expected action=status, got %s", router.lastAction)
	}
	var resp middleware.SessionActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp.Action != "status" || resp.Session == nil || resp.Session.LogicalSessionID != "s1" {
		t.Fatalf("unexpected typed status response: %+v", resp)
	}
}

func TestHandleSessionActions_NewAndNamePassThrough(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{
		Action:          "new",
		ActiveSessionID: "s2",
		Session:         &middleware.SessionEntry{LogicalSessionID: "s2", AgentID: "claude", Active: true},
	}}
	_, mux := setupServer(router, "", "")

	newBody, _ := json.Marshal(map[string]interface{}{
		"channel_id":             "ch1",
		"action":                 "new",
		"target":                 "claude",
		"workspace_path":         "/tmp/eval-ws",
		"additional_directories": []string{"/tmp/shared-lib", "/tmp/shared-lib"},
		"ephemeral":              true,
		"cleanup_policy":         "delete_remote_or_forget_local",
	})
	newReq := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(newBody))
	newW := httptest.NewRecorder()
	mux.ServeHTTP(newW, newReq)

	if newW.Code != http.StatusCreated {
		t.Fatalf("expected 201 for new, got %d: %s", newW.Code, newW.Body.String())
	}
	if router.lastAction != "new" || router.lastTarget != "claude" {
		t.Fatalf("unexpected new routing: action=%s target=%s", router.lastAction, router.lastTarget)
	}
	if router.lastWorkspacePath != "/tmp/eval-ws" || !router.lastEphemeral || router.lastCleanupPolicy != "delete_remote_or_forget_local" {
		t.Fatalf("expected ephemeral workspace path to pass through, path=%q ephemeral=%t cleanup=%q", router.lastWorkspacePath, router.lastEphemeral, router.lastCleanupPolicy)
	}
	if len(router.lastAdditionalDirs) != 1 || router.lastAdditionalDirs[0] != "/tmp/shared-lib" {
		t.Fatalf("expected normalized additional directories, got %#v", router.lastAdditionalDirs)
	}

	router.typedResult = middleware.SessionActionResult{
		Action:          "name",
		Message:         "Session alias set: bugfix",
		ActiveSessionID: "s2",
		Session:         &middleware.SessionEntry{LogicalSessionID: "s2", AgentID: "claude", Alias: "bugfix", Active: true},
	}
	nameBody, _ := json.Marshal(map[string]string{"channel_id": "ch1", "action": "name", "target": "bugfix"})
	nameReq := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(nameBody))
	nameW := httptest.NewRecorder()
	mux.ServeHTTP(nameW, nameReq)

	if nameW.Code != http.StatusCreated {
		t.Fatalf("expected 201 for name, got %d: %s", nameW.Code, nameW.Body.String())
	}
	if router.lastAction != "name" || router.lastTarget != "bugfix" {
		t.Fatalf("unexpected name routing: action=%s target=%s", router.lastAction, router.lastTarget)
	}
	var resp middleware.SessionActionResult
	if err := json.Unmarshal(nameW.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp.Action != "name" || resp.Session == nil || resp.Session.Alias != "bugfix" {
		t.Fatalf("unexpected typed name response: %+v", resp)
	}
}

func TestHandleSessionActions_CleanupPassesForceForget(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{
		Action: "cleanup",
		Cleanup: &middleware.SessionCleanupResult{
			LogicalSessionID: "s1",
			LocalForgotten:   true,
		},
	}}
	_, mux := setupServer(router, "", "")

	body, _ := json.Marshal(map[string]interface{}{
		"channel_id":         "ch1",
		"action":             "cleanup",
		"target":             "s1",
		"cleanup_policy":     "delete_remote_or_forget_local",
		"force_forget_local": true,
	})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastAction != "cleanup" || router.lastTarget != "s1" || !router.lastForceForgetLocal {
		t.Fatalf("unexpected cleanup routing: action=%s target=%s force=%t", router.lastAction, router.lastTarget, router.lastForceForgetLocal)
	}
	if router.lastCleanupPolicy != "delete_remote_or_forget_local" {
		t.Fatalf("expected cleanup policy passthrough, got %q", router.lastCleanupPolicy)
	}
	var resp middleware.SessionActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp.Cleanup == nil || !resp.Cleanup.LocalForgotten {
		t.Fatalf("expected cleanup proof, got %+v", resp)
	}
}

func TestHandleSessionActions_ForkPassesSafetyFlags(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{
		Action:          "fork",
		ActiveSessionID: "parent",
		Fork: &middleware.SessionForkResult{
			ParentLogicalSessionID: "parent",
			ChildLogicalSessionID:  "child",
			MakeActive:             false,
			ParentRestored:         true,
		},
	}}
	_, mux := setupServer(router, "", "")

	body, _ := json.Marshal(map[string]interface{}{
		"channel_id":     "ch1",
		"action":         "fork",
		"target":         "parent",
		"make_active":    false,
		"restore_parent": true,
		"async":          true,
		"input":          "child interpreter prompt",
		"ephemeral":      true,
		"cleanup_policy": "delete_remote_or_cancel_and_forget_local",
	})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastMakeActive == nil || *router.lastMakeActive {
		t.Fatalf("expected make_active=false passthrough, got %+v", router.lastMakeActive)
	}
	if !router.lastRestoreParent || !router.lastAsync || router.lastSessionInput != "child interpreter prompt" {
		t.Fatalf("expected fork safety fields, restore=%t async=%t input=%q", router.lastRestoreParent, router.lastAsync, router.lastSessionInput)
	}
}

func TestHandleSessionActions_TypedAgentNotFoundUses404(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{
		Action:      "capabilities",
		Unsupported: true,
		Error: &middleware.SessionActionError{
			Code:    "agent_not_found",
			Message: "agent id is not registered",
			Target:  "codex-acp",
		},
	}}
	_, mux := setupServer(router, "", "")
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "action": "capabilities", "target": "codex-acp"})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", w.Code, w.Body.String())
	}
	var resp middleware.SessionActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp.Error == nil || resp.Error.Code != "agent_not_found" || resp.Error.Target != "codex-acp" {
		t.Fatalf("unexpected typed error response: %+v", resp)
	}
}

func TestHandleSessionActions_TypedMissingRemoteSessionUses409(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{
		Action:      "fork",
		Unsupported: true,
		Error: &middleware.SessionActionError{
			Code:    "missing_remote_session_id",
			Message: "session has no remote session id to fork",
			Target:  "logical-parent",
		},
		Fork: &middleware.SessionForkResult{
			ParentLogicalSessionID: "logical-parent",
			Unsupported:            true,
			Reason:                 "router does not expose remote session materialization",
		},
	}}
	_, mux := setupServer(router, "", "")
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "action": "fork", "target": "logical-parent"})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body.String())
	}
	var resp middleware.SessionActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp.Error == nil || resp.Error.Code != "missing_remote_session_id" || resp.Fork == nil || !resp.Fork.Unsupported {
		t.Fatalf("unexpected typed missing remote response: %+v", resp)
	}
}

func TestHandleSessionActions_TypedForkChildTurnFailureUses502(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{
		Action: "fork",
		Error: &middleware.SessionActionError{
			Code:    "fork_child_turn_failed",
			Message: "fork child artifact turn failed",
			Target:  "child",
		},
		Fork: &middleware.SessionForkResult{
			ParentLogicalSessionID: "parent",
			ChildLogicalSessionID:  "child",
			Reason:                 "ACP prompt failed: client context cancelled",
		},
	}}
	_, mux := setupServer(router, "", "")
	body, _ := json.Marshal(map[string]string{"channel_id": "ch1", "action": "fork", "target": "parent"})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", w.Code, w.Body.String())
	}
	var resp middleware.SessionActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp.Error == nil || resp.Error.Code != "fork_child_turn_failed" || resp.Fork == nil {
		t.Fatalf("unexpected typed fork failure response: %+v", resp)
	}
}

func TestHandleSessionActions_TypedCleanupFailureIncludesProof(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{
		Action: "cleanup",
		Error: &middleware.SessionActionError{
			Code:    "remote_delete",
			Message: "remote_delete: provider refused cleanup",
			Target:  "parent",
		},
		Cleanup: &middleware.SessionCleanupResult{
			LogicalSessionID:      "parent",
			RemoteSessionID:       "remote-parent",
			RemoteDeleteAttempted: true,
			FailureCode:           "remote_delete",
			Error:                 "remote_delete: provider refused cleanup",
		},
	}}
	_, mux := setupServer(router, "", "")
	body, _ := json.Marshal(map[string]interface{}{
		"channel_id":     "ch1",
		"action":         "cleanup",
		"target":         "parent",
		"cleanup_policy": "delete_remote",
	})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d: %s", w.Code, w.Body.String())
	}
	var resp middleware.SessionActionResult
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response parse error: %v", err)
	}
	if resp.Error == nil || resp.Error.Code != "remote_delete" {
		t.Fatalf("expected typed cleanup error, got %+v", resp)
	}
	if resp.Cleanup == nil || resp.Cleanup.LogicalSessionID != "parent" || !resp.Cleanup.RemoteDeleteAttempted {
		t.Fatalf("expected cleanup proof, got %+v", resp.Cleanup)
	}
}

func TestHandleSessionActions_RunRelatedSessionRetainedUses409(t *testing.T) {
	router := &mockSessionRouter{typedResult: middleware.SessionActionResult{
		Action: "cleanup",
		Error: &middleware.SessionActionError{
			Code:    "run_related_session_retained",
			Message: "standalone fork child cleanup retained its parent agent client",
			Target:  "child",
		},
		Cleanup: &middleware.SessionCleanupResult{
			LogicalSessionID: "child",
			ProcessRetained:  true,
			CleanupStrength:  "failed",
			FailureCode:      "run_related_session_retained",
		},
	}}
	_, mux := setupServer(router, "", "")
	body, _ := json.Marshal(map[string]interface{}{
		"channel_id": "ch1",
		"action":     "cleanup",
		"target":     "child",
	})
	req := newJSONRequest(http.MethodPost, SessionActionPathV1, bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", w.Code, w.Body.String())
	}
}

// The local notification surface is deliberately registered apart from the TCP
// API, and both halves of it must be reachable there: a supervisor polls, and it
// acknowledges what it delivered. A route that was never registered answers 404,
// which a caller reads as "this build has no acknowledgement" instead of as the
// wiring mistake it is.
func TestRegisterLocalNotificationRoutesServesTheAcknowledgement(t *testing.T) {
	s := NewServer(&mockSessionRouter{})
	mux := http.NewServeMux()
	s.RegisterLocalNotificationRoutes(mux)

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, newJSONRequest(http.MethodPost, "/v1/run-notifications/ack", strings.NewReader("{}")))
	if w.Code == http.StatusNotFound {
		t.Fatal("the acknowledgement route is not registered on the local notification mux")
	}
	// Without an Idempotency-Key the handler refuses the claim before touching
	// any store, so a 400 here is the route answering, not a deeper failure.
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected the route to answer 400 for an unkeyed claim, got %d: %s", w.Code, w.Body.String())
	}

	unkeyed := httptest.NewRecorder()
	mux.ServeHTTP(unkeyed, newJSONRequest(http.MethodGet, "/v1/run-notifications/ack", nil))
	if unkeyed.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET on the acknowledgement route, got %d", unkeyed.Code)
	}
}
