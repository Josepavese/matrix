package agents

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/Josepavese/matrix/internal/middleware"
)

const noReusableCachedAgentClient = "no reusable cached agent client owns workspace session"

// ReapAgentClient closes and evicts the cached client for the exact agent/workspace
// binding used by an ephemeral run. For stdio ACP clients this terminates the
// underlying child process through the transport Close path.
func (r *Router) ReapAgentClient(_ context.Context, agentID string, workspacePath string) (bool, error) {
	return r.reapAgentClientByBase(agentID, r.effectiveCwd(workspacePath), "")
}

func (r *Router) ReapAgentSessionClient(_ context.Context, agentID string, remoteSessionID string, workspacePath string) (bool, error) {
	return r.reapAgentClientByBase(agentID, r.effectiveCwd(workspacePath), strings.TrimSpace(remoteSessionID))
}

func (r *Router) reapAgentClientByBase(agentID, cwd string, remoteSessionID string) (bool, error) {
	r.mu.Lock()
	var toClose []clientToClose
	for _, key := range r.clientKeysForBaseLocked(agentID, cwd) {
		client := r.clients[key]
		if remoteSessionID != "" && !clientTracksRemoteSession(client, remoteSessionID) {
			continue
		}
		r.rememberClientTombstoneLocked(key, client)
		delete(r.clients, key)
		toClose = append(toClose, clientToClose{key: key, client: client})
	}
	if len(toClose) == 0 && r.consumeClientTombstoneByBaseLocked(agentID, cwd, remoteSessionID) {
		r.mu.Unlock()
		return true, nil
	}
	r.mu.Unlock()
	if len(toClose) == 0 {
		return false, nil
	}
	return true, closeReconciledClients(toClose)
}

func (r *Router) ListAgentSessions(ctx context.Context, agentID string) ([]middleware.RemoteSessionInfo, middleware.ConversationSessionCapabilities, error) {
	client, err := r.getOrCreateSessionControlClient(ctx, agentID)
	if err != nil {
		return nil, middleware.ConversationSessionCapabilities{}, err
	}
	controller, ok := client.(middleware.ConversationSessionControl)
	if !ok {
		return nil, middleware.ConversationSessionCapabilities{}, fmt.Errorf("agent %s does not expose remote session control", agentID)
	}
	sessions, err := controller.ListRemoteSessions(ctx)
	if err != nil {
		return nil, middleware.ConversationSessionCapabilities{}, err
	}
	return sessions, controller.SessionCapabilities(), nil
}

func (r *Router) GetAgentSession(ctx context.Context, agentID string, remoteSessionID string) (middleware.RemoteSessionInfo, error) {
	client, err := r.getOrCreateSessionControlClient(ctx, agentID)
	if err != nil {
		return middleware.RemoteSessionInfo{}, err
	}
	controller, ok := client.(middleware.ConversationSessionControl)
	if !ok {
		return middleware.RemoteSessionInfo{}, fmt.Errorf("agent %s does not expose remote session control", agentID)
	}
	return controller.GetRemoteSession(ctx, remoteSessionID)
}

// AttachAgentSessionForWorkspace selects the same workspace-bound client used
// for the following run, then asks the provider to prove the exact remote ID.
func (r *Router) AttachAgentSessionForWorkspace(ctx context.Context, agentID, remoteSessionID, workspacePath string) (middleware.RemoteSessionInfo, error) {
	client, err := r.getOrCreateSessionControlClientForWorkspace(ctx, agentID, workspacePath)
	if err != nil {
		return middleware.RemoteSessionInfo{}, err
	}
	attacher, ok := client.(middleware.ConversationSessionAttacher)
	if !ok {
		return middleware.RemoteSessionInfo{}, fmt.Errorf("agent %s does not support verified remote session attach", agentID)
	}
	return attacher.AttachExistingRemoteSession(ctx, remoteSessionID, workspacePath, nil)
}

func (r *Router) CancelAgentSession(ctx context.Context, agentID string, remoteSessionID string) error {
	client, err := r.getSessionLifecycleClient(ctx, agentID)
	if err != nil {
		return err
	}
	controller, ok := client.(middleware.ConversationSessionControl)
	if !ok {
		return fmt.Errorf("agent %s does not expose remote session control", agentID)
	}
	return controller.CancelRemoteSession(ctx, remoteSessionID)
}

func (r *Router) CloseAgentSession(ctx context.Context, agentID string, remoteSessionID string) error {
	client, err := r.getSessionLifecycleClient(ctx, agentID)
	if err != nil {
		return err
	}
	controller, ok := client.(middleware.ConversationSessionControl)
	if !ok || !controller.SessionCapabilities().Close {
		return fmt.Errorf("agent %s does not expose remote session close", agentID)
	}
	return controller.CloseRemoteSession(ctx, remoteSessionID)
}

func (r *Router) CancelAgentSessionForWorkspace(ctx context.Context, agentID string, remoteSessionID string, workspacePath string) error {
	client, err := r.getSessionLifecycleClientForWorkspaceRemote(ctx, agentID, remoteSessionID, workspacePath)
	if err != nil {
		return err
	}
	controller, ok := client.(middleware.ConversationSessionControl)
	if !ok || !controller.SessionCapabilities().Cancel {
		return fmt.Errorf("agent %s does not expose remote session control", agentID)
	}
	return controller.CancelRemoteSession(ctx, remoteSessionID)
}

func (r *Router) CloseAgentSessionForWorkspace(ctx context.Context, agentID string, remoteSessionID string, workspacePath string) error {
	client, err := r.getSessionLifecycleClientForWorkspaceRemote(ctx, agentID, remoteSessionID, workspacePath)
	if err != nil {
		return err
	}
	controller, ok := client.(middleware.ConversationSessionControl)
	if !ok || !controller.SessionCapabilities().Close {
		return fmt.Errorf("agent %s does not expose remote session close", agentID)
	}
	return controller.CloseRemoteSession(ctx, remoteSessionID)
}

func (r *Router) DeleteAgentSession(ctx context.Context, agentID string, remoteSessionID string) error {
	client, err := r.getSessionLifecycleClient(ctx, agentID)
	if err != nil {
		return err
	}
	controller, ok := client.(middleware.ConversationSessionControl)
	if !ok {
		return fmt.Errorf("agent %s does not expose remote session control", agentID)
	}
	return controller.DeleteRemoteSession(ctx, remoteSessionID)
}

func (r *Router) DeleteAgentSessionForWorkspace(ctx context.Context, agentID string, remoteSessionID string, workspacePath string) error {
	client, err := r.getSessionLifecycleClientForWorkspaceRemote(ctx, agentID, remoteSessionID, workspacePath)
	if err != nil {
		return err
	}
	controller, ok := client.(middleware.ConversationSessionControl)
	if !ok {
		return fmt.Errorf("agent %s does not expose remote session control", agentID)
	}
	return controller.DeleteRemoteSession(ctx, remoteSessionID)
}

func (r *Router) MaterializeAgentSession(ctx context.Context, agentID string, req middleware.SessionMaterializeRequest) (middleware.RemoteSessionInfo, middleware.ConversationMetadata, error) {
	client, err := r.getOrCreateClient(ctx, agentID, r.effectiveCwd(req.WorkspacePath))
	if err != nil {
		return middleware.RemoteSessionInfo{}, middleware.ConversationMetadata{}, err
	}
	materializer, ok := client.(middleware.ConversationSessionMaterializer)
	if !ok {
		return middleware.RemoteSessionInfo{}, middleware.ConversationMetadata{}, fmt.Errorf("agent %s does not expose remote session materialization", agentID)
	}
	return materializer.MaterializeRemoteSession(ctx, req)
}

func (r *Router) getOrCreateClient(ctx context.Context, agentID string, cwd string, launchArgs ...string) (middleware.ConversationClient, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.getOrCreateClientLocked(ctx, agentID, clientLaunch{cwd: cwd, launchArgs: launchArgs})
}

func (r *Router) getOrCreateClientLocked(ctx context.Context, agentID string, launch clientLaunch) (middleware.ConversationClient, error) {
	key := credentialClientCacheKey(agentID, launch)
	log := slog.With("component", "agent_router", "agent", agentID, "cwd", launch.cwd)
	if cached := r.clients[key]; cached != nil {
		matches, err := r.cachedLaunchMatches(key, cached)
		if err != nil {
			return nil, err
		}
		if !matches {
			return nil, fmt.Errorf("launch declaration changed: reap the previous workspace client before dispatch")
		}
	}
	if client, ok := r.lookupReusableClientLocked(key); ok {
		log.Debug("reusing cached conversation client", "event", "client_reused")
		return client, nil
	}
	if stale := r.clients[key]; stale != nil {
		r.rememberClientTombstoneLocked(key, stale)
	}
	delete(r.clients, key)
	client, kind, err := r.createClient(ctx, agentID, launch)
	if err != nil {
		return nil, err
	}
	log.Info("conversation client initialized", "event", "client_initialized", "protocol_kind", kind)
	r.clients[key] = client
	return client, nil
}

func (r *Router) getOrCreateSessionControlClient(ctx context.Context, agentID string) (middleware.ConversationClient, error) {
	if client, ok := r.lookupAnyReusableClientForAgent(agentID); ok {
		return client, nil
	}
	return r.getOrCreateClient(ctx, agentID, r.effectiveCwd(""))
}

func (r *Router) getOrCreateSessionControlClientForWorkspace(ctx context.Context, agentID string, workspacePath string) (middleware.ConversationClient, error) {
	if strings.TrimSpace(workspacePath) == "" {
		return r.getOrCreateSessionControlClient(ctx, agentID)
	}
	cwd := r.effectiveCwd(workspacePath)
	if client, ok := r.lookupReusableClientForAgentWorkspace(agentID, cwd); ok {
		return client, nil
	}
	return r.getOrCreateClient(ctx, agentID, cwd)
}

func (r *Router) getSessionLifecycleClient(ctx context.Context, agentID string) (middleware.ConversationClient, error) {
	if client, ok := r.lookupAnyReusableClientForAgent(agentID); ok {
		return client, nil
	}
	cwd := r.effectiveCwd("")
	r.evictDeadClientForLifecycle(clientCacheKey(agentID, cwd))
	if r.canSpawnFreshLifecycleClient(agentID) {
		return r.getOrCreateClient(ctx, agentID, cwd)
	}
	return nil, fmt.Errorf("%s: agent=%s workspace=%s", noReusableCachedAgentClient, agentID, cwd)
}

func (r *Router) getSessionLifecycleClientForWorkspace(ctx context.Context, agentID string, workspacePath string) (middleware.ConversationClient, error) {
	if strings.TrimSpace(workspacePath) == "" {
		return r.getSessionLifecycleClient(ctx, agentID)
	}
	cwd := r.effectiveCwd(workspacePath)
	if client, ok := r.lookupReusableClientForAgentWorkspace(agentID, cwd); ok {
		return client, nil
	}
	r.evictDeadClientsForLifecycleBase(agentID, cwd)
	if r.canSpawnFreshLifecycleClient(agentID) {
		return r.getOrCreateClient(ctx, agentID, cwd)
	}
	return nil, fmt.Errorf("%s: agent=%s workspace=%s", noReusableCachedAgentClient, agentID, cwd)
}

func (r *Router) getSessionLifecycleClientForWorkspaceRemote(ctx context.Context, agentID, remoteSessionID, workspacePath string) (middleware.ConversationClient, error) {
	if strings.TrimSpace(workspacePath) == "" {
		return r.getSessionLifecycleClient(ctx, agentID)
	}
	cwd := r.effectiveCwd(workspacePath)
	if client, ok := r.lookupDrainingClient(agentID, cwd, remoteSessionID); ok {
		return client, nil
	}
	return r.getSessionLifecycleClientForWorkspace(ctx, agentID, workspacePath)
}

func (r *Router) canSpawnFreshLifecycleClient(agentID string) bool {
	if r.resolver == nil {
		return false
	}
	endpoint, err := r.resolver.GetAgentEndpoint(agentID)
	if err != nil {
		return true
	}
	if endpoint.Kind != middleware.ProtocolKindACP {
		return true
	}
	transport := strings.ToLower(strings.TrimSpace(endpoint.Transport))
	return transport != "stdio" && transport != "acp"
}

func (r *Router) lookupReusableClientLocked(key string) (middleware.ConversationClient, bool) {
	client, ok := r.clients[key]
	if !ok || !isReusableClient(client) {
		return nil, false
	}
	if matches, err := r.cachedLaunchMatches(key, client); err != nil || !matches {
		return nil, false
	}
	return client, true
}

func (r *Router) effectiveCwd(workspacePath string) string {
	if strings.TrimSpace(workspacePath) != "" {
		return filepath.Clean(workspacePath)
	}
	if strings.TrimSpace(r.cwd) != "" {
		return filepath.Clean(r.cwd)
	}
	return "."
}

func isReusableClient(client middleware.ConversationClient) bool {
	if health, ok := client.(middleware.ConversationHealth); ok {
		return health.Alive()
	}
	return true
}
