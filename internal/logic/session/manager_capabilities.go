package session

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Josepavese/matrix/internal/middleware"
)

func (m *Manager) handleSessionCapabilitiesTyped(ctx context.Context, req middleware.SessionActionRequest) (middleware.SessionActionResult, error) {
	agentID, err := m.resolveActionAgentID(req)
	if err != nil {
		return middleware.SessionActionResult{}, err
	}
	reporter, ok := m.router.(middleware.AgentCapabilityReporter)
	if !ok {
		return middleware.SessionActionResult{
			Action:      "capabilities",
			Message:     "Provider capability report is not available.",
			Unsupported: true,
		}, nil
	}
	report, err := m.agentCapabilities(ctx, reporter, agentID, m.capabilityWorkspace(req, agentID))
	if err != nil {
		if isAgentNotFound(err) {
			return agentNotFoundCapabilitiesResult(agentID), nil
		}
		return middleware.SessionActionResult{}, err
	}
	return middleware.SessionActionResult{
		Action:       "capabilities",
		Message:      "Provider capabilities loaded.",
		Capabilities: &report,
	}, nil
}

func (m *Manager) agentCapabilities(ctx context.Context, reporter middleware.AgentCapabilityReporter, agentID, workspacePath string) (middleware.ProviderCapabilityReport, error) {
	if scoped, ok := m.router.(middleware.AgentWorkspaceCapabilityReporter); ok {
		return scoped.AgentCapabilitiesForWorkspace(ctx, agentID, workspacePath)
	}
	return reporter.AgentCapabilities(ctx, agentID)
}

func (m *Manager) capabilityWorkspace(req middleware.SessionActionRequest, agentID string) string {
	if strings.TrimSpace(req.WorkspacePath) != "" || strings.TrimSpace(req.WorkspaceID) != "" {
		_, path, err := m.resolveWorkspaceHint(req.WorkspaceID, req.WorkspacePath)
		if err == nil {
			return path
		}
		return strings.TrimSpace(req.WorkspacePath)
	}
	state, err := m.getChannelState(req.ChannelID)
	if err != nil || strings.TrimSpace(state.ActiveSessionID) == "" {
		return ""
	}
	meta, found, err := m.loadSessionMeta(state.ActiveSessionID)
	if err != nil || !found || strings.TrimSpace(meta.AgentID) != agentID {
		return ""
	}
	return strings.TrimSpace(meta.WorkspacePath)
}

func (m *Manager) handleSessionReconcileTyped(ctx context.Context, _ middleware.SessionActionRequest) (middleware.SessionActionResult, error) {
	reconciler, ok := m.router.(middleware.AgentClientReconciler)
	if !ok {
		return middleware.SessionActionResult{
			Action:      "reconcile",
			Message:     "Agent client reconcile is not available.",
			Unsupported: true,
		}, nil
	}
	active, err := m.activeAgentClientRefs()
	if err != nil {
		return middleware.SessionActionResult{}, err
	}
	result, err := reconciler.ReconcileAgentClients(ctx, active)
	if err != nil {
		return middleware.SessionActionResult{}, err
	}
	return middleware.SessionActionResult{
		Action:    "reconcile",
		Message:   fmt.Sprintf("Reconciled agent clients: reaped=%d retained=%d", len(result.Reaped), len(result.Retained)),
		Reconcile: &result,
	}, nil
}

func (m *Manager) resolveActionAgentID(req middleware.SessionActionRequest) (string, error) {
	if target := strings.TrimSpace(req.Target); target != "" {
		return target, nil
	}
	state, err := m.getChannelState(req.ChannelID)
	if err != nil {
		return "", err
	}
	meta, found, err := m.loadSessionMeta(state.ActiveSessionID)
	if err != nil {
		return "", err
	}
	if found && strings.TrimSpace(meta.AgentID) != "" {
		return meta.AgentID, nil
	}
	if strings.TrimSpace(m.defaultAgent) != "" {
		return m.defaultAgent, nil
	}
	return "", fmt.Errorf("agent id is required")
}

func (m *Manager) resolveActionSession(req middleware.SessionActionRequest) (SessionMeta, error) {
	targetID := strings.TrimSpace(req.Target)
	state, err := m.getChannelState(req.ChannelID)
	if err != nil {
		return SessionMeta{}, err
	}
	if targetID == "" {
		targetID = state.ActiveSessionID
	}
	metas, err := m.loadSessionMetas(state.History)
	if err != nil {
		return SessionMeta{}, err
	}
	if resolved := resolveSessionTarget(targetID, state, metas); resolved != "" {
		targetID = resolved
	}
	meta, found, err := m.loadSessionMeta(targetID)
	if err != nil {
		return SessionMeta{}, err
	}
	if !found {
		return SessionMeta{}, fmt.Errorf("session %s not found", targetID)
	}
	return meta, nil
}

func (m *Manager) activeAgentClientRefs() ([]middleware.AgentClientRef, error) {
	keys, err := m.storage.List("session.meta.")
	if err != nil {
		return nil, err
	}
	seen := map[string]middleware.AgentClientRef{}
	out := []middleware.AgentClientRef{}
	for _, key := range keys {
		id := strings.TrimPrefix(key, "session.meta.")
		meta, found, err := m.loadSessionMeta(id)
		if err != nil || !found {
			continue
		}
		agentID := strings.TrimSpace(meta.AgentID)
		remoteSessionID := strings.TrimSpace(meta.AgentSessionID)
		if agentID == "" || remoteSessionID == "" {
			continue
		}
		workspacePath := strings.TrimSpace(meta.WorkspacePath)
		dedupePath := workspacePath
		if dedupePath != "" {
			dedupePath = cleanSessionWorkspacePath(dedupePath)
		}
		// The remote session id is part of the identity on purpose: two live
		// sessions for the same agent and workspace are distinct owners of
		// distinct provider clients, and collapsing them here would let
		// reconcile close the client of the session that was dropped.
		dedupe := agentID + "\x00" + dedupePath + "\x00" + remoteSessionID
		ref := middleware.AgentClientRef{
			LogicalSessionID: strings.TrimSpace(meta.ID),
			RemoteSessionID:  remoteSessionID,
			AgentID:          agentID,
			ProtocolKind:     strings.TrimSpace(meta.ProtocolKind),
			WorkspaceID:      strings.TrimSpace(meta.WorkspaceID),
			WorkspacePath:    workspacePath,
		}
		if _, ok := seen[dedupe]; ok {
			continue
		}
		seen[dedupe] = ref
		out = append(out, ref)
	}
	return out, nil
}

func isAgentNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, middleware.ErrAgentNotFound) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found in registry") ||
		strings.Contains(msg, "configuration not found in registry") ||
		strings.Contains(msg, "agent not found")
}

func agentNotFoundCapabilitiesResult(agentID string) middleware.SessionActionResult {
	return middleware.SessionActionResult{
		Action:      "capabilities",
		Message:     "Agent id is not registered.",
		Unsupported: true,
		Error: &middleware.SessionActionError{
			Code:    "agent_not_found",
			Message: "agent id is not registered",
			Target:  agentID,
		},
		Capabilities: &middleware.ProviderCapabilityReport{
			AgentID: agentID,
		},
	}
}
