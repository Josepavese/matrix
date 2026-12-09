package session

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/Josepavese/matrix/internal/logic/sessionqueue"
	"github.com/Josepavese/matrix/internal/middleware"
)

// Route handles an incoming message from a channel. It uses the SSOT Vault to
// lookup the correct SessionID and delegates to the AgentRouter.
func (m *Manager) Route(ctx context.Context, channelID string, agentID string, input string, notifier middleware.ThoughtNotifier) (string, error) {
	return m.RouteConversation(ctx, middleware.ConversationRequest{
		ChannelID: channelID,
		AgentID:   agentID,
		Input:     input,
		Notifier:  notifier,
	})
}

func (m *Manager) routeResolvedSession(ctx context.Context, req middleware.ConversationRequest, preResolvedSessionID string, fallbackAgentID string) (string, error) {
	channelID := req.ChannelID
	agentID := req.AgentID
	notifier := req.Notifier
	log := slog.With("component", "session_manager", "channel", channelID)
	if strings.TrimSpace(agentID) == "" {
		agentID = fallbackAgentID
	}
	if strings.TrimSpace(agentID) == "" {
		agentID = m.defaultAgent
	}
	sessionID := preResolvedSessionID
	if strings.TrimSpace(sessionID) == "" {
		var err error
		sessionID, err = m.GetOrCreateSession(channelID, agentID)
		if err != nil {
			return "", fmt.Errorf("failed to route session: %w", err)
		}
	}
	log.Info("routing channel input", "event", "route_started", "logical_session", sessionID, "requested_agent", agentID, "input_len", len(req.Input))

	queue, seq, meta, effectiveAgentID, err := m.prepareRouteDispatch(req, channelID, sessionID, agentID)
	if err != nil {
		return "", err
	}
	if header, ok := notifier.(interface{ SetLogicalSession(string, string) }); ok {
		header.SetLogicalSession(sessionID, meta.WorkspaceID)
	}
	if strings.TrimSpace(req.Input) != "" {
		m.recordWorkspaceTurn(meta, "user", req.Input)
	}
	message := req.Input
	if handoffPrompt := renderHandoffPrompt(meta.PendingHandoff); handoffPrompt != "" {
		message = handoffPrompt + "\n\nUser request:\n" + req.Input
	}
	routeReq := buildRouteRequest(req, meta, sessionID, message)
	routeReq.ThoughtNotifier = m.remoteBinding(sessionID, routeReq.ThoughtNotifier)
	responseTxt, newAgentSessionID, toolCalls, metadata, routeErr := m.routeWithCapacity(ctx, req.Capacity, routeReq)
	m.applyPendingHandoff(&meta, channelID, log, routeErr)

	responseTxt = m.applyToolCalls(responseTxt, routeReq.Tools, toolCalls)
	meta.AgentID = effectiveAgentID
	queue.Submit(seq, sessionqueue.RouteResult{
		LogicalSessionID: sessionID,
		Content:          responseTxt,
		AgentSessionID:   newAgentSessionID,
		Metadata:         metadata,
		Err:              routeErr,
	})
	if routeErr == nil {
		if strings.TrimSpace(responseTxt) != "" {
			m.recordWorkspaceTurn(meta, "assistant", responseTxt)
		}
		log.Info("completed routed turn", "event", "route_completed", "logical_session", sessionID, "agent", effectiveAgentID, "response_len", len(responseTxt), "tool_calls", len(toolCalls))
	}
	return responseTxt, routeErr
}

// prepareRouteDispatch stages the queue position and the session metadata,
// and enforces the exact routing contract before anything is dispatched.
func (m *Manager) prepareRouteDispatch(req middleware.ConversationRequest, channelID, sessionID, agentID string) (*sessionqueue.OrderedMerge, int, SessionMeta, string, error) {
	queue := m.getOrCreateQueue(channelID)
	seq := queue.NextSeq()
	meta, effectiveAgentID := m.resolveRouteMeta(sessionID, agentID)
	if meta.Mode == "" {
		meta.Mode = modeImplementation
	}
	// When the caller pins the expected logical session, this is the point
	// that owns dispatch and must prove the match before any prompt, provider
	// credential or MCP mount.
	if err := m.validateExpectedSession(req, sessionID, meta); err != nil {
		return nil, 0, SessionMeta{}, "", err
	}
	return queue, seq, meta, effectiveAgentID, nil
}

// validateExpectedSession enforces the exact routing contract of a governed
// caller: the dispatched session must be the exact one the caller named - the
// same channel binding the caller read back, on the same agent and canonical
// workspace. With no expectation, the ordinary workspace-affinity behavior is
// untouched. A changed or foreign session fails here, before the prompt, the
// provider credential and the MCP mount.
func (m *Manager) validateExpectedSession(req middleware.ConversationRequest, sessionID string, meta SessionMeta) error {
	expected := strings.TrimSpace(req.ExpectedLogicalSessionID)
	if expected == "" {
		return nil
	}
	state, err := m.getChannelState(req.ChannelID)
	if err != nil || strings.TrimSpace(state.ActiveSessionID) != expected {
		return fmt.Errorf("expected logical session %s is not the active session of this channel: refusing to route", expected)
	}
	if strings.TrimSpace(sessionID) != expected {
		return fmt.Errorf("expected logical session %s, got %s: refusing to route", expected, strings.TrimSpace(sessionID))
	}
	if strings.TrimSpace(meta.AgentID) != "" && strings.TrimSpace(req.AgentID) != "" && strings.TrimSpace(meta.AgentID) != strings.TrimSpace(req.AgentID) {
		return fmt.Errorf("expected logical session %s belongs to another agent: refusing to route", expected)
	}
	if strings.TrimSpace(req.WorkspacePath) != "" && strings.TrimSpace(meta.WorkspacePath) != "" {
		want, got := filepath.Clean(strings.TrimSpace(req.WorkspacePath)), filepath.Clean(strings.TrimSpace(meta.WorkspacePath))
		if want != got {
			return fmt.Errorf("expected logical session %s belongs to another workspace: refusing to route", expected)
		}
	}
	return nil
}

func buildRouteRequest(req middleware.ConversationRequest, meta SessionMeta, sessionID, message string) middleware.RouteRequest {
	directories := req.AdditionalDirectories
	if meta.StrictRemote && len(directories) == 0 {
		directories = append([]string(nil), meta.AdditionalDirectories...)
	}
	return middleware.RouteRequest{
		AgentID:                  meta.AgentID,
		ModelID:                  req.ModelID,
		FallbackModelID:          req.FallbackModelID,
		LogicalSessionID:         sessionID,
		AgentSessionID:           meta.AgentSessionID,
		StrictSession:            meta.StrictRemote,
		WorkspacePath:            meta.WorkspacePath,
		Message:                  message,
		ContentBlocks:            req.ContentBlocks,
		ExtensionURIs:            req.ExtensionURIs,
		ReferencedRemoteSessions: req.ReferencedRemoteSessions,
		SidecarCapsules:          req.SidecarCapsules,
		AdditionalDirectories:    directories,
		AgentLaunchArgs:          req.AgentLaunchArgs,
		CallerRef:                req.CallerRef,
		CredentialEnv:            req.CredentialEnv,
		MCPBinding:               req.MCPBinding,
		MCPRunContextPath:        req.MCPRunContextPath,
		CredentialPath:           req.CredentialPath,
		ThoughtNotifier:          req.Notifier,
	}
}

func (m *Manager) resolveRouteMeta(sessionID, requestedAgentID string) (SessionMeta, string) {
	meta, found, err := m.loadSessionMeta(sessionID)
	if err != nil || !found {
		return SessionMeta{ID: sessionID, AgentID: requestedAgentID, MirrorStatus: "pending"}, requestedAgentID
	}
	return meta, meta.AgentID
}

func (m *Manager) applyPendingHandoff(meta *SessionMeta, channelID string, log *slog.Logger, routeErr error) {
	if routeErr != nil || meta.PendingHandoff == nil {
		return
	}
	handoff := meta.PendingHandoff
	meta.LastHandoff = handoff
	m.recordWorkspaceEvent(*meta, "handoff.applied", channelID, "Applied specialist handoff", "specialist-handoff", handoffMetadata(*meta))
	meta.PendingHandoff = nil
	// Merge into the current record instead of writing back this snapshot: the
	// caller took it before the turn ran, so it can predate a newer
	// AgentSessionID written by the session queue, and writing it verbatim would
	// silently drop that remote session.
	latest, found, err := m.loadSessionMeta(meta.ID)
	if err != nil || !found {
		latest = *meta
	}
	latest.LastHandoff = handoff
	latest.PendingHandoff = nil
	if err := m.saveSessionMeta(latest); err != nil {
		log.Warn("failed to clear pending handoff", "error", err, "logical_session", meta.ID)
	}
}

// applyToolCalls executes the system tool calls an agent returned, but only the
// ones the turn advertised: `advertised` is the same list the request handed the
// agent, so a name Matrix never offered that agent cannot execute on the strength
// of the name alone. The refusal is decided and recorded where the call would run
// (`system_tools.ExecuteTool`) and surfaces here as the turn's tool output.
func (m *Manager) applyToolCalls(response string, advertised []middleware.Tool, toolCalls []middleware.ToolCall) string {
	if len(toolCalls) == 0 || m.systemTools == nil {
		return response
	}
	for _, tc := range toolCalls {
		response += "\n" + m.systemTools.ExecuteTool(advertised, tc)
	}
	return response
}

func (m *Manager) persistAgentSession(meta SessionMeta, newAgentSessionID string, metadata middleware.ConversationMetadata, routeErr error) {
	if routeErr != nil && strings.TrimSpace(newAgentSessionID) == "" {
		return
	}

	log := slog.With("component", "session_manager", "logical_session", meta.ID, "agent", meta.AgentID)
	now := time.Now().UTC()
	meta.LastSyncedAt = now
	changed := applyAgentSessionMirrorID(&meta, newAgentSessionID)
	changed = m.applyAgentSessionProtocolKind(&meta) || changed
	changed = applyAgentSessionMirrorStatus(&meta) || changed
	changed = applyAgentSessionMetadata(&meta, metadata, now) || changed
	if !changed {
		return
	}
	if err := m.indexSessionWorkspace(meta); err != nil {
		log.Warn("failed to update workspace session index", "error", err, "workspace_id", meta.WorkspaceID)
	}
	if err := m.saveSessionMeta(meta); err != nil {
		log.Warn("failed to persist updated agent session mapping", "event", "agent_session_update_failed", "error", err)
		return
	}
	log.Info("updated stored acp session mapping", "event", "agent_session_updated", "agent_session", newAgentSessionID)
}

func applyAgentSessionMirrorID(meta *SessionMeta, newAgentSessionID string) bool {
	if strings.TrimSpace(newAgentSessionID) == "" || newAgentSessionID == meta.AgentSessionID {
		return false
	}
	meta.AgentSessionID = newAgentSessionID
	return true
}

func (m *Manager) applyAgentSessionProtocolKind(meta *SessionMeta) bool {
	endpoint, err := m.resolveEndpoint(meta.AgentID)
	if err != nil {
		return false
	}
	kind := string(endpoint.Kind)
	if kind == "" || kind == meta.ProtocolKind {
		return false
	}
	meta.ProtocolKind = kind
	return true
}

func applyAgentSessionMirrorStatus(meta *SessionMeta) bool {
	if meta.MirrorStatus == "mirrored" {
		return false
	}
	meta.MirrorStatus = "mirrored"
	return true
}

func applyAgentSessionMetadata(meta *SessionMeta, metadata middleware.ConversationMetadata, fallbackUpdatedAt time.Time) bool {
	changed := setStringIfNew(&meta.RemoteTitle, metadata.Title)
	changed = setStringIfNew(&meta.RemoteStatus, metadata.Status) || changed
	changed = mergeRemoteMeta(meta, metadata.Meta) || changed
	changed = applyRemoteUpdatedAt(meta, metadata.UpdatedAt, fallbackUpdatedAt) || changed
	changed = applySessionMetadataPatch(meta, metadata.SessionPatch) || changed
	return changed
}

func setStringIfNew(target *string, value string) bool {
	if value == "" || value == *target {
		return false
	}
	*target = value
	return true
}

func mergeRemoteMeta(meta *SessionMeta, values map[string]interface{}) bool {
	if len(values) == 0 {
		return false
	}
	if meta.RemoteMeta == nil {
		meta.RemoteMeta = make(map[string]interface{}, len(values))
	}
	changed := false
	for k, v := range values {
		if existing, ok := meta.RemoteMeta[k]; !ok || !reflect.DeepEqual(existing, v) {
			meta.RemoteMeta[k] = v
			changed = true
		}
	}
	return changed
}

func applyRemoteUpdatedAt(meta *SessionMeta, updatedAt string, fallback time.Time) bool {
	if parsed, ok := parseRemoteUpdatedAt(updatedAt); ok && !parsed.Equal(meta.RemoteUpdatedAt) {
		meta.RemoteUpdatedAt = parsed
		return true
	}
	if meta.RemoteUpdatedAt.IsZero() {
		meta.RemoteUpdatedAt = fallback
		return true
	}
	return false
}

func parseRemoteUpdatedAt(value string) (time.Time, bool) {
	if strings.TrimSpace(value) == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339, value)
	return parsed, err == nil
}

func (m *Manager) saveSessionMeta(meta SessionMeta) error {
	metaData, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("failed to marshal session meta: %w", err)
	}
	return m.storage.Set(getSessionKey(meta.ID), metaData)
}

func (m *Manager) resolveEndpoint(agentID string) (middleware.ProtocolEndpoint, error) {
	if m.resolver == nil {
		return middleware.ProtocolEndpoint{}, fmt.Errorf("endpoint resolver not configured")
	}
	return m.resolver.GetAgentEndpoint(agentID)
}
