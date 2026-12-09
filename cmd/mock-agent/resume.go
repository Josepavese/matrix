package main

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync"
)

// The durable-session fixture of issue #39: one process lifetime may resume
// the exact persisted session a run is authorized for, and nothing else. A
// resume the peer does not support must fail explicitly and never quietly
// become a different session.

var (
	sessionLoadMu     sync.Mutex
	lastLoadedSession string
	lastSessionID     string
	loadAttempts      int
)

// recordSessionID remembers the session one process lifetime is working with,
// whether it created it or resumed it.
func recordSessionID(id string) {
	sessionLoadMu.Lock()
	defer sessionLoadMu.Unlock()
	lastSessionID = id
}

// handleSessionLoad resumes the exact session the client names, or refuses.
func handleSessionLoad(req jsonRPCRequest) jsonRPCResponse {
	resp := jsonRPCResponse{JSONRPC: "2.0", ID: req.ID}
	sessionLoadMu.Lock()
	loadAttempts++
	sessionLoadMu.Unlock()
	var params struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.SessionID) == "" {
		resp.Error = &jsonRPCError{Code: -32602, Message: "session/load requires sessionId"}
		return resp
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("MOCK_REJECT_RESUME")), "true") {
		resp.Error = &jsonRPCError{Code: -32602, Message: "this peer does not support resuming sessions"}
		return resp
	}
	// When the fixture pins the persisted session, only that exact session
	// resumes: a stale or foreign association is refused, never silently
	// re-created under the requested name.
	if pinPath := strings.TrimSpace(os.Getenv("MOCK_EXPECTED_SESSION_FILE")); pinPath != "" {
		expected, err := os.ReadFile(pinPath)
		if err != nil || strings.TrimSpace(string(expected)) != strings.TrimSpace(params.SessionID) {
			resp.Error = &jsonRPCError{Code: -32602, Message: "no such session to resume: " + params.SessionID}
			return resp
		}
	}
	recordSessionMounts(req.Params)
	sessionLoadMu.Lock()
	lastLoadedSession = params.SessionID
	lastSessionID = params.SessionID
	sessionLoadMu.Unlock()
	resp.Result = json.RawMessage(`{"sessionId": ` + strconv.Quote(params.SessionID) + `}`)
	return resp
}

// resumeCredentialState reports what one process lifetime exposes: the process
// identity, the session it resumed, and the run credential it was given. A
// two-run fixture proves the lifetimes and exposures are distinct and that
// nothing readable is left behind.
func resumeCredentialState() string {
	sessionLoadMu.Lock()
	loaded, current, attempts := lastLoadedSession, lastSessionID, loadAttempts
	sessionLoadMu.Unlock()
	resumed := "none"
	if loaded != "" {
		resumed = loaded
	}
	return "process:" + strconv.Itoa(os.Getpid()) + " session:" + current + " resumed_session:" + resumed + " load_attempts:" + strconv.Itoa(attempts) + " " + credentialState() + " " + mountSummary() + " " + runContextState()
}
