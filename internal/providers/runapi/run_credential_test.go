package runapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/middleware"
)

type credentialTestResolver struct {
	endpoint middleware.ProtocolEndpoint
}

func (r credentialTestResolver) GetAgentEndpoint(string) (middleware.ProtocolEndpoint, error) {
	return r.endpoint, nil
}

func postRun(t *testing.T, server *Server, body map[string]interface{}) *httptest.ResponseRecorder {
	t.Helper()
	payload, _ := json.Marshal(body)
	mux := http.NewServeMux()
	server.RegisterRoutes(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(payload)))
	return w
}

// TestRunCredentialRefOnDurableSessionIsAccepted is issue #39's gate: a
// run-bound reference is bound to one run and its one-shot process on every
// session policy. The durable policy is the opt-in lifecycle that resumes the
// caller's persisted session while still tearing the process down and
// retiring the reference after the run.
func TestRunCredentialRefOnDurableSessionIsAccepted(t *testing.T) {
	router := &runTestRouter{}
	server := NewServer(router).WithTraceStorage(memstore.New()).WithEndpointResolver(credentialTestResolver{
		endpoint: middleware.ProtocolEndpoint{Kind: "acp", Transport: "stdio"},
	})
	w := postRun(t, server, map[string]interface{}{
		"channel_id":     "cred-channel",
		"agent_id":       "opencode",
		"input":          "run",
		"workspace_path": t.TempDir(),
		"credential_ref": map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": "/run/owner/7f3a.key"},
		"session_policy": "keep_existing",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("a durable run with a run-bound reference must be accepted, got %d: %s", w.Code, w.Body.String())
	}
}

func TestRunCredentialRefRejectsBadShapes(t *testing.T) {
	for _, tc := range []struct {
		name string
		ref  map[string]string
	}{
		{"empty env", map[string]string{"env": "", "path": "/run/owner/a.key"}},
		{"bad env name", map[string]string{"env": "WITH SPACE", "path": "/run/owner/a.key"}},
		{"relative path", map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": "owner.key"}},
		{"traversal path", map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": "/run/../owner.key"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := &runTestRouter{}
			server := NewServer(router).WithTraceStorage(memstore.New())
			w := postRun(t, server, map[string]interface{}{
				"channel_id":     "cred-channel",
				"agent_id":       "opencode",
				"input":          "run",
				"workspace_path": t.TempDir(),
				"credential_ref": tc.ref,
				"session_policy": "new_ephemeral_delete_after_run",
			})
			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestRunCredentialRefRequiresALocalACPStdioAgent(t *testing.T) {
	for _, tc := range []struct {
		name     string
		endpoint middleware.ProtocolEndpoint
	}{
		{"remote transport", middleware.ProtocolEndpoint{Kind: middleware.ProtocolKindACP, Transport: "http", Address: "https://peer.example"}},
		{"other protocol", middleware.ProtocolEndpoint{Kind: "a2a", Transport: "http", Address: "https://peer.example"}},
		{"sandboxed target", middleware.ProtocolEndpoint{Kind: middleware.ProtocolKindACP, Transport: "stdio", Command: "agent", Sandbox: &middleware.SandboxPolicy{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := &runTestRouter{}
			server := NewServer(router).WithTraceStorage(memstore.New()).
				WithEndpointResolver(credentialTestResolver{endpoint: tc.endpoint})
			w := postRun(t, server, map[string]interface{}{
				"channel_id":     "cred-channel",
				"agent_id":       "opencode",
				"input":          "run",
				"workspace_path": t.TempDir(),
				"credential_ref": map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": "/run/owner/7f3a.key"},
				"session_policy": "new_ephemeral_delete_after_run",
			})
			if w.Code != http.StatusConflict {
				t.Fatalf("expected 409, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

// TestRunCredentialRefBindsOneRunAndRecordsDigestOnly pins the isolation and
// the recording rule: the reference reaches the run's routing alone, and the
// trace keeps a digest - never the reference, never a value.
func TestRunCredentialRefBindsOneRunAndRecordsDigestOnly(t *testing.T) {
	router := &runTestRouter{}
	server := NewServer(router).WithTraceStorage(memstore.New()).
		WithEndpointResolver(credentialTestResolver{endpoint: middleware.ProtocolEndpoint{
			Kind: middleware.ProtocolKindACP, Transport: "stdio", Command: "agent",
		}})
	w := postRun(t, server, map[string]interface{}{
		"channel_id":     "cred-channel",
		"agent_id":       "opencode",
		"input":          "run",
		"workspace_path": t.TempDir(),
		"credential_ref": map[string]string{"env": "DEEPSEEK_API_KEY_FILE", "path": "/run/owner/7f3a.key"},
		"session_policy": "new_ephemeral_delete_after_run",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	if router.lastConversation.CredentialEnv != "DEEPSEEK_API_KEY_FILE" ||
		router.lastConversation.CredentialPath != "/run/owner/7f3a.key" {
		t.Fatalf("the reference must reach the run's routing, got %q %q",
			router.lastConversation.CredentialEnv, router.lastConversation.CredentialPath)
	}

	var resp struct {
		RunID string `json:"run_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	events, err := server.Store().LoadEvents(resp.RunID, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !hasEventKind(events, "run.credential.bound") {
		t.Fatalf("expected the binding event, got %+v", events)
	}
	for _, event := range events {
		if strings.Contains(event.ContentDigest, "7f3a.key") || strings.Contains(event.ContentDigest, "DEEPSEEK") {
			t.Fatalf("the trace must record a digest, never the reference: %+v", event)
		}
		if strings.Contains(strings.ToLower(event.Kind), "credential") && event.ContentDigest == "" {
			t.Fatalf("the binding event must carry a digest: %+v", event)
		}
	}
}
