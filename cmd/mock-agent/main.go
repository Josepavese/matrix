// Package main implements a mock ACP agent for testing.
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Method  *string         `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type promptPart struct {
	Text string `json:"text"`
}

func main() {
	// The terminal authentication method launches this same binary as the login
	// program, with --terminal-login appended to the peer's own arguments.
	if terminalLoginRequested(os.Args[1:]) {
		os.Exit(runTerminalLogin())
	}
	if socket := unixConnectRequested(os.Args[1:]); socket != "" {
		os.Exit(runUnixConnect(socket))
	}
	if pidFile := os.Getenv("MATRIX_MOCK_PID_FILE"); pidFile != "" {
		if file, err := os.OpenFile(pidFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = file.WriteString(strconv.Itoa(os.Getpid()) + "\n")
			_ = file.Close()
		}
	}
	peer := newACPV2PeerFromArgs(os.Args[1:])
	scanner := bufio.NewScanner(os.Stdin)
	for {
		line, ok := nextMessage(scanner)
		if !ok {
			break
		}
		var req jsonRPCRequest
		if err := json.Unmarshal(line, &req); err != nil || req.Method == "" {
			continue
		}
		resp, ok := dispatch(req, scanner, peer)
		if !ok {
			continue
		}
		writeJSON(resp)
	}
}

// dispatch routes one request to the generation this process was started as. A
// process without --acp-v2 is the version 1 peer every existing interop test
// drives, unchanged.
func dispatch(req jsonRPCRequest, scanner *bufio.Scanner, peer *acpV2Peer) (jsonRPCResponse, bool) {
	if peer != nil {
		return peer.handle(req)
	}
	return handleRequest(req, scanner)
}

func handleRequest(req jsonRPCRequest, scanner *bufio.Scanner) (jsonRPCResponse, bool) {
	resp := jsonRPCResponse{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		resp.Result = json.RawMessage(`{"protocolVersion": 1, "agentCapabilities": {"auth": {"status": {}}, "loadSession": true, "sessionCapabilities": {"list": true, "resume": true, "close": true, "delete": true}}}`)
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
	case "session/prompt":
		result, ok := handlePrompt(req, scanner)
		if !ok {
			return jsonRPCResponse{}, false
		}
		resp.Result = result
	}
	return resp, true
}

// nextSessionID returns the remote session this mock reports for session/new.
// The default is the fixed id every historical test asserts; a caller that sets
// MATRIX_MOCK_UNIQUE_SESSIONS gets one id per session, which is what a real peer
// returns and what overlapping runs have to be attributed against.
func nextSessionID() string {
	if os.Getenv("MATRIX_MOCK_UNIQUE_SESSIONS") == "" {
		return "mock-session-id"
	}
	sessionSeq++
	return fmt.Sprintf("mock-session-%d", sessionSeq)
}

var sessionSeq int

func handlePrompt(req jsonRPCRequest, scanner *bufio.Scanner) (json.RawMessage, bool) {
	var params struct {
		SessionID string       `json:"sessionId"`
		Prompt    []promptPart `json:"prompt"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return nil, false
	}
	promptFixture(scanner, params.SessionID, params.Prompt)
	return json.RawMessage(`{"stopReason": "end_turn"}`), true
}

// reportFixture answers the prompts that report one contract's runtime state
// as their message: the run authority, the resume credential, the credential.
func reportFixture(sessionID string, prompt []promptPart) bool {
	switch {
	case promptHasText(prompt, "__MCP_BINDING_TEST__"):
		writeMessageNotification(sessionID, runAuthorityState())
		return true
	case promptHasText(prompt, "__RESUME_CREDENTIAL_TEST__"):
		writeMessageNotification(sessionID, resumeCredentialState())
		return true
	case promptHasText(prompt, "__CREDENTIAL_TEST__"):
		writeMessageNotification(sessionID, credentialState())
		return true
	}
	return false
}

// postTerminalFixture exercises the post-terminal message contract: one
// foreground message, then a chunk after the terminal response - a separate
// message the answer must keep out, or the documented same-message tail.
func postTerminalFixture(sessionID string, prompt []promptPart) bool {
	switch {
	case promptHasText(prompt, "__POST_TERMINAL_TEST__"):
		writeMessageChunk(sessionID, "foreground", "FOREGROUND_FINAL")
		schedulePostTerminalChunk(sessionID, "separate-goal-round", "AUTONOMOUS_ROUND")
		return true
	case promptHasText(prompt, "__POST_TERMINAL_TAIL_TEST__"):
		writeMessageChunk(sessionID, "foreground", "FOREGROUND_FINAL")
		schedulePostTerminalChunk(sessionID, "foreground", "AUTONOMOUS_TAIL")
		return true
	}
	return false
}

// unixConnectRequested reports the socket path when this run is the Unix
// socket connector fixture: the peer connects to an approved host socket and
// the listener observes the worker's own peer credentials.
func unixConnectRequested(args []string) string {
	if len(args) == 2 && args[0] == "__unix_connect__" {
		return args[1]
	}
	return ""
}

// runUnixConnect connects to the approved Unix stream socket, sends one line
// and prints the answer. The output is what the listener replied.
func runUnixConnect(socket string) int {
	conn, err := net.Dial("unix", socket)
	if err != nil {
		fmt.Println("CONNECT_FAILED")
		return 1
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("WORKER_HELLO\n")); err != nil {
		fmt.Println("WRITE_FAILED")
		return 1
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	reply, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		fmt.Println("READ_FAILED")
		return 1
	}
	fmt.Print(reply)
	return 0
}

// writeMessageChunk is one agent message chunk under a named message id.
func writeMessageChunk(sessionID, messageID, text string) {
	writeSessionUpdate(sessionID, map[string]interface{}{
		"sessionUpdate": "agent_message_chunk", "messageId": messageID,
		"content": map[string]interface{}{"type": "text", "text": text},
	})
}

// schedulePostTerminalChunk emits one more message chunk shortly after the
// terminal response is written: the separate automatic round of the post-
// terminal contract. The delay keeps it inside the response drain window.
func schedulePostTerminalChunk(sessionID, messageID, text string) {
	time.AfterFunc(25*time.Millisecond, func() {
		writeMessageChunk(sessionID, messageID, text)
	})
}

// promptFixture answers the fixture prompts that exercise one contract each,
// and the ordinary mock reply for anything else.
func promptFixture(scanner *bufio.Scanner, sessionID string, prompt []promptPart) {
	switch {
	case promptHasText(prompt, "__TERMINAL_TEST__"):
		writeTerminalRequest(sessionID)
		writeTerminalNotification(scanner, sessionID)
	case promptHasText(prompt, "__CALLER_REF_TEST__"):
		writeCallerRefTerminalResult(scanner, sessionID)
	case promptHasText(prompt, "__PINNED_PERMISSION_TEST__"):
		writePermissionFlow(scanner, sessionID, os.Getenv("MATRIX_MOCK_LAUNCHER"), true)
	case promptHasText(prompt, "__UNPINNED_PERMISSION_TEST__"):
		writePermissionFlow(scanner, sessionID, "echo", false)
	case promptHasText(prompt, "__SUBAGENT_TEST__"):
		writeSubagentScenario(sessionID)
	case postTerminalFixture(sessionID, prompt):
	case reportFixture(sessionID, prompt):
	case promptHasText(prompt, "__BOUNDED_FEED_TEST__"):
		writeSessionUpdate(sessionID, map[string]interface{}{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]interface{}{"type": "text", "text": strings.Repeat("synthetic-diagnostic-", 250000)},
		})
		writeMessageNotification(sessionID, "bounded-feed-final")
	case promptHasText(prompt, "__ELICITATION_TEST__"):
		handleElicitation(scanner, sessionID)
	default:
		writeMessageNotification(sessionID, "I am a mock agent responding via stdio.")
	}
}

// handleElicitation exercises the stable ACP elicitation request as a real
// peer: it asks the client for a form-scoped decision, then reports the
// action it received so the caller can assert the full round trip.
func handleElicitation(scanner *bufio.Scanner, sessionID string) {
	result, ok := callClient(scanner, 200, "elicitation/create", map[string]interface{}{
		"sessionId": sessionID,
		"mode":      "form",
		"message":   "Which database should I use?",
		"requestedSchema": map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"db": map[string]interface{}{
					"type": "string",
					"enum": []string{"postgres", "sqlite"},
				},
			},
			"required": []string{"db"},
		},
	})
	if !ok {
		writeMessageNotification(sessionID, "elicitation: no client response")
		return
	}
	var answer struct {
		Action  string                 `json:"action"`
		Content map[string]interface{} `json:"content"`
	}
	if err := json.Unmarshal(result, &answer); err != nil {
		writeMessageNotification(sessionID, "elicitation: malformed response "+string(result))
		return
	}
	writeMessageNotification(sessionID, fmt.Sprintf("elicitation action=%s db=%v", answer.Action, answer.Content["db"]))
}

func promptHasText(prompt []promptPart, text string) bool {
	for _, part := range prompt {
		if part.Text == text {
			return true
		}
	}
	return false
}

// credentialState reports the credential reference this child received and
// proof it could read the owner's sealed file. The value itself is never
// echoed: the report carries the reference and a digest of the content.
func credentialState() string {
	name := os.Getenv("MATRIX_MOCK_CREDENTIAL_ENV")
	if name == "" {
		name = "DEEPSEEK_API_KEY_FILE"
	}
	path := os.Getenv(name)
	if strings.TrimSpace(path) == "" {
		return "credential:absent"
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return "credential:env=" + path + " file=unreadable"
	}
	sum := sha256.Sum256(content)
	return "credential:env=" + path + " digest=" + hex.EncodeToString(sum[:6])
}

// writePermissionFlow is the peer that asks before it launches: a structured
// execute permission request, then - only when the client approved it - the
// same governed terminal call the launcher test uses. The report carries the
// full permission outcome so a test can see which option was selected.
func writePermissionFlow(scanner *bufio.Scanner, sessionID, command string, runTerminal bool) {
	result, ok := callClient(scanner, 400, "session/request_permission", map[string]interface{}{
		"sessionId": sessionID,
		"title":     "Run the broker launcher",
		"toolCall": map[string]interface{}{
			"toolCallId": "tc-perm-1",
			"title":      "Run the broker launcher",
			"kind":       "execute",
			"rawInput":   map[string]interface{}{"command": command},
		},
		"options": []map[string]string{
			{"optionId": "reject-1", "name": "Reject", "kind": "reject_once"},
			{"optionId": "allow-always-1", "name": "Always", "kind": "allow_always"},
			{"optionId": "allow-once-1", "name": "Once", "kind": "allow_once"},
		},
	})
	permission := "permission:no-response"
	if ok {
		permission = "permission:" + string(result)
	}
	terminal := ""
	if runTerminal {
		terminal = " " + callerRefTerminalOutput(scanner, sessionID)
	}
	writeMessageNotification(sessionID, permission+terminal)
}

// writeCallerRefTerminalResult invokes the configured launcher with constant
// argv - no reference in the arguments, none in the prompt - and reports the
// caller reference the runtime-owned environment carried, so the test can
// compare it with the value the run submitted.
func writeCallerRefTerminalResult(scanner *bufio.Scanner, sessionID string) {
	writeMessageNotification(sessionID, callerRefTerminalOutput(scanner, sessionID))
}

func callerRefTerminalOutput(scanner *bufio.Scanner, sessionID string) string {
	launcher := os.Getenv("MATRIX_MOCK_LAUNCHER")
	if launcher == "" {
		return "caller-ref: no launcher configured"
	}
	createResult, ok := callClient(scanner, 300, "terminal/create", map[string]interface{}{
		"sessionId": sessionID,
		"command":   launcher,
		"args":      []string{},
	})
	if !ok {
		return "caller-ref: no terminal response"
	}
	var create struct {
		TerminalID string `json:"terminalId"`
	}
	if json.Unmarshal(createResult, &create) != nil || create.TerminalID == "" {
		return "caller-ref: no terminal"
	}
	_, _ = callClient(scanner, 301, "terminal/wait_for_exit", map[string]interface{}{"sessionId": sessionID, "terminalId": create.TerminalID})
	outputResult, _ := callClient(scanner, 302, "terminal/output", map[string]interface{}{"sessionId": sessionID, "terminalId": create.TerminalID})
	_, _ = callClient(scanner, 303, "terminal/release", map[string]interface{}{"sessionId": sessionID, "terminalId": create.TerminalID})
	output := ""
	var parsed struct {
		Output string `json:"output"`
	}
	if json.Unmarshal(outputResult, &parsed) == nil {
		output = parsed.Output
	}
	return "caller-ref:" + output
}

func writeTerminalRequest(sessionID string) {
	callClient(nil, 100, "terminal/create", map[string]interface{}{"sessionId": sessionID, "command": "echo", "args": []string{"from-mock-agent"}})
}

func writeTerminalNotification(scanner *bufio.Scanner, sessionID string) {
	createResult, ok := readClientMessage(scanner)
	if !ok {
		return
	}
	var envelope struct {
		Result *struct {
			TerminalID string `json:"terminalId"`
		} `json:"result"`
	}
	// A refusal arrives as a JSON-RPC error envelope; report it verbatim so a
	// denied terminal is observable in the run instead of silent.
	if json.Unmarshal(createResult, &envelope) != nil || envelope.Result == nil || envelope.Result.TerminalID == "" {
		writeMessageNotification(sessionID, "terminal result: "+string(createResult))
		return
	}
	terminalID := envelope.Result.TerminalID
	waitResult, ok := callClient(scanner, 101, "terminal/wait_for_exit", map[string]interface{}{"sessionId": sessionID, "terminalId": terminalID})
	if !ok {
		return
	}
	outputResult, ok := callClient(scanner, 102, "terminal/output", map[string]interface{}{"sessionId": sessionID, "terminalId": terminalID})
	if !ok {
		return
	}
	_, _ = callClient(scanner, 103, "terminal/release", map[string]interface{}{"sessionId": sessionID, "terminalId": terminalID})
	writeMessageNotification(sessionID, "terminal result: "+string(waitResult)+" output: "+string(outputResult))
}

func callClient(scanner *bufio.Scanner, id int, method string, params map[string]interface{}) (json.RawMessage, bool) {
	paramsBytes, _ := json.Marshal(params)
	writeJSON(jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  json.RawMessage(paramsBytes),
	})
	if scanner == nil {
		return nil, true
	}
	return readClientResponse(scanner)
}

func writeMessageNotification(sessionID, text string) {
	writeSessionUpdate(sessionID, map[string]interface{}{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]interface{}{"type": "text", "text": text},
	})
}

// writeSubagentScenario is the issue #37 qualification: the parent announces
// two children, their updates interleave while the parent waits, one child's
// work fails and the other ends cleanly - and the parent still speaks its own
// distinct answer afterwards. A child's idle, failure or final event never
// settles the parent's prompt.
func writeSubagentScenario(sessionID string) {
	writeSessionUpdate(sessionID, map[string]interface{}{
		"sessionUpdate": "subagent_update",
		"sessionId":     "mock-child-a", "title": "First investigator",
		"description":  "Investigates the first lead.",
		"capabilities": map[string]interface{}{"cancel": map[string]interface{}{}},
		"state":        map[string]interface{}{"state": "running"},
	})
	writeSessionUpdate(sessionID, map[string]interface{}{
		"sessionUpdate": "subagent_update",
		"sessionId":     "mock-child-b", "title": "Second investigator",
		"state": map[string]interface{}{"state": "running"},
	})
	writeSessionUpdate("mock-child-a", map[string]interface{}{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]interface{}{"type": "text", "text": "child-a working on the first lead."},
	})
	writeSessionUpdate("mock-child-b", map[string]interface{}{
		"sessionUpdate": "session_message", "messageId": "mock-msg-in",
		"senderSessionId": sessionID, "recipientSessionId": "mock-child-b",
		"content": []map[string]interface{}{{"type": "text", "text": "investigate the second lead"}},
	})
	writeSessionUpdate("mock-child-a", map[string]interface{}{
		"sessionUpdate": "tool_call", "toolCallId": "mock-child-tool",
		"title": "child tool", "kind": "other", "status": "completed",
		"rawInput":  map[string]interface{}{"target": "second lead"},
		"rawOutput": map[string]interface{}{"found": "nothing"},
	})
	writeSessionUpdate(sessionID, map[string]interface{}{
		"sessionUpdate": "subagent_update", "sessionId": "mock-child-b",
		"state": map[string]interface{}{"state": "idle", "stopReason": "end_turn"},
	})
	writeSessionUpdate(sessionID, map[string]interface{}{
		"sessionUpdate": "subagent_update", "sessionId": "mock-child-a",
		"state": map[string]interface{}{
			"state": "idle", "stopReason": "error",
			"error": map[string]interface{}{"code": -32000, "message": "investigation failed"},
		},
	})
	writeMessageNotification(sessionID, "root answer after the children")
}

func writeJSON(value interface{}) {
	payload, err := json.Marshal(value)
	if err == nil {
		fmt.Println(string(payload))
	}
}

func ptr(s string) *string {
	return &s
}
