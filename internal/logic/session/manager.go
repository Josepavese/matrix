package session

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strings"
	"sync"
	"time"

	"github.com/Josepavese/matrix/internal/logic/admission"
	"github.com/Josepavese/matrix/internal/logic/onboarding"
	"github.com/Josepavese/matrix/internal/logic/sessionqueue"
	"github.com/Josepavese/matrix/internal/logic/system_tools"
	"github.com/Josepavese/matrix/internal/logic/workspace"
	"github.com/Josepavese/matrix/internal/middleware"
)

// SessionMeta stores metadata for an active agent session in the SSOT vault.
type SessionMeta struct {
	ID                    string                    `json:"id"`
	AgentSessionID        string                    `json:"agent_session_id"`
	StrictRemote          bool                      `json:"strict_remote,omitempty"`
	CreatedAt             time.Time                 `json:"created_at"`
	AgentID               string                    `json:"agent_id"`
	Status                string                    `json:"status"`
	Alias                 string                    `json:"alias,omitempty"`
	ProtocolKind          string                    `json:"protocol_kind,omitempty"`
	MirrorStatus          string                    `json:"mirror_status,omitempty"`
	RemoteTitle           string                    `json:"remote_title,omitempty"`
	RemoteStatus          string                    `json:"remote_status,omitempty"`
	RemoteMeta            map[string]interface{}    `json:"remote_meta,omitempty"`
	RemoteUpdatedAt       time.Time                 `json:"remote_updated_at,omitempty"`
	LastSyncedAt          time.Time                 `json:"last_synced_at,omitempty"`
	WorkspaceID           string                    `json:"workspace_id,omitempty"`
	WorkspacePath         string                    `json:"workspace_path,omitempty"`
	AdditionalDirectories []string                  `json:"additional_directories,omitempty"`
	WorkspaceBranch       string                    `json:"workspace_branch,omitempty"`
	WorkspaceRole         string                    `json:"workspace_role,omitempty"`
	WorkspaceBoundAt      time.Time                 `json:"workspace_bound_at,omitempty"`
	Mode                  string                    `json:"mode,omitempty"`
	Ephemeral             bool                      `json:"ephemeral,omitempty"`
	CleanupPolicy         string                    `json:"cleanup_policy,omitempty"`
	OwnerRunID            string                    `json:"owner_run_id,omitempty"`
	ParentSessionID       string                    `json:"parent_session_id,omitempty"`
	ParentRemoteID        string                    `json:"parent_remote_id,omitempty"`
	PendingHandoff        *middleware.HandoffPacket `json:"pending_handoff,omitempty"`
	LastHandoff           *middleware.HandoffPacket `json:"last_handoff,omitempty"`
}

// ChannelState tracks the active session and the history constraint to a channel.
type ChannelState struct {
	ActiveSessionID      string   `json:"active"`
	History              []string `json:"history"`
	PreferredWorkspaceID string   `json:"preferred_workspace_id,omitempty"`
	LastWorkspaceID      string   `json:"last_workspace_id,omitempty"`
}

// Manager handles routing between physical channels (e.g. telegram_123456789)
// and logical SessionIDs using the SSOT Vault.
type Manager struct {
	admission   *admission.Manager
	capacity    middleware.Capacity
	storage     middleware.Storage
	router      middleware.AgentRouter
	wizard      *onboarding.Wizard
	systemTools *system_tools.Handler
	resolver    middleware.AgentEndpointResolver
	commands    *commandInterpreter

	// defaultAgent is the agent used for new sessions when none specified.
	defaultAgent string
	// actionAgent is the agent used for /action (meta-agent) routing.
	actionAgent string

	queues   map[string]*sessionqueue.OrderedMerge
	queuesMu sync.Mutex

	// channelLocks serialise the read-modify-write of one channel's state, so
	// two concurrent first messages on a channel cannot both create a session
	// and leave one of them unreferenced. Striped, so it cannot grow with the
	// number of channels.
	channelLocks [channelLockStripes]sync.Mutex
}

// channelLockStripes is the number of stripes guarding channel state.
const channelLockStripes = 64

// lockChannel takes the lock guarding one channel's state and returns its
// release function.
func (m *Manager) lockChannel(channelID string) func() {
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(strings.TrimSpace(channelID)))
	lock := &m.channelLocks[hash.Sum32()%channelLockStripes]
	lock.Lock()
	return lock.Unlock
}

const defaultAgentID = "opencode"
const defaultActionAgentID = "gemini"

// NewManager creates a new Session Router logic instance.
// defaultAgent and actionAgent default to "opencode" and "gemini" respectively.
func NewManager(s middleware.Storage, router middleware.AgentRouter, w *onboarding.Wizard, st *system_tools.Handler) *Manager {
	manager := &Manager{
		storage:      s,
		router:       router,
		wizard:       w,
		systemTools:  st,
		defaultAgent: defaultAgentID,
		actionAgent:  defaultActionAgentID,
		queues:       make(map[string]*sessionqueue.OrderedMerge),
	}
	manager.commands = newCommandInterpreter(manager)
	return manager
}

// SetDefaultAgent overrides the default agent for new sessions.
func (m *Manager) SetDefaultAgent(agentID string) {
	m.defaultAgent = agentID
}

// SetActionAgent overrides the agent used for /action routing.
func (m *Manager) SetActionAgent(agentID string) {
	m.actionAgent = agentID
}

// SetEndpointResolver configures the endpoint resolver used to mirror remote protocol metadata.
func (m *Manager) SetEndpointResolver(resolver middleware.AgentEndpointResolver) {
	m.resolver = resolver
}

// HandleMessage adapts the session manager to the neutral channel runtime.
func (m *Manager) HandleMessage(ctx context.Context, msg middleware.ChannelMessage) (middleware.ChannelResponse, error) {
	agentID := msg.DefaultAgentID
	if strings.TrimSpace(agentID) == "" {
		agentID = m.defaultAgent
	}
	output, err := m.RouteConversation(ctx, middleware.ConversationRequest{
		ChannelID:             msg.ChannelID,
		AgentID:               agentID,
		WorkspaceID:           msg.WorkspaceID,
		WorkspacePath:         msg.WorkspacePath,
		Input:                 msg.Input,
		SidecarCapsules:       msg.SidecarCapsules,
		AdditionalDirectories: msg.AdditionalDirectories,
		Notifier:              msg.Notifier,
	})
	if err != nil {
		return middleware.ChannelResponse{}, err
	}
	return middleware.ChannelResponse{Output: output}, nil
}

// HandleSessionAction executes a typed session lifecycle action without requiring
// callers to synthesize slash-commands.
func (m *Manager) HandleSessionAction(ctx context.Context, channelID, action, target string) (string, error) {
	result, err := m.HandleSessionActionTyped(ctx, middleware.SessionActionRequest{
		ChannelID: channelID,
		Action:    action,
		Target:    target,
	})
	if err != nil {
		return "", err
	}
	return m.renderSessionAction(result, m.wizard.GetLanguage(channelID)), nil
}

// HandleWorkspaceAction executes a typed workspace action and renders it for chat-style channels.
func (m *Manager) HandleWorkspaceAction(ctx context.Context, channelID, action, target string) (string, error) {
	result, err := m.HandleWorkspaceActionTyped(ctx, middleware.WorkspaceActionRequest{
		ChannelID: channelID,
		Action:    action,
		Target:    target,
	})
	if err != nil {
		return "", err
	}
	return result.Message, nil
}

// HandleWorkspaceRead executes a typed workspace read and renders it for chat-style channels.
func (m *Manager) HandleWorkspaceRead(ctx context.Context, channelID, action, workspaceID string, limit int) (string, error) {
	result, err := m.HandleWorkspaceReadTyped(ctx, middleware.WorkspaceReadRequest{
		ChannelID:   channelID,
		Action:      action,
		WorkspaceID: workspaceID,
		Limit:       limit,
	})
	if err != nil {
		return "", err
	}
	return result.Message, nil
}

// HandleIntent executes a typed high-level operator intent and renders it for chat-style channels.
func (m *Manager) HandleIntent(ctx context.Context, channelID, intent, target string) (string, error) {
	result, err := m.HandleIntentTyped(ctx, middleware.IntentActionRequest{
		ChannelID: channelID,
		Intent:    intent,
		Target:    target,
	})
	if err != nil {
		return "", err
	}
	return result.Message, nil
}

// HandleSessionActionTyped executes a typed session lifecycle action using the shared core semantics.
func (m *Manager) HandleSessionActionTyped(ctx context.Context, req middleware.SessionActionRequest) (middleware.SessionActionResult, error) {
	lang := m.wizard.GetLanguage(req.ChannelID)
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "title" {
		return m.handleSessionTitleTyped(ctx, req, lang)
	}
	if action == "options" {
		return m.handleSessionOptionsTyped(ctx, req, lang)
	}
	result, handled, err := m.handleSessionCoreAction(ctx, req, lang, action)
	if handled || err != nil {
		return result, err
	}
	return m.handleSessionProviderAction(ctx, req, action)
}

func (m *Manager) handleSessionCoreAction(ctx context.Context, req middleware.SessionActionRequest, lang, action string) (middleware.SessionActionResult, bool, error) {
	switch action {
	case "cancel":
		result, err := m.handleSessionCancelTyped(ctx, req.ChannelID, lang, req.Target)
		return result, true, err
	case "delete":
		result, err := m.handleSessionDeleteTyped(ctx, sessionCleanupRequest{
			ChannelID:        req.ChannelID,
			Lang:             lang,
			Target:           req.Target,
			CleanupPolicy:    req.CleanupPolicy,
			ForceForgetLocal: req.ForceForgetLocal,
		})
		return result, true, err
	case "cleanup":
		result, err := m.handleSessionCleanupTyped(ctx, sessionCleanupRequest{
			ChannelID:        req.ChannelID,
			Lang:             lang,
			Target:           req.Target,
			CleanupPolicy:    req.CleanupPolicy,
			ForceForgetLocal: req.ForceForgetLocal,
		})
		return result, true, err
	case "switch":
		result, err := m.handleSessionSwitchTyped(ctx, req.ChannelID, lang, req.Target)
		return result, true, err
	case "import":
		result, err := m.handleSessionImportTyped(ctx, req)
		return result, true, classifyImportFailure(err)
	case "list":
		result, err := m.handleSessionListTyped(ctx, req, lang)
		return result, true, err
	case "status":
		result, err := m.handleSessionStatusTyped(req.ChannelID, lang, req.WorkspaceID)
		return result, true, err
	case "new":
		result, err := m.handleSessionNewTyped(newSessionRequest{
			ChannelID:     req.ChannelID,
			Lang:          lang,
			AgentID:       req.Target,
			OwnerRunID:    req.OwnerRunID,
			WorkspaceID:   req.WorkspaceID,
			WorkspacePath: req.WorkspacePath,
			Ephemeral:     req.Ephemeral,
			CleanupPolicy: req.CleanupPolicy,
		})
		return result, true, err
	case "name":
		result, err := m.handleSessionNameTyped(req.ChannelID, lang, req.Target)
		return result, true, err
	default:
		return middleware.SessionActionResult{}, false, nil
	}
}

func (m *Manager) handleSessionProviderAction(ctx context.Context, req middleware.SessionActionRequest, action string) (middleware.SessionActionResult, error) {
	switch action {
	case "capabilities", "capability", "providers":
		return m.handleSessionCapabilitiesTyped(ctx, req)
	case "fork":
		return m.handleSessionForkTyped(ctx, req)
	case "fork_status", "fork-status", "forkstatus":
		return m.handleSessionForkStatusTyped(req)
	case "reconcile":
		return m.handleSessionReconcileTyped(ctx, req)
	default:
		return middleware.SessionActionResult{}, fmt.Errorf("unsupported session action: %s", req.Action)
	}
}

// HandleWorkspaceActionTyped executes a typed workspace control action using the shared core semantics.
func (m *Manager) HandleWorkspaceActionTyped(ctx context.Context, req middleware.WorkspaceActionRequest) (middleware.WorkspaceActionResult, error) {
	lang := m.wizard.GetLanguage(req.ChannelID)
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "list":
		return m.handleWorkspaceListTyped(req.ChannelID, lang)
	case "status":
		return m.handleWorkspaceStatusTyped(req.ChannelID, lang)
	case "snapshot":
		return m.handleWorkspaceSnapshotTyped(req.ChannelID, lang, req.Target)
	case "switch":
		return m.handleWorkspaceSwitchTyped(ctx, req.ChannelID, lang, req.Target)
	case "bind":
		return m.handleWorkspaceBindTyped(req.ChannelID, lang, req.Target)
	default:
		return middleware.WorkspaceActionResult{}, fmt.Errorf("unsupported workspace action: %s", req.Action)
	}
}

// HandleWorkspaceReadTyped executes a typed workspace read using the shared core semantics.
func (m *Manager) HandleWorkspaceReadTyped(ctx context.Context, req middleware.WorkspaceReadRequest) (middleware.WorkspaceReadResult, error) {
	lang := m.wizard.GetLanguage(req.ChannelID)
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "state":
		return m.handleWorkspaceStateReadTyped(ctx, req.ChannelID, lang, req.WorkspaceID)
	case "timeline":
		return m.handleWorkspaceTimelineReadTyped(ctx, req.ChannelID, lang, req.WorkspaceID, req.Limit)
	case "decisions":
		return m.handleWorkspaceDecisionsReadTyped(ctx, req.ChannelID, lang, req.WorkspaceID, req.Limit)
	case "memory":
		return m.handleWorkspaceMemoryReadTyped(ctx, req.ChannelID, lang, req.WorkspaceID, req.Limit)
	case "snapshots":
		return m.handleWorkspaceSnapshotsReadTyped(ctx, req.ChannelID, lang, req.WorkspaceID, req.Limit)
	default:
		return middleware.WorkspaceReadResult{}, fmt.Errorf("unsupported workspace read action: %s", req.Action)
	}
}

// HandleIntentTyped executes a typed high-level operator intent using the shared core semantics.
func (m *Manager) HandleIntentTyped(ctx context.Context, req middleware.IntentActionRequest) (middleware.IntentActionResult, error) {
	lang := m.wizard.GetLanguage(req.ChannelID)
	switch strings.ToLower(strings.TrimSpace(req.Intent)) {
	case "continue":
		return m.handleContinueIntentTyped(req.ChannelID, lang)
	case "resume":
		return m.handleResumeIntentTyped(ctx, req.ChannelID, lang, req.Target)
	case "review":
		return m.handleReviewIntentTyped(ctx, req.ChannelID, lang, req.Target)
	case "explain":
		return m.handleExplainModeTyped(ctx, req.ChannelID, lang, req.Target)
	case "triage":
		return m.handleTriageModeTyped(ctx, req.ChannelID, lang, req.Target)
	case "handoff":
		return m.handleHandoffIntentTyped(ctx, req.ChannelID, lang, req.WorkspaceID, req.AgentID, req.Target, req.Note)
	default:
		return middleware.IntentActionResult{}, fmt.Errorf("unsupported intent: %s", req.Intent)
	}
}

// getOrCreateQueue lazily creates an OrderedMerge per channelID.
// The onFlush callback persists the agent session mapping in order.
func (m *Manager) getOrCreateQueue(channelID string) *sessionqueue.OrderedMerge {
	m.queuesMu.Lock()
	defer m.queuesMu.Unlock()

	if q, ok := m.queues[channelID]; ok {
		return q
	}

	q := sessionqueue.New(func(_ int, result sessionqueue.RouteResult) {
		if result.Err != nil && strings.TrimSpace(result.AgentSessionID) == "" {
			return
		}
		sessionID := strings.TrimSpace(result.LogicalSessionID)
		if sessionID == "" {
			state, err := m.getChannelState(channelID)
			if err != nil {
				return
			}
			sessionID = state.ActiveSessionID
		}
		meta, found, err := m.loadSessionMeta(sessionID)
		if err != nil || !found {
			return
		}
		m.persistAgentSession(meta, result.AgentSessionID, result.Metadata, result.Err)
	})
	m.queues[channelID] = q
	return q
}

// getSessionKey returns the vault key for a SessionID metadata.
func getSessionKey(sessionID string) string { return "session.meta." + sessionID }

// getChannelKey returns the vault key for a ChannelID mapping.
func getChannelKey(channelID string) string { return "session.channel." + channelID }

// getChannelState returns the current ChannelState.
func (m *Manager) getChannelState(channelID string) (ChannelState, error) {
	channelKey := getChannelKey(channelID)
	data, err := m.storage.Get(channelKey)
	var state ChannelState
	if err != nil || len(data) == 0 {
		return state, err
	}
	return state, json.Unmarshal(data, &state)
}

func historyPush(history []string, newID string) []string {
	filtered := make([]string, 0, len(history))
	for _, id := range history {
		if id != newID {
			filtered = append(filtered, id)
		}
	}
	res := append([]string{newID}, filtered...)
	if len(res) > 10 {
		res = res[:10]
	}
	return res
}

// updateChannelState updates the channel's mapped active session and pushes it to history.
func (m *Manager) updateChannelState(channelID, activeSessionID string) error {
	unlock := m.lockChannel(channelID)
	defer unlock()
	return m.updateChannelStateLocked(channelID, activeSessionID)
}

// updateChannelStateLocked is updateChannelState for callers that already hold
// the channel lock.
func (m *Manager) updateChannelStateLocked(channelID, activeSessionID string) error {
	state, err := m.getChannelState(channelID)
	if err != nil {
		return err
	}
	state.ActiveSessionID = activeSessionID
	state.History = historyPush(state.History, activeSessionID)
	newStateData, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("failed to marshal channel state: %w", err)
	}
	return m.storage.Set(getChannelKey(channelID), newStateData)
}

func (m *Manager) updateChannelWorkspaceState(channelID, workspaceID string) error {
	if strings.TrimSpace(workspaceID) == "" {
		return nil
	}
	unlock := m.lockChannel(channelID)
	defer unlock()
	return m.updateChannelWorkspaceStateLocked(channelID, workspaceID)
}

// updateChannelWorkspaceStateLocked is updateChannelWorkspaceState for callers
// that already hold the channel lock.
func (m *Manager) updateChannelWorkspaceStateLocked(channelID, workspaceID string) error {
	if strings.TrimSpace(workspaceID) == "" {
		return nil
	}
	state, err := m.getChannelState(channelID)
	if err != nil {
		return err
	}
	state.PreferredWorkspaceID = workspaceID
	state.LastWorkspaceID = workspaceID
	newStateData, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("failed to marshal channel state: %w", err)
	}
	if err := m.storage.Set(getChannelKey(channelID), newStateData); err != nil {
		return err
	}
	return workspace.UpdateChannelIndex(m.storage, workspaceID, channelID)
}

// GetOrCreateSession retrieves the active SessionID for a given channel,
// or creates a new one if it doesn't exist, assigning it to the targetAgent.
func (m *Manager) GetOrCreateSession(channelID, targetAgent string) (string, error) {
	// The check and the creation must be atomic per channel: otherwise two
	// concurrent first messages both observe an empty state and both create a
	// session, and the second write makes the first session unreachable.
	unlock := m.lockChannel(channelID)
	defer unlock()
	state, err := m.getChannelState(channelID)
	if err == nil && state.ActiveSessionID != "" {
		return state.ActiveSessionID, nil
	}
	return m.forceNewSessionWithWorkspacePolicyLocked(newSessionPolicyRequest{
		ChannelID:   channelID,
		TargetAgent: targetAgent,
	})
}

// AttachChannel forcefully maps an existing channel to a specific session ID.
func (m *Manager) AttachChannel(channelID, sessionID string) error {
	data, err := m.storage.Get(getSessionKey(sessionID))
	if err != nil {
		return fmt.Errorf("storage error reading session: %w", err)
	}
	if len(data) == 0 {
		return fmt.Errorf("session %s not found", sessionID)
	}

	if err := m.updateChannelState(channelID, sessionID); err != nil {
		return fmt.Errorf("failed to store channel mapping: %w", err)
	}
	return nil
}

// InspectSession returns the stored session metadata for operator surfaces such as the CLI.
func (m *Manager) InspectSession(sessionID string) (SessionMeta, bool, error) {
	return m.loadSessionMeta(sessionID)
}

// HandleAuthCallback processes an OAuth callback from an external auth provider.
func (m *Manager) HandleAuthCallback(channelID, provider, code string) (string, error) {
	return m.wizard.HandleAuthCallback(channelID, provider, code)
}
