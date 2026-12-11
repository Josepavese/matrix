package agents

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/runconfig"
	"github.com/Josepavese/matrix/internal/middleware"
)

func (r *Router) lookupReusableClientForAgentWorkspace(agentID, cwd string) (middleware.ConversationClient, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, key := range r.clientKeysForBaseLocked(agentID, cwd) {
		// A credential client belongs to the run it was bound to; no other
		// run may pick it up through a workspace-wide lookup.
		if clientCacheKeyHasCredential(key) {
			continue
		}
		if client, ok := r.lookupReusableClientLocked(key); ok {
			return client, true
		}
	}
	return nil, false
}

func (r *Router) clientKeysForBaseLocked(agentID, cwd string) []string {
	keys := make([]string, 0, 1)
	for key := range r.clients {
		if clientCacheKeyMatchesBase(key, agentID, cwd) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// credentialKeyMarker introduces the key segment that binds a client to one
// run's credential reference. No launch argument can carry it: the segment is
// cut off before any key is split back into arguments.
const credentialKeyMarker = "\x01"

// mcpBindingKeyMarker separates the operator-pinned binding segment from the
// launch identity, the same shape as the credential segment.
const mcpBindingKeyMarker = "\x02mcp="

// runCredential is the in-memory binding of one run's credential reference to
// the client launch. It is never persisted and never logged whole: the trace
// records only its digest.
type runCredential struct {
	env  string
	path string
}

func (c runCredential) set() bool { return c.env != "" && c.path != "" }

// clientLaunch is what one run needs from its client: the workspace it runs
// in, its launch arguments, and the credential reference bound to it alone.
type clientLaunch struct {
	cwd        string
	credential runCredential
	mcpBinding string
	launchArgs []string
	// runContextPath is the run association the mounted tool server reads. It
	// is stable per binding and workspace, so it does not fragment the key.
	runContextPath string
}

// credentialClientCacheKey gives every distinct reference its own client, so
// no two references ever share one child process, while the base key stays
// intact for the reaper that withdraws it at the end of the run.
func credentialClientCacheKey(agentID string, launch clientLaunch) string {
	key := clientCacheKey(agentID, launch.cwd, launch.launchArgs...)
	if launch.credential.set() {
		digest := runconfig.RunCredentialDigest(launch.credential.env, launch.credential.path)
		key += credentialKeyMarker + digest[:16]
	}
	if binding := strings.TrimSpace(launch.mcpBinding); binding != "" {
		// A binding's mount is fixed when the session is created: a different
		// binding is a different client and its own conversation tree.
		key += mcpBindingKeyMarker + binding
	}
	return key
}

// clientCacheKeyHasCredential reports whether a key binds a credential
// reference. Such clients are one-shot: they are never handed to another run
// and never pre-warmed.
func clientCacheKeyHasCredential(key string) bool {
	return strings.Contains(key, credentialKeyMarker)
}

func clientCacheKey(agentID, cwd string, launchArgs ...string) string {
	key := clientCacheBaseKey(agentID, cwd)
	if len(launchArgs) > 0 {
		key += "\x00" + strings.Join(launchArgs, "\x00")
	}
	return key
}

func clientCacheBaseKey(agentID, cwd string) string {
	return agentID + "\x00" + filepath.Clean(cwd)
}

func splitClientCacheKey(key string) (string, string) {
	agentID, cwd, _ := splitClientCacheKeyParts(key)
	return agentID, cwd
}

func splitClientCacheKeyParts(key string) (string, string, []string) {
	// The credential segment binds a client to one run's reference; it is not
	// a launch argument and never comes back out of the key as one.
	key, _, _ = strings.Cut(key, credentialKeyMarker)
	key, _, _ = strings.Cut(key, mcpBindingKeyMarker)
	parts := strings.Split(key, "\x00")
	if len(parts) < 2 {
		return key, "", nil
	}
	return parts[0], parts[1], parts[2:]
}

func clientCacheKeyMatchesBase(key, agentID, cwd string) bool {
	candidateAgentID, candidateCwd := splitClientCacheKey(key)
	return candidateAgentID == agentID && filepath.Clean(candidateCwd) == filepath.Clean(cwd)
}
