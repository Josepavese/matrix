//go:build linux || darwin

package agentprobe

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/middleware"
)

// fakeAuthStatusAgent is a conforming v1 peer: it advertises the auth.status
// capability, answers auth/status with a full account fixture (including the
// fields the specification reserves for display), and fails loudly if asked
// anything else.
const fakeAuthStatusAgent = `#!/bin/sh
while IFS= read -r line; do
  method=$(printf '%s' "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$method" in
    initialize)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentInfo":{"name":"fake"},"agentCapabilities":{"auth":{"status":{}}}}}\n' "$id"
      ;;
    auth/status)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"state":"authenticated","accounts":[{"label":"Broker account","description":"api key helper","active":true,"name":"ada","email":"ada@example.com","organization":"acme"}]}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"unexpected method %s"}}\n' "$id" "$method"
      ;;
  esac
done`

// fakeAgentWithoutAuthStatus advertises nothing and dies if auth/status is
// ever called: the capability is the gate, not the caller's curiosity.
const fakeAgentWithoutAuthStatus = `#!/bin/sh
while IFS= read -r line; do
  method=$(printf '%s' "$line" | sed -n 's/.*"method":"\([^"]*\)".*/\1/p')
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$method" in
    initialize)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentInfo":{"name":"fake"},"agentCapabilities":{}}}\n' "$id"
      ;;
    auth/status)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"auth/status must not be called"}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"unexpected"}}\n' "$id" "$method"
      ;;
  esac
done
`

func writeFakeAgent(t *testing.T, script string) string {
	t.Helper()
	path := t.TempDir() + "/fake-agent"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestACPInitializeReportsTheAdvertisedAuthStatus(t *testing.T) {
	endpoint := middleware.ProtocolEndpoint{
		Kind: middleware.ProtocolKindACP, Transport: "stdio",
		Command: writeFakeAgent(t, fakeAuthStatusAgent),
	}
	result, err := ACPInitializeVersion(context.Background(), endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if result.ProtocolVersion != 1 {
		t.Fatalf("agreed version = %d", result.ProtocolVersion)
	}
	status := result.AuthStatus
	if status == nil || status["state"] != "authenticated" {
		t.Fatalf("auth status = %+v", status)
	}
	encoded, _ := json.Marshal(status)
	for _, leaked := range []string{"ada", "ada@example.com", "acme"} {
		if strings.Contains(string(encoded), leaked) {
			t.Fatalf("the doctor report must not carry display-only account fields: %s", encoded)
		}
	}
	if !strings.Contains(string(encoded), "Broker account") || !strings.Contains(string(encoded), "api key helper") {
		t.Fatalf("the report must keep the display label and description: %s", encoded)
	}
	if !strings.Contains(string(encoded), `"active":true`) {
		t.Fatalf("the report must keep the active flag: %s", encoded)
	}
}

func TestACPInitializeQueriesAuthStatusOnlyWhenAdvertised(t *testing.T) {
	endpoint := middleware.ProtocolEndpoint{
		Kind: middleware.ProtocolKindACP, Transport: "stdio",
		Command: writeFakeAgent(t, fakeAgentWithoutAuthStatus),
	}
	result, err := ACPInitializeVersion(context.Background(), endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if result.AuthStatus != nil {
		t.Fatalf("a peer without the auth.status capability must not be queried, got %+v", result.AuthStatus)
	}
}
