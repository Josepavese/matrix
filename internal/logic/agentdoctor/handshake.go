package agentdoctor

import (
	"context"
	"time"

	"github.com/Josepavese/matrix/internal/logic/providerfailure"
	"github.com/Josepavese/matrix/internal/middleware"
)

// HandshakeResult is what a successful handshake probe observed about the
// peer, beyond the fact that it answered.
type HandshakeResult struct {
	// ProtocolVersion is the generation the peer agreed to, or zero when the
	// protocol has no comparable generation. The doctor reports the number
	// instead of inferring it.
	ProtocolVersion int
	// AuthStatus is the peer's authentication report when it advertised the
	// stable auth.status capability: {"state": ..., "accounts": [...]}, with
	// the display-only account fields already reduced to what a report may
	// carry. Nil when the peer does not advertise the capability.
	AuthStatus map[string]any
}

// HandshakeProbe runs the provider handshake and reports what it observed.
type HandshakeProbe func(context.Context, middleware.ProtocolEndpoint) (HandshakeResult, error)

func ProbeHandshake(endpoint middleware.ProtocolEndpoint, probe HandshakeProbe) map[string]any {
	result := map[string]any{"provider_handshake_ok": false, "provider_status": "not_probed"}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	observed, err := probe(ctx, endpoint)
	cancel()
	if err == nil {
		result["provider_handshake_ok"] = true
		result["provider_status"] = "ready_on_demand"
		if observed.ProtocolVersion > 0 {
			result["provider_protocol_version"] = observed.ProtocolVersion
		}
		if observed.AuthStatus != nil {
			result["provider_auth_status"] = observed.AuthStatus
		}
		return result
	}
	result["provider_status"] = "initialize_failed"
	result["provider_handshake_error"] = err.Error()
	if failure, ok := providerfailure.As(err); ok {
		result["provider_handshake_diagnostics"] = providerfailure.Details(failure)
	}
	return result
}
