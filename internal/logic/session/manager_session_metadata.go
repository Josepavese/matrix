package session

import (
	"context"
	"fmt"
	"strings"

	"github.com/Josepavese/matrix/internal/middleware"
)

func (m *Manager) handleSessionTitleTyped(ctx context.Context, req middleware.SessionActionRequest, lang string) (middleware.SessionActionResult, error) {
	title := strings.TrimSpace(req.Target)
	if title == "" {
		return middleware.SessionActionResult{Action: "title", Message: m.wizard.GetString(lang, "session_title_usage")}, nil
	}
	state, err := m.getChannelState(req.ChannelID)
	if err != nil {
		return middleware.SessionActionResult{}, err
	}
	if strings.TrimSpace(state.ActiveSessionID) == "" {
		return middleware.SessionActionResult{Action: "title", Message: m.wizard.GetString(lang, "session_no_active")}, nil
	}
	meta, found, err := m.loadSessionMeta(state.ActiveSessionID)
	if err != nil {
		return middleware.SessionActionResult{}, err
	}
	if !found {
		return middleware.SessionActionResult{Action: "title", Message: m.wizard.GetString(lang, "session_not_found_db")}, nil
	}
	if strings.TrimSpace(meta.AgentSessionID) == "" {
		return middleware.SessionActionResult{Action: "title", Message: m.wizard.GetString(lang, "session_title_no_remote")}, nil
	}
	titler, ok := m.router.(middleware.AgentSessionTitler)
	if !ok {
		return middleware.SessionActionResult{Action: "title", Unsupported: true, Message: m.wizard.GetString(lang, "session_title_unsupported")}, nil
	}
	stored, err := titler.SetAgentSessionTitle(ctx, meta.AgentID, meta.AgentSessionID, title)
	if err != nil {
		return middleware.SessionActionResult{}, err
	}
	meta.RemoteTitle = stored
	if err := m.saveSessionMeta(meta); err != nil {
		return middleware.SessionActionResult{}, err
	}
	return middleware.SessionActionResult{
		Action:          "title",
		Message:         fmt.Sprintf(m.wizard.GetString(lang, "session_title_set"), stored),
		ActiveSessionID: meta.ID,
		Session:         m.toSessionEntry(meta, true),
	}, nil
}

func (m *Manager) handleSessionOptionsTyped(ctx context.Context, req middleware.SessionActionRequest, lang string) (middleware.SessionActionResult, error) {
	target := m.resolveSessionOptionsTarget(req)
	if target.workspace == "" {
		return middleware.SessionActionResult{Action: "options", Message: m.wizard.GetString(lang, "session_options_workspace_required")}, nil
	}
	reader, ok := m.router.(middleware.AgentSessionOptionReader)
	if !ok {
		return middleware.SessionActionResult{Action: "options", Unsupported: true, Message: m.wizard.GetString(lang, "session_options_unsupported")}, nil
	}
	snapshot, err := reader.AgentSessionOptions(ctx, target.agentID, target.workspace, middleware.SessionOptionsRequest{
		WorkspacePath:         target.workspace,
		AdditionalDirectories: append([]string(nil), req.AdditionalDirectories...),
		RemoteSessionID:       target.remoteID,
	})
	if err != nil {
		return middleware.SessionActionResult{}, err
	}
	return middleware.SessionActionResult{
		Action:         "options",
		Message:        formatSessionOptionsSnapshot(snapshot),
		SessionOptions: snapshot,
	}, nil
}

type sessionOptionsTarget struct {
	agentID, workspace, remoteID string
}

func (m *Manager) resolveSessionOptionsTarget(req middleware.SessionActionRequest) sessionOptionsTarget {
	target := sessionOptionsTarget{
		agentID:   strings.TrimSpace(req.AgentID),
		workspace: strings.TrimSpace(req.WorkspacePath),
	}
	if target.agentID == "" {
		target.agentID = strings.TrimSpace(req.Target)
	}
	if state, err := m.getChannelState(req.ChannelID); err == nil && strings.TrimSpace(state.ActiveSessionID) != "" {
		if meta, found, loadErr := m.loadSessionMeta(state.ActiveSessionID); loadErr == nil && found {
			if target.agentID == "" || target.agentID == meta.AgentID {
				target.agentID = meta.AgentID
				target.remoteID = meta.AgentSessionID
				if target.workspace == "" {
					target.workspace = meta.WorkspacePath
				}
			}
		}
	}
	if target.agentID == "" {
		target.agentID = m.defaultAgent
	}
	return target
}

func formatSessionOptionsSnapshot(snapshot *middleware.SessionOptionsSnapshot) string {
	if snapshot == nil || (snapshot.Modes == nil && len(snapshot.ConfigOptions) == 0) {
		return "Provider reported no session options."
	}
	lines := make([]string, 0, len(snapshot.ConfigOptions)+1)
	if snapshot.Modes != nil {
		lines = append(lines, fmt.Sprintf("Mode: %s (%d available)", snapshot.Modes.CurrentModeID, len(snapshot.Modes.AvailableModes)))
	}
	for _, option := range snapshot.ConfigOptions {
		name := option.Name
		if name == "" {
			name = option.ID
		}
		value := option.Current
		lines = append(lines, fmt.Sprintf("%s: %s", name, value))
	}
	return strings.Join(lines, "\n")
}
