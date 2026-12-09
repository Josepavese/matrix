package runapi

import (
	"context"
	"github.com/Josepavese/matrix/internal/logic/deliverycontract"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/Josepavese/matrix/internal/logic/elicitation"
	"github.com/Josepavese/matrix/internal/logic/matrixhome"
	"github.com/Josepavese/matrix/internal/logic/memstore"
	"github.com/Josepavese/matrix/internal/logic/rundelivery"
	"github.com/Josepavese/matrix/internal/logic/runtrace"
	"github.com/Josepavese/matrix/internal/logic/workspacegrant"
	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/Josepavese/matrix/internal/providers/runpayload"
	"github.com/Josepavese/matrix/internal/providers/runsink"
)

const (
	RunPathV1             = "/v1/runs"
	RunResourcePrefixV1   = "/v1/runs/"
	EventSinksPathV1      = "/v1/event-sinks"
	ElicitationPathV1     = "/v1/elicitations"
	AgentAuthPathV1       = "/v1/agent-auth"
	AgentAuthLogoutPathV1 = "/v1/agent-auth/logout"
	WorkspaceGrantsPathV1 = "/v1/workspace-grants"
	IdempotencyKeyHeader  = "Idempotency-Key"
)

type Router interface {
	middleware.SessionRouter
}

type Server struct {
	router           Router
	apiKey           string
	defaultAgent     string
	endpointResolver middleware.AgentEndpointResolver
	storage          middleware.Storage
	runStore         *runtrace.Store
	workspaceGrants  *workspacegrant.Store
	deliveryStore    *rundelivery.Store
	sinkDelivery     *runsink.Service
	elicitations     *elicitationsHandler
	agentAuth        *agentAuthHandler
	runCancels       map[string]context.CancelFunc
	runMu            sync.Mutex
	// runAuthorityDir holds the runtime-owned run-context files mounted MCP
	// servers read at every tool call, and runAuthorityOwners names the run
	// currently authorized for each of them. One authority at a time per
	// mounted binding keeps every invocation attributable to one run.
	runAuthorityDir    string
	runAuthorityMu     sync.Mutex
	runAuthorityOwners map[string]string
	idempotencyMu      sync.Mutex
	// lastAckSweep marks the last pass that removed expired notification
	// acknowledgements. It is read and written under idempotencyMu, which the
	// acknowledgement path already holds.
	lastAckSweep time.Time
	// deliveryMu serialises settling a delivery contract. The check for an
	// existing verdict and the append of a new one are two steps, and two
	// terminal paths can reach them at once — a cancel racing a completion, for
	// instance. Without this, both pass the check and the run ends up with two
	// verdicts answering one question.
	deliveryMu sync.Mutex
}

type runRequest struct {
	Capacity               *middleware.CapacityRequest `json:"capacity,omitempty"`
	ChannelID              string                      `json:"channel_id"`
	Input                  runpayload.Input            `json:"input"`
	AgentID                string                      `json:"agent_id"`
	ModelID                string                      `json:"model_id,omitempty"`
	FallbackModelID        string                      `json:"fallback_model_id,omitempty"`
	AgentConfig            runAgentConfig              `json:"agent_config,omitempty"`
	CodexConfig            runAgentConfig              `json:"codex_config,omitempty"`
	WorkspaceID            string                      `json:"workspace_id,omitempty"`
	WorkspacePath          string                      `json:"workspace_path,omitempty"`
	WorkspacePolicy        string                      `json:"workspace_policy,omitempty"`
	ExecutionMode          string                      `json:"execution_mode,omitempty"`
	SessionPolicy          string                      `json:"session_policy,omitempty"`
	CleanupPolicy          string                      `json:"cleanup_policy,omitempty"`
	EmergencyKillSeconds   int                         `json:"emergency_kill_seconds,omitempty"`
	ActivityNoticeSeconds  int                         `json:"activity_notice_seconds,omitempty"`
	ActivityTimeoutSeconds int                         `json:"activity_timeout_seconds,omitempty"`
	Context                []runtrace.ContextRef       `json:"context,omitempty"`
	CallerRef              string                      `json:"caller_ref,omitempty"`
	// ExpectedLogicalSessionID pins the exact logical session this run must
	// dispatch into. A mismatch fails the run before any prompt, provider
	// credential or MCP mount; absent, ordinary workspace affinity applies.
	ExpectedLogicalSessionID string `json:"expected_logical_session_id,omitempty"`
	// CredentialRef binds an owner-managed credential reference to exactly
	// this run and its ACP child process. The value never enters Matrix: only
	// the delivery name and the sealed file path are held, in memory, for the
	// life of the run.
	CredentialRef *runCredentialRef `json:"credential_ref,omitempty"`
	// MCPBinding names one operator-pinned MCP tool server to mount through
	// ACP for this run. The request is a selection: no command, URL or
	// environment crosses it, because those exist only in the operator's
	// configuration.
	MCPBinding            string                      `json:"mcp_binding,omitempty"`
	SidecarCapsules       []middleware.SidecarCapsule `json:"sidecar_capsules,omitempty"`
	AdditionalDirectories []string                    `json:"additional_directories,omitempty"`
	ClientMeta            map[string]interface{}      `json:"client_meta,omitempty"`
	// DeliveryContract is what the caller requires the run to leave behind and
	// how to check it. Declared here, before the run, and recorded before
	// dispatch: a contract agreed after the work would be a contract fitted to
	// whatever the work turned out to be.
	DeliveryContract *deliverycontract.Contract `json:"delivery_contract,omitempty"`
	TracePolicy      runtrace.TracePolicy       `json:"trace_policy,omitempty"`
	agentLaunchArgs  []string
}

type runCredentialRef struct {
	Env  string `json:"env"`
	Path string `json:"path"`
}

type runAgentConfig struct {
	ModelReasoningEffort string `json:"model_reasoning_effort,omitempty"`
}

type runExecution struct {
	runID            string
	req              runRequest
	agentID          string
	emergencyTimeout time.Duration
	activityTimeout  time.Duration
	activityNotice   time.Duration
}

type runExecutionResult struct {
	output  string
	cleanup *middleware.SessionCleanupResult
	// terminal is the run record as it was left by its terminal transition. A
	// response reports this state rather than assuming the turn succeeded.
	terminal *runtrace.Run
	// routeErr is the failure routing produced, kept typed so a caller still
	// gets the provider's structured code and diagnostics instead of only the
	// run record's stored text.
	routeErr error
	// abortErr is why a cancelled run was cancelled, when the cancellation came
	// from an inactivity or deadline bound rather than from the caller.
	abortErr error
}

type eventSinkRequest struct {
	URL        string                 `json:"url"`
	EventKinds []string               `json:"event_kinds,omitempty"`
	Metadata   map[string]interface{} `json:"metadata,omitempty"`
}

func NewServer(router Router) *Server {
	storage := memstore.New()
	// The run-association files live under the Matrix home by default: a
	// runtime-owned directory outside every workspace. An unresolvable home
	// leaves it empty and binding fails closed.
	authorityDir := ""
	if home, err := matrixhome.Resolve(); err == nil {
		authorityDir = filepath.Join(home, "run-authority")
	}
	server := &Server{
		router:             router,
		defaultAgent:       "opencode",
		runCancels:         map[string]context.CancelFunc{},
		storage:            storage,
		runAuthorityDir:    authorityDir,
		runAuthorityOwners: map[string]string{},
	}
	server.deliveryStore = rundelivery.NewStore(storage)
	server.workspaceGrants = workspacegrant.NewStore(storage)
	return server.withRunStore(runtrace.NewStore(storage))
}

// WithRunAuthorityDir sets where the run-context files live. The directory is
// runtime-owned, outside every workspace, because those files state who may
// act and must not be writable by the work they authorize.
func (s *Server) WithRunAuthorityDir(dir string) *Server {
	s.runAuthorityDir = dir
	return s
}

func (s *Server) WithAPIKey(key string) *Server {
	s.apiKey = key
	return s
}

func (s *Server) WithDefaultAgent(agentID string) *Server {
	if agentID != "" {
		s.defaultAgent = agentID
	}
	return s
}

func (s *Server) WithTraceStorage(storage middleware.Storage) *Server {
	if storage != nil {
		s.storage = storage
		s.deliveryStore = rundelivery.NewStore(storage)
		s.workspaceGrants = workspacegrant.NewStore(storage)
		s.withRunStore(runtrace.NewStore(storage))
	}
	return s
}

func (s *Server) WithEndpointResolver(resolver middleware.AgentEndpointResolver) *Server {
	s.endpointResolver = resolver
	return s
}

// WithElicitationService wires the shared elicitation SSOT service. The same
// instance must also back the agents router frontend so API responses reach
// the waiting protocol handler.
func (s *Server) WithElicitationService(service *elicitation.Service) *Server {
	if service != nil {
		s.elicitations = &elicitationsHandler{service: service}
		s.subscribeElicitationWakeups(service)
	}
	return s
}

// WithAgentAuthController wires the protocol's authentication controls into the
// runtime API, so an operator or orchestrator can read an agent's advertised
// methods and ask it to log out while the daemon owns the agent clients.
func (s *Server) WithAgentAuthController(controller middleware.AgentAuthenticationController) *Server {
	if controller != nil {
		s.agentAuth = &agentAuthHandler{controller: controller}
	}
	return s
}

func (s *Server) Store() *runtrace.Store {
	return s.runStore
}

func (s *Server) DeliveryStore() *rundelivery.Store {
	return s.deliveryStore
}

func (s *Server) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc(RunPathV1, s.HandleRuns)
	mux.HandleFunc(RunResourcePrefixV1, s.HandleRunResource)
	mux.HandleFunc(EventSinksPathV1, s.HandleEventSinks)
	mux.HandleFunc(ElicitationPathV1, s.HandleElicitations)
	mux.HandleFunc(AgentAuthPathV1, s.HandleAgentAuth)
	mux.HandleFunc(AgentAuthLogoutPathV1, s.HandleAgentAuth)
	mux.HandleFunc(WorkspaceGrantsPathV1, s.HandleWorkspaceGrants)
	mux.HandleFunc(WorkspaceGrantsPathV1+"/", s.HandleWorkspaceGrants)
}

func (s *Server) withRunStore(store *runtrace.Store) *Server {
	if store != nil {
		s.runStore = store.WithEventDispatcher(s.dispatchRunEvent)
		s.sinkDelivery = runsink.NewService(s.runStore, s.deliveryStore)
	}
	return s
}
