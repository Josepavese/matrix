package middleware

import "context"

// ConversationSessionControl is an optional interface implemented by protocol clients
// that can enumerate, import or delete/cancel remote sessions/tasks.
type ConversationSessionControl interface {
	SessionCapabilities() ConversationSessionCapabilities
	ListRemoteSessions(ctx context.Context) ([]RemoteSessionInfo, error)
	GetRemoteSession(ctx context.Context, remoteSessionID string) (RemoteSessionInfo, error)
	CancelRemoteSession(ctx context.Context, remoteSessionID string) error
	CloseRemoteSession(ctx context.Context, remoteSessionID string) error
	DeleteRemoteSession(ctx context.Context, remoteSessionID string) error
}

// ConversationSessionTitler is implemented by protocol clients whose agent
// advertises the stable session title surface. It returns the stored title the
// provider accepted, which may be normalized.
type ConversationSessionTitler interface {
	SetRemoteSessionTitle(ctx context.Context, remoteSessionID, title string) (string, error)
}

// SessionOptionsRequest asks what configuration a new session would start with.
// It is a read-only snapshot: it never creates, resumes or mutates a session.
type SessionOptionsRequest struct {
	WorkspacePath         string
	AdditionalDirectories []string
	RemoteSessionID       string
}

// SessionOptionsSnapshot is the protocol-neutral option query result.
type SessionOptionsSnapshot struct {
	Modes         *SessionModeState `json:"modes,omitempty"`
	ConfigOptions []ConfigOption    `json:"config_options,omitempty"`
}

// ConversationSessionOptionReader is implemented by protocol clients whose
// agent advertises the stable session option query surface.
type ConversationSessionOptionReader interface {
	SessionOptions(ctx context.Context, req SessionOptionsRequest) (*SessionOptionsSnapshot, error)
}

// AgentSessionTitler is an optional router capability for the stable session
// title surface. It returns the title the provider stored.
type AgentSessionTitler interface {
	SetAgentSessionTitle(ctx context.Context, agentID, remoteSessionID, title string) (string, error)
}

// AgentSessionOptionReader is an optional router capability for querying the
// session options snapshot without creating or resuming a session.
type AgentSessionOptionReader interface {
	AgentSessionOptions(ctx context.Context, agentID, workspacePath string, req SessionOptionsRequest) (*SessionOptionsSnapshot, error)
}

// AgentWorkspaceCapabilityReporter extends capability reporting with the
// workspace admitted for execution. A cold capability probe uses it instead of
// the daemon's default cwd, so a sandboxed provider is not launched with its
// state directory and workspace overlapping.
type AgentWorkspaceCapabilityReporter interface {
	AgentCapabilityReporter
	AgentCapabilitiesForWorkspace(ctx context.Context, agentID, workspacePath string) (ProviderCapabilityReport, error)
}
