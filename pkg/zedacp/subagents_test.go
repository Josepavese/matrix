package zedacp

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

type subagentRecordingObserver struct {
	mu       sync.Mutex
	updates  []SessionNotification
	received chan struct{}
}

func (o *subagentRecordingObserver) OnUpdate(notification SessionNotification) {
	o.mu.Lock()
	o.updates = append(o.updates, notification)
	o.mu.Unlock()
	select {
	case o.received <- struct{}{}:
	default:
	}
}

func (o *subagentRecordingObserver) snapshot() []SessionNotification {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]SessionNotification(nil), o.updates...)
}

func newSubagentFixture(t *testing.T) (*Client, *fakeTransport, *subagentRecordingObserver) {
	t.Helper()
	transport := newFakeTransport()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	client := NewClient(ctx, transport)
	t.Cleanup(func() { client.Close() })
	observer := &subagentRecordingObserver{received: make(chan struct{}, 32)}
	client.registerObserver("sess-parent", observer)
	return client, transport, observer
}

func awaitSubagentUpdates(t *testing.T, observer *subagentRecordingObserver, want int) []SessionNotification {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		updates := observer.snapshot()
		if len(updates) >= want {
			return updates
		}
		select {
		case <-observer.received:
		case <-deadline:
			t.Fatalf("got %d updates, want %d: %+v", len(updates), want, updates)
		}
	}
}

// TestSubagentUpdatesRouteToTheOwningRootWithParentAttribution is issue #37's
// transport half: a child's traffic arrives under the child's own session id,
// reaches the root session's observers, and carries the parent attribution the
// announcements established.
func TestSubagentUpdatesRouteToTheOwningRootWithParentAttribution(t *testing.T) {
	_, transport, observer := newSubagentFixture(t)

	transport.push(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-parent","update":{"sessionUpdate":"subagent_update","sessionId":"sess-child-1","title":"Test investigator","description":"Investigates failures","capabilities":{"cancel":{}},"state":{"state":"running"}}}}`)
	transport.push(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-parent","update":{"sessionUpdate":"subagent_update","sessionId":"sess-child-2","title":"Log reader","state":{"state":"running"}}}}`)
	transport.push(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-child-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"child one working"}}}}`)
	transport.push(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-child-2","update":{"sessionUpdate":"session_message","messageId":"msg-in","senderSessionId":"sess-parent","recipientSessionId":"sess-child-2","content":[{"type":"text","text":"investigate"}]}}}`)
	transport.push(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-parent","update":{"sessionUpdate":"subagent_update","sessionId":"sess-child-1","state":{"state":"idle","stopReason":"end_turn"}}}}`)

	updates := awaitSubagentUpdates(t, observer, 5)

	// The whole conversation tree reaches the root's observers in wire order.
	announcement := updates[0]
	if announcement.SessionID != "sess-parent" || announcement.ParentSessionID != "" {
		t.Fatalf("the announcement belongs to the root: %+v", announcement)
	}
	if announcement.Update.SessionUpdate != "subagent_update" || announcement.Update.SessionID != "sess-child-1" {
		t.Fatalf("the announcement must name the child: %+v", announcement.Update)
	}
	if announcement.Update.SubagentState == nil || announcement.Update.SubagentState.State != "running" {
		t.Fatalf("the nested state snapshot must decode: %+v", announcement.Update.SubagentState)
	}
	if announcement.Update.Capabilities == nil {
		t.Fatalf("the capabilities must decode: %+v", announcement.Update)
	}

	second := updates[1]
	if second.Update.SessionID != "sess-child-2" {
		t.Fatalf("the second child must be announced too: %+v", second.Update)
	}

	childMessage := updates[2]
	if childMessage.SessionID != "sess-child-1" || childMessage.ParentSessionID != "sess-parent" {
		t.Fatalf("a child's update must carry its parent: %+v", childMessage)
	}
	if childMessage.Update.Content.Text != "child one working" {
		t.Fatalf("child content lost: %+v", childMessage.Update.Content)
	}

	directed := updates[3]
	if directed.SessionID != "sess-child-2" || directed.ParentSessionID != "sess-parent" {
		t.Fatalf("a directed message must carry its parent: %+v", directed)
	}
	if directed.Update.SenderSessionID != "sess-parent" || directed.Update.RecipientSessionID != "sess-child-2" {
		t.Fatalf("the directed message must keep its attribution: %+v", directed.Update)
	}

	patch := updates[4]
	if patch.Update.SubagentState == nil || patch.Update.SubagentState.State != "idle" || patch.Update.SubagentState.StopReason != "end_turn" {
		t.Fatalf("the state patch must decode: %+v", patch.Update.SubagentState)
	}
}

// TestUnannouncedSubagentTrafficGuessesNoParent pins the boundary the RFD
// draws: the agent must announce a child before its traffic, and a client that
// receives traffic it cannot attribute must not guess a parent for it.
func TestUnannouncedSubagentTrafficGuessesNoParent(t *testing.T) {
	_, transport, observer := newSubagentFixture(t)

	transport.push(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-unannounced","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"who owns me"}}}}`)
	transport.push(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-parent","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"root works"}}}}`)

	updates := awaitSubagentUpdates(t, observer, 1)
	if updates[0].SessionID != "sess-parent" || updates[0].Update.Content.Text != "root works" {
		t.Fatalf("only attributed traffic belongs to the root: %+v", updates)
	}
}

// TestSubagentAnnouncementBindsTheChildOnce pins the ownership rule: later
// announcements patch the child and can never move it to another parent.
func TestSubagentAnnouncementBindsTheChildOnce(t *testing.T) {
	client, transport, observer := newSubagentFixture(t)
	other := &subagentRecordingObserver{received: make(chan struct{}, 32)}
	client.registerObserver("sess-other", other)

	transport.push(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-parent","update":{"sessionUpdate":"subagent_update","sessionId":"sess-child"}}}`)
	transport.push(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-other","update":{"sessionUpdate":"subagent_update","sessionId":"sess-child","title":"renamed"}}}`)
	transport.push(t, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sess-child","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"still the first parent's child"}}}}`)

	// The child's traffic keeps reaching the first parent's observers: a later
	// announcement can never move an existing child to another parent.
	updates := awaitSubagentUpdates(t, observer, 2)
	if updates[1].SessionID != "sess-child" || updates[1].ParentSessionID != "sess-parent" {
		t.Fatalf("a child can never move to another parent: %+v", updates[1])
	}
	if got := client.rootAncestorOf("sess-child"); got != "sess-parent" {
		t.Fatalf("root resolution = %q", got)
	}
	// The second root's own observer sees its session's update as sent.
	otherUpdates := awaitSubagentUpdates(t, other, 1)
	if otherUpdates[0].SessionID != "sess-other" || otherUpdates[0].Update.SessionID != "sess-child" {
		t.Fatalf("the other root's transcript keeps its own view: %+v", otherUpdates[0])
	}
}

// TestSubagentStateKeepsUnrecognizedValuesVerbatim keeps the projection honest:
// a state or stop reason the schema does not define is retained as reported and
// never read as an ending.
func TestSubagentStateKeepsUnrecognizedValuesVerbatim(t *testing.T) {
	var update SessionUpdate
	payload := `{"sessionUpdate":"subagent_update","sessionId":"c1","state":{"state":"_vendor_working","stopReason":"_vendor_done"}}`
	if err := json.Unmarshal([]byte(payload), &update); err != nil {
		t.Fatal(err)
	}
	if update.SubagentState == nil || update.SubagentState.State != "_vendor_working" || update.SubagentState.StopReason != "_vendor_done" {
		t.Fatalf("unrecognized values must be kept verbatim: %+v", update.SubagentState)
	}
	// The v2 state_update keeps its bare value.
	var stateUpdate SessionUpdate
	if err := json.Unmarshal([]byte(`{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}`), &stateUpdate); err != nil {
		t.Fatal(err)
	}
	if stateUpdate.State != "idle" || stateUpdate.SubagentState != nil {
		t.Fatalf("a bare state stays bare: %+v", stateUpdate)
	}
}

// TestInitializeAdvertisesSubagentsOnlyWhereTheGenerationDefinesIt is the
// negotiated-support half: version 1 gates the surface on the client
// capability, version 2 makes it mandatory and defines no capability.
func TestInitializeAdvertisesSubagentsOnlyWhereTheGenerationDefinesIt(t *testing.T) {
	for _, tc := range []struct {
		version   int
		advertise bool
	}{
		{ProtocolVersionV1, true},
		{ProtocolVersionV2, false},
	} {
		payload, err := json.Marshal(InitializeRequest{
			ProtocolVersion:    tc.version,
			ClientCapabilities: &ClientCapabilities{Subagents: &SubagentClientCapability{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		hasCapability := strings.Contains(string(payload), `"subagents"`)
		if hasCapability != tc.advertise {
			t.Fatalf("version %d: subagents advertised = %v in %s", tc.version, hasCapability, payload)
		}
	}
}
