package main

import (
	"bufio"
	"encoding/json"
	"strconv"
)

func handleRequest(req jsonRPCRequest, scanner *bufio.Scanner) (jsonRPCResponse, bool) {
	resp := jsonRPCResponse{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		resp.Result = json.RawMessage(`{"protocolVersion": 1, "agentCapabilities": {"auth": {"status": {}}, "loadSession": true, "sessionCapabilities": {"list": true, "resume": true, "close": true, "delete": true, "options": {}, "title": {}}}}`)
	case "auth/status":
		resp.Result = json.RawMessage(`{"state": "authenticated", "accounts": [{"label": "mock broker", "description": "fixture", "active": true}]}`)
	case "session/new":
		recordSessionMounts(req.Params)
		id := nextSessionID()
		recordSessionID(id)
		resp.Result = json.RawMessage(`{"sessionId": ` + strconv.Quote(id) + `}`)
	case "session/load":
		return handleSessionLoad(req), true
	case "session/set_config_option":
		return handleSetConfigOption(req, false), true
	case "session/options":
		return handleMockSessionOptions(req), true
	case "session/set_title":
		return handleMockSetSessionTitle(req), true
	case "session/prompt":
		result, ok := handlePrompt(req, scanner)
		if !ok {
			return jsonRPCResponse{}, false
		}
		resp.Result = result
	}
	return resp, true
}
