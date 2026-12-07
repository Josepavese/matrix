package main

import (
	"bufio"
	"encoding/json"
)

// pendingRequests holds client requests that arrived while a prompt handler was
// waiting for a client response. A real peer demultiplexes by id; this loop is
// synchronous, so such a request is queued and dispatched after the current
// turn instead of being mistaken for the awaited response and lost.
var pendingRequests [][]byte

// nextMessage returns the next line from the client, draining queued requests
// first.
func nextMessage(scanner *bufio.Scanner) ([]byte, bool) {
	if len(pendingRequests) > 0 {
		line := pendingRequests[0]
		pendingRequests = pendingRequests[1:]
		return line, true
	}
	if !scanner.Scan() {
		return nil, false
	}
	return append([]byte(nil), scanner.Bytes()...), true
}

// isClientRequest reports whether a line is a request from the client rather
// than a response to one of ours.
func isClientRequest(line []byte) bool {
	var probe struct {
		Method *string `json:"method"`
	}
	_ = json.Unmarshal(line, &probe)
	return probe.Method != nil
}

func readClientResponse(scanner *bufio.Scanner) (json.RawMessage, bool) {
	for {
		line, ok := nextMessage(scanner)
		if !ok {
			return nil, false
		}
		if isClientRequest(line) {
			pendingRequests = append(pendingRequests, line)
			continue
		}
		var resp jsonRPCResponse
		if json.Unmarshal(line, &resp) != nil || resp.Result == nil {
			return nil, false
		}
		return resp.Result, true
	}
}

// readClientMessage returns the raw envelope of the next client response,
// queueing any request that interleaves it.
func readClientMessage(scanner *bufio.Scanner) ([]byte, bool) {
	for {
		line, ok := nextMessage(scanner)
		if !ok {
			return nil, false
		}
		if isClientRequest(line) {
			pendingRequests = append(pendingRequests, line)
			continue
		}
		return line, true
	}
}
