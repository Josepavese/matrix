package runapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/logic/runconfig"
	runresponse "github.com/Josepavese/matrix/internal/providers/runapi/response"
)

// TestRunRequestRejectsCallerReferencesOutsideTheBound keeps the reference
// opaque and bounded: anything the runtime cannot bind exactly as submitted is
// refused before the run is accepted.
func TestRunRequestRejectsCallerReferencesOutsideTheBound(t *testing.T) {
	cases := []struct {
		name  string
		value string
	}{
		{"over the byte bound", strings.Repeat("x", runconfig.MaxCallerRefBytes+1)},
		{"control character", "ref\x00value"},
		{"padded value", " ref"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			router := &runTestRouter{}
			mux := http.NewServeMux()
			server := NewServer(router)
			server.RegisterRoutes(mux)
			body, _ := json.Marshal(map[string]interface{}{
				"channel_id": "caller.pm", "input": "run", "caller_ref": tc.value,
			})
			recorder := httptest.NewRecorder()
			mux.ServeHTTP(recorder, newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body)))
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
			}
			if answer := recorder.Body.String(); !strings.Contains(answer, "caller_ref") {
				t.Fatalf("refusal must name caller_ref, got %q", answer)
			}
			if router.lastConversation.ChannelID != "" {
				t.Fatal("a refused reference must not reach the router")
			}
		})
	}
}

// TestRunRoutesTheCallerReferenceWithoutExportingIt proves both halves of the
// contract: the routed turn receives the exact reference, and the run trace
// records only an identifier an auditor can correlate, never the value itself.
func TestRunRoutesTheCallerReferenceWithoutExportingIt(t *testing.T) {
	router := &runTestRouter{}
	mux := http.NewServeMux()
	server := NewServer(router).WithTraceStorage(memstore.New())
	server.RegisterRoutes(mux)

	const reference = "ext-7f3a.correlation"
	body, _ := json.Marshal(map[string]interface{}{
		"channel_id": "caller.pm", "input": "run", "caller_ref": reference,
	})
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body)))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", recorder.Code, recorder.Body.String())
	}
	if router.lastConversation.CallerRef != reference {
		t.Fatalf("routed caller reference = %q, want the submitted value", router.lastConversation.CallerRef)
	}
	var resp runresponse.Success
	if err := json.Unmarshal(recorder.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	events, err := server.Store().LoadEvents(resp.RunID, 100)
	if err != nil {
		t.Fatalf("LoadEvents: %v", err)
	}
	var accepted bool
	for _, event := range events {
		if event.Kind == "run.caller_ref.accepted" {
			accepted = true
			if event.ContentDigest != runconfig.CallerRefDigest(reference) {
				t.Fatalf("accepted evidence digest = %q", event.ContentDigest)
			}
		}
		encoded, _ := json.Marshal(event)
		if bytes.Contains(encoded, []byte(reference)) {
			t.Fatalf("the reference leaked into the trace: %s", encoded)
		}
	}
	if !accepted {
		t.Fatalf("no run.caller_ref.accepted event in %+v", events)
	}
}

// TestRunWithoutACallerReferenceRecordsNoContext keeps an ordinary run free of
// the new surface.
func TestRunWithoutACallerReferenceRecordsNoContext(t *testing.T) {
	router := &runTestRouter{}
	mux := http.NewServeMux()
	server := NewServer(router).WithTraceStorage(memstore.New())
	server.RegisterRoutes(mux)

	body, _ := json.Marshal(map[string]interface{}{"channel_id": "caller.pm", "input": "run"})
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, newJSONRequest(http.MethodPost, RunPathV1, bytes.NewReader(body)))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", recorder.Code, recorder.Body.String())
	}
	if router.lastConversation.CallerRef != "" {
		t.Fatalf("routed caller reference = %q, want none", router.lastConversation.CallerRef)
	}
	var resp runresponse.Success
	if err := json.Unmarshal(recorder.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	events, err := server.Store().LoadEvents(resp.RunID, 100)
	if err != nil {
		t.Fatalf("LoadEvents: %v", err)
	}
	for _, event := range events {
		if event.Kind == "run.caller_ref.accepted" {
			t.Fatal("a run without a reference must not claim one")
		}
	}
}
