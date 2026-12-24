package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

var mockTitleState = struct {
	sync.Mutex
	title string
}{title: "mock session"}

func currentMockTitle() string {
	mockTitleState.Lock()
	defer mockTitleState.Unlock()
	return mockTitleState.title
}

func handleMockSessionOptions(req jsonRPCRequest) jsonRPCResponse {
	return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: json.RawMessage(`{
		"modes": {"currentModeId": "code", "availableModes": [{"id": "code", "name": "Code"}]},
		"configOptions": [
			{"id": "model", "name": "Model", "type": "select", "currentValue": "mock-model",
			 "options": [{"value": "mock-model", "name": "Mock Model"}]}
		]
	}`)}
}

func handleMockSetSessionTitle(req jsonRPCRequest) jsonRPCResponse {
	resp := jsonRPCResponse{JSONRPC: "2.0", ID: req.ID}
	var params struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		resp.Error = &jsonRPCError{Code: -32602, Message: "invalid session/set_title params"}
		return resp
	}
	title := strings.TrimSpace(params.Title)
	if title == "" {
		resp.Error = &jsonRPCError{Code: -32602, Message: "session title must not be empty"}
		return resp
	}
	mockTitleState.Lock()
	mockTitleState.title = title
	mockTitleState.Unlock()
	encoded, err := json.Marshal(map[string]interface{}{"title": title})
	if err != nil {
		resp.Error = &jsonRPCError{Code: -32603, Message: fmt.Sprintf("encode title: %v", err)}
		return resp
	}
	resp.Result = encoded
	return resp
}

func mockSessionListResult() json.RawMessage {
	encoded, err := json.Marshal(map[string]interface{}{
		"sessions": []map[string]interface{}{{
			"sessionId": "mock-session-id",
			"title":     currentMockTitle(),
		}},
	})
	if err != nil {
		return json.RawMessage(`{"sessions": []}`)
	}
	return encoded
}
