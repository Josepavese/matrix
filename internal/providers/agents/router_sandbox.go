package agents

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/Josepavese/matrix/internal/logic/agentlaunch"
	"github.com/Josepavese/matrix/internal/middleware"
)

func (c *acpConversationClient) verifySandboxSessionCwd(reported, requested string) error {
	if c.containerSandbox() {
		if reported == "" || reported == requested {
			return nil
		}
		return fmt.Errorf("provider reported another container workspace")
	}
	return verifyListedSessionCwd(reported, requested)
}

// A changed policy cannot reuse a child that was launched under another one.
// Refuse until its existing leases finish and the client is reaped; do not
// terminate an unrelated sibling prompt or open the same provider state twice.
func (r *Router) cachedLaunchMatches(key string, client middleware.ConversationClient) (bool, error) {
	acp, ok := client.(*acpConversationClient)
	if r.resolver == nil {
		return true, nil
	}
	if clientCacheKeyHasCredential(key) {
		// The cached endpoint carries a runtime-assembled credential entry the
		// key never records. Drift detection cannot rebuild it; the client is
		// one-shot and dies with its run, so there is nothing to reconcile.
		return true, nil
	}
	agentID, _, args := splitClientCacheKeyParts(key)
	endpoint, err := r.resolver.GetAgentEndpoint(agentID)
	if err != nil || !ok {
		return err == nil, err
	}
	resolved, err := agentlaunch.ResolveEndpoint(agentID, endpoint, args...)
	if err != nil {
		return false, err
	}
	first, err := json.Marshal(launchDeclaration(acp.endpoint))
	if err != nil {
		return false, fmt.Errorf("cached launch declaration invalid")
	}
	second, err := json.Marshal(launchDeclaration(resolved.Endpoint))
	if err != nil {
		return false, fmt.Errorf("current launch declaration invalid")
	}
	return reflect.DeepEqual(first, second), nil
}

// launchDeclaration strips the per-run projection of Matrix-owned runtime
// files: the mounts and guest identities vary with each run and are not part
// of what the client was declared with.
func launchDeclaration(endpoint middleware.ProtocolEndpoint) middleware.ProtocolEndpoint {
	endpoint.RuntimeFileMounts = nil
	endpoint.GuestFileIdentity = nil
	return endpoint
}

func (r *Router) lookupAnyReusableClientForAgent(agentID string) (middleware.ConversationClient, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for key, client := range r.clients {
		candidateAgentID, _ := splitClientCacheKey(key)
		if candidateAgentID == agentID && isReusableClient(client) {
			if matches, err := r.cachedLaunchMatches(key, client); err != nil || !matches {
				continue
			}
			return client, true
		}
	}
	return nil, false
}
