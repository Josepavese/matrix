package agents

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// pinnedPermissionParams builds the wire request both generations send for a
// structured execute: the version 2 command subject, or the version 1 tool
// call raw input when subject is nil.
func pinnedPermissionParams(sessionID, command string, subject map[string]interface{}, options []map[string]string) json.RawMessage {
	request := map[string]interface{}{
		"sessionId": sessionID,
		"title":     "Run the broker launcher",
		"options":   options,
	}
	if subject != nil {
		request["subject"] = subject
	} else {
		request["toolCall"] = map[string]interface{}{
			"toolCallId": "tc-1",
			"title":      "Run the broker launcher",
			"kind":       "execute",
			"rawInput":   map[string]interface{}{"command": command},
		}
	}
	params, _ := json.Marshal(request)
	return params
}

var pinnedPermissionOptions = []map[string]string{
	{"optionId": "reject-1", "name": "Reject", "kind": "reject_once"},
	{"optionId": "allow-always-1", "name": "Always", "kind": "allow_always"},
	{"optionId": "allow-once-1", "name": "Once", "kind": "allow_once"},
}

func pinnedSubject(command string) map[string]interface{} {
	return map[string]interface{}{"type": "command", "command": command}
}

func TestDisabledTrustModeApprovesPinnedLauncherPermissionOnce(t *testing.T) {
	launcher := newCallerRefLauncher(t)
	handler, _ := newUntrustedHandler(t, launcher)
	handler.BindTurnContext(context.Background(), "sess-a", "ext-7f3a.correlation")

	for _, tc := range []struct {
		name    string
		version int32
		subject map[string]interface{}
	}{
		{"v2 command subject", 2, pinnedSubject(launcher)},
		{"v2 command subject with arguments", 2, pinnedSubject(launcher + " --run-broker-call tasks list")},
		{"v1 tool call raw input", 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler.protocolVersion.Store(tc.version)
			result, err := handler.HandleRequest(context.Background(), "session/request_permission",
				pinnedPermissionParams("sess-a", launcher, tc.subject, pinnedPermissionOptions))
			if err != nil {
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(result)
			// The one-shot option is selected, never the persistent one.
			if !strings.Contains(string(encoded), `"optionId":"allow-once-1"`) {
				t.Fatalf("the allow_once option must be selected, got %s", encoded)
			}
			if strings.Contains(string(encoded), "allow-always-1") {
				t.Fatalf("a persistent approval must never be selected, got %s", encoded)
			}
		})
	}
}

func TestDisabledTrustModeDeniesPermissionOutsideThePinnedRunCase(t *testing.T) {
	launcher := newCallerRefLauncher(t)
	handler, proc := newUntrustedHandler(t, launcher)
	handler.BindTurnContext(context.Background(), "sess-a", "ext-7f3a.correlation")

	handler.protocolVersion.Store(2)
	for _, tc := range []struct {
		name      string
		session   string
		subject   map[string]interface{}
		options   []map[string]string
		refusedUp bool
	}{
		{
			name:    "no structured command",
			session: "sess-a",
			subject: map[string]interface{}{"type": "command"},
		},
		{
			name:    "unpinned executable",
			session: "sess-a",
			subject: pinnedSubject("/bin/sh -c 'tasks list'"),
		},
		{
			name:    "agent-chosen path",
			session: "sess-a",
			subject: pinnedSubject(launcher + "2"),
		},
		{
			name:    "noncanonical spelling of the pin",
			session: "sess-a",
			subject: pinnedSubject(filepath.Join(filepath.Dir(launcher), ".") + "/./" + filepath.Base(launcher)),
		},
		{
			name:    "no bound run",
			session: "sess-b",
			subject: pinnedSubject(launcher),
		},
		{
			name:      "empty session is refused before the policy",
			session:   "",
			subject:   pinnedSubject(launcher),
			refusedUp: true,
		},
		{
			name:    "persistent options only",
			session: "sess-a",
			subject: pinnedSubject(launcher),
			options: []map[string]string{{"optionId": "allow-always-1", "name": "Always", "kind": "allow_always"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := tc.options
			if options == nil {
				options = pinnedPermissionOptions
			}
			result, err := handler.HandleRequest(context.Background(), "session/request_permission",
				pinnedPermissionParams(tc.session, launcher, tc.subject, options))
			if err != nil {
				if tc.refusedUp {
					return
				}
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(result)
			if strings.Contains(string(encoded), `"outcome":"selected"`) && !strings.Contains(string(encoded), "reject") {
				t.Fatalf("request must stay denied, got %s", encoded)
			}
			if strings.Contains(string(encoded), "allow-once-1") || strings.Contains(string(encoded), "allow-always-1") {
				t.Fatalf("no allow option may be selected, got %s", encoded)
			}
		})
	}
	if got := len(proc.specs); got != 0 {
		t.Fatalf("a permission approval launches nothing through the policy; captured %d", got)
	}
}

// TestPinnedPermissionIsNotAGrant keeps the approval from relaxing anything:
// the launch still faces the launcher policy and the run context, and the
// approval itself is gone once the turn is.
func TestPinnedPermissionIsNotAGrant(t *testing.T) {
	launcher := newCallerRefLauncher(t)
	handler, _ := newUntrustedHandler(t, launcher)
	handler.BindTurnContext(context.Background(), "sess-a", "ext-7f3a.correlation")

	handler.protocolVersion.Store(2)
	result, err := handler.HandleRequest(context.Background(), "session/request_permission",
		pinnedPermissionParams("sess-a", launcher, pinnedSubject(launcher), pinnedPermissionOptions))
	if err != nil {
		t.Fatal(err)
	}
	if encoded, _ := json.Marshal(result); !strings.Contains(string(encoded), `"outcome":"selected"`) {
		t.Fatalf("the pinned request must be approved, got %s", encoded)
	}

	// The approval is not a grant for other commands.
	params, _ := json.Marshal(map[string]interface{}{"sessionId": "sess-a", "command": "/bin/sh", "args": []string{"-c", "id"}})
	if _, err := handler.HandleRequest(context.Background(), "terminal/create", params); err == nil {
		t.Fatal("an unpinned launch must stay denied after an approval")
	}

	// And it does not outlive the run that asked for it.
	handler.ClearTurnContext("sess-a")
	result, err = handler.HandleRequest(context.Background(), "session/request_permission",
		pinnedPermissionParams("sess-a", launcher, pinnedSubject(launcher), pinnedPermissionOptions))
	if err != nil {
		t.Fatal(err)
	}
	if encoded, _ := json.Marshal(result); strings.Contains(string(encoded), "allow-once-1") {
		t.Fatalf("a permission after the run must stay denied, got %s", encoded)
	}
}
