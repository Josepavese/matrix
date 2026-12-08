package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestReadClientMessageQueuesInterleavedRequestsAndStillFindsTheResponse pins
// the demultiplex: a request that arrives while a handler awaits one of our own
// responses is queued, not mistaken for the response and not re-read forever.
func TestReadClientMessageQueuesInterleavedRequestsAndStillFindsTheResponse(t *testing.T) {
	pendingRequests = nil
	stream := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"session/new","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"session/prompt","params":{}}`,
		`{"jsonrpc":"2.0","id":300,"result":{"terminalId":"terminal-1"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"session/new","params":{}}`,
	}, "\n")
	scanner := bufio.NewScanner(strings.NewReader(stream))

	type outcome struct {
		line []byte
		ok   bool
	}
	done := make(chan outcome, 1)
	go func() {
		line, ok := readClientMessage(scanner)
		done <- outcome{line, ok}
	}()
	select {
	case got := <-done:
		if !got.ok {
			t.Fatal("the awaited response must be found")
		}
		var resp jsonRPCResponse
		if err := json.Unmarshal(got.line, &resp); err != nil || resp.Result == nil {
			t.Fatalf("expected the response envelope, got %s", got.line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("readClientMessage spun on the request queue instead of reaching the stream")
	}
	if len(pendingRequests) != 2 {
		t.Fatalf("queued requests = %d, want the two interleaved requests", len(pendingRequests))
	}

	// The main loop drains the queue first, then the rest of the stream.
	first, ok := nextMessage(scanner)
	if !ok || !bytes.Contains(first, []byte("session/new")) {
		t.Fatalf("first queued request = %s", first)
	}
	second, ok := nextMessage(scanner)
	if !ok || !bytes.Contains(second, []byte("session/prompt")) {
		t.Fatalf("second queued request = %s", second)
	}
	third, ok := nextMessage(scanner)
	if !ok || !bytes.Contains(third, []byte(`"id":3`)) {
		t.Fatalf("stream request after the queue = %s", third)
	}
}

// TestReadClientResponseDropsMalformedEnvelopes keeps the failure mode of an
// unparseable response explicit instead of pairing the wrong messages.
func TestReadClientResponseDropsMalformedEnvelopes(t *testing.T) {
	pendingRequests = nil
	scanner := bufio.NewScanner(strings.NewReader("not json\n"))
	if _, ok := readClientResponse(scanner); ok {
		t.Fatal("a malformed response must not be reported as one")
	}
}
