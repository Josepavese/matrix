package zedacp

import (
	"encoding/json"
	"testing"
)

func TestSupportsAuthStatusReadsBothGenerations(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    bool
	}{
		{
			name:    "v1 agent capability",
			payload: `{"protocolVersion":1,"agentInfo":{"name":"x"},"agentCapabilities":{"auth":{"status":{}}}}`,
			want:    true,
		},
		{
			name:    "v2 capability",
			payload: `{"protocolVersion":2,"info":{"name":"x"},"capabilities":{"auth":{"status":{}}}}`,
			want:    true,
		},
		{
			name:    "auth capability without status",
			payload: `{"protocolVersion":1,"agentInfo":{"name":"x"},"agentCapabilities":{"auth":{"logout":{}}}}`,
			want:    false,
		},
		{
			name:    "no auth capability",
			payload: `{"protocolVersion":1,"agentInfo":{"name":"x"},"agentCapabilities":{}}`,
			want:    false,
		},
		{
			name:    "explicit null status means not advertised",
			payload: `{"protocolVersion":1,"agentInfo":{"name":"x"},"agentCapabilities":{"auth":{"status":null}}}`,
			want:    false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var res InitializeResponse
			if err := json.Unmarshal([]byte(tc.payload), &res); err != nil {
				t.Fatal(err)
			}
			if got := res.SupportsAuthStatus(); got != tc.want {
				t.Fatalf("SupportsAuthStatus() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNormalizeAuthStateTreatsUnrecognizedAsUnknown(t *testing.T) {
	cases := map[string]string{
		"authenticated":     "authenticated",
		"unauthenticated":   "unauthenticated",
		"not_required":      "not_required",
		"unknown":           "unknown",
		"":                  "unknown",
		"maybe":             "unknown",
		"Authenticated":     "unknown",
		"_implementation":   "unknown",
		"  authenticated  ": "authenticated",
	}
	for input, want := range cases {
		if got := NormalizeAuthState(input); got != want {
			t.Fatalf("NormalizeAuthState(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestAuthStatusResponseDecodesTheWireShape(t *testing.T) {
	payload := `{"state":"authenticated","accounts":[{"label":"Claude Max","description":"subscription","active":true,"name":"ada","email":"ada@example.com","organization":"acme"}]}`
	var res AuthStatusResponse
	if err := json.Unmarshal([]byte(payload), &res); err != nil {
		t.Fatal(err)
	}
	if res.State != "authenticated" || len(res.Accounts) != 1 {
		t.Fatalf("decoded %+v", res)
	}
	account := res.Accounts[0]
	if account.Label != "Claude Max" || account.Active == nil || !*account.Active {
		t.Fatalf("account %+v", account)
	}

	// Unknown account items are the agent's problem to serialize; the required
	// state field is what the client reads.
	var missingState AuthStatusResponse
	if err := json.Unmarshal([]byte(`{"accounts":[]}`), &missingState); err != nil {
		t.Fatal(err)
	}
	if got := NormalizeAuthState(missingState.State); got != AuthStateUnknown {
		t.Fatalf("a response without state must read as unknown, got %q", got)
	}
}
