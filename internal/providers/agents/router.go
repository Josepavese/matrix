package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Josepavese/matrix/internal/logic/agentlaunch"
	"github.com/Josepavese/matrix/internal/logic/logredact"
	"github.com/Josepavese/matrix/internal/logic/runconfig"
	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/Josepavese/matrix/internal/providers/a2aclient"
	"github.com/Josepavese/matrix/pkg/zedacp"
)

// ----------------------------------------------------------------------------
// Router — persistent ACP client pool with proactive health checking
//
// Architecture:
//
//   Matrix (this router) maintains a pool of ACPClient instances keyed by
//   agentID. Each client wraps a long-lived transport (stdio process, WebSocket,
//   unix socket). The ACP spec models agents as long-running sub-processes (like
//   LSP servers) that stay alive between prompt turns.
//
//   To avoid cold-start latency (spawn + initialize + session/new ≈ 10-30s plus
//   LLM warm-up), the router keeps clients alive across messages. A background
//   health-check goroutine detects dead clients and proactively reconnects so
//   the next user message finds a warm, ready client.
//
//   Lifecycle:
//     1. First message for agentID → spawn process, initialize, cache client
//     2. Subsequent messages → reuse cached client (no cold start)
//     3. If transport dies (EOF, crash) → readLoop exits, client marked dead
//     4. Health checker detects dead client → evicts and pre-warms a new one
//     5. Next message arrives → warm client ready, ~20s instead of ~2min
//
// ----------------------------------------------------------------------------

// healthCheckInterval is how often the background goroutine scans for dead clients.
const healthCheckInterval = 30 * time.Second
const clientReapTombstoneTTL = 5 * time.Minute

// Router implements middleware.AgentRouter using protocol-specific adapters behind
// a protocol-neutral boundary.
type Router struct {
	resolver middleware.AgentEndpointResolver

	mu           sync.RWMutex
	clients      map[string]middleware.ConversationClient
	factory      map[middleware.ProtocolKind]middleware.ConversationFactory
	clientCtx    context.Context
	clientCancel context.CancelFunc
	draining     map[string][]middleware.ConversationClient

	// Tombstones preserve short-lived OS/process cleanup proof when a dead
	// stdio client is evicted by keepalive before strict session cleanup runs.
	clientTombstones map[string]agentClientTombstone

	// elicitation is the neutral frontend port for agent-initiated
	// elicitations; nil keeps the capability unadvertised.
	elicitation middleware.ElicitationFrontend

	// terminalAuth is the operator opt-in for ACP v2 terminal authentication.
	// False keeps capabilities.auth.terminal unadvertised, which is the default
	// because advertising it changes what a real agent offers.
	terminalAuth bool

	// trustMode returns true when auto-approve is enabled.
	// When false, permission requests from agents are denied.
	// If nil, defaults to false (trust mode off).
	trustMode func() bool

	// terminalLaunchers is the owner-pinned allowlist for governed terminal
	// launchers when trust mode is disabled.
	terminalLaunchers middleware.TerminalLauncherPolicy
	// mcpBindings are the operator-pinned MCP tool server definitions a run
	// may select by name; nothing outside this map ever mounts.
	mcpBindings map[string]runconfig.MCPBinding
	// credentialEnvPolicy is the owner's pin of delivery names that may carry
	// a run-bound credential reference into an ACP child. Empty denies all.
	credentialEnvPolicy middleware.CredentialEnvPolicy

	// fs and cwd enable fs/* ACP methods (agent reads/writes files via protocol).
	fs  middleware.FS
	cwd string

	// proc enables terminal/* ACP methods (agent executes commands).
	proc middleware.Process

	// keepaliveCtx/keepaliveCancel control the background health-check goroutine.
	// The context is derived from the one passed to StartKeepalive, which should
	// be the daemon's top-level signal context (lives until SIGINT/SIGTERM).
	keepAliveCtx    context.Context
	keepAliveCancel context.CancelFunc
}

// NewRouter creates a new agent Router with the given endpoint resolver.
func NewRouter(resolver middleware.AgentEndpointResolver) *Router {
	clientCtx, clientCancel := context.WithCancel(context.Background())
	return &Router{
		resolver:         resolver,
		clients:          make(map[string]middleware.ConversationClient),
		draining:         make(map[string][]middleware.ConversationClient),
		clientCtx:        clientCtx,
		clientCancel:     clientCancel,
		clientTombstones: make(map[string]agentClientTombstone),
		factory: map[middleware.ProtocolKind]middleware.ConversationFactory{
			middleware.ProtocolKindACP: &acpConversationFactory{},
			middleware.ProtocolKindA2A: a2aclient.Factory{},
		},
	}
}

// SetTerminalLaunchers sets the worker-scoped allowlist of owner-pinned local
// launchers that terminal/create may run with trust mode disabled.
func (r *Router) SetTerminalLaunchers(policy middleware.TerminalLauncherPolicy) {
	r.terminalLaunchers = policy
}

// SetCredentialEnv sets the worker-scoped pin of environment names that may
// carry a run-bound credential reference into an ACP child. The default is
// empty: no name is ever delivered.
func (r *Router) SetCredentialEnv(policy middleware.CredentialEnvPolicy) {
	r.credentialEnvPolicy = policy
}

// SetMCPBindings installs the operator-pinned MCP tool server definitions a
// run may select by name. The definitions are the approval: a request can name
// only what the operator configured, and nothing else ever mounts.
func (r *Router) SetMCPBindings(bindings map[string]runconfig.MCPBinding) {
	r.mcpBindings = bindings
}

// MCPBindingNamed reports the operator-pinned definition of one binding, so a
// request can be refused before a run starts when the name is not approved.
func (r *Router) MCPBindingNamed(name string) (runconfig.MCPBinding, bool) {
	binding, ok := r.mcpBindings[name]
	return binding, ok
}

// mcpBindingMount resolves one approved binding into the turn's mount, with
// the runtime-owned run association appended. An unknown binding mounts
// nothing and fails the turn explicitly; the caller association is delivered
// outside model input and tool arguments, under the runtime's own name.
func (r *Router) mcpBindingMount(name, runContextPath string) (middleware.McpServerConfig, error) {
	binding, ok := r.mcpBindings[name]
	if !ok {
		return middleware.McpServerConfig{}, fmt.Errorf("unknown MCP binding %q: no operator-pinned binding of that name is configured", name)
	}
	if strings.TrimSpace(runContextPath) == "" {
		return middleware.McpServerConfig{}, fmt.Errorf("MCP binding %q requires the runtime run association path", name)
	}
	env := make([]middleware.EnvVar, 0, len(binding.Env)+1)
	for _, entry := range binding.Env {
		env = append(env, middleware.EnvVar{Name: entry[0], Value: entry[1]})
	}
	env = append(env, middleware.EnvVar{Name: runconfig.MCPBindingEnvName, Value: runContextPath})
	return middleware.McpServerConfig{
		Name:    binding.Name,
		Type:    binding.Type,
		Command: binding.Command,
		Args:    binding.Args,
		Env:     env,
		URL:     binding.URL,
	}, nil
}

// SetTrustMode sets the function that determines whether agent permission
// requests are auto-approved. Pass nil to deny by default.
func (r *Router) SetTrustMode(fn func() bool) {
	r.trustMode = fn
}

// SetFS configures filesystem access for fs/* ACP methods.
func (r *Router) SetFS(fs middleware.FS, cwd string) {
	r.fs = fs
	r.cwd = cwd
}

// SetProcess configures process execution for terminal/* ACP methods.
func (r *Router) SetProcess(proc middleware.Process) {
	r.proc = proc
}

// StartKeepalive launches the background health-check goroutine.
// Call this once at daemon startup with the daemon's long-lived signal context.
// The goroutine will stop when ctx is cancelled or StopKeepalive is called.
func (r *Router) StartKeepalive(ctx context.Context) {
	r.mu.Lock()
	r.keepAliveCtx, r.keepAliveCancel = context.WithCancel(ctx)
	r.mu.Unlock()

	go r.keepaliveLoop()
	slog.Info("agent router keepalive started", "event", "keepalive_started", "interval", healthCheckInterval)
}

// StopKeepalive terminates the background health-check goroutine.
func (r *Router) StopKeepalive() {
	r.mu.Lock()
	if r.keepAliveCancel != nil {
		r.keepAliveCancel()
	}
	r.mu.Unlock()
	slog.Info("agent router keepalive stopped", "event", "keepalive_stopped")
}

// Close terminates all cached clients and stops the health checker.
// Call during daemon shutdown for clean resource release.
func (r *Router) Close() {
	r.StopKeepalive()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.clientCancel != nil {
		r.clientCancel()
	}
	for id, client := range r.clients {
		_ = client.Close()
		delete(r.clients, id)
	}
	for key, clients := range r.draining {
		for _, client := range clients {
			_ = client.Close()
		}
		delete(r.draining, key)
	}
}

// keepaliveLoop is the background goroutine that periodically checks client health
// and proactively reconnects dead clients so the next user message finds a warm client.
func (r *Router) keepaliveLoop() {
	ticker := time.NewTicker(healthCheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.keepAliveCtx.Done():
			return
		case <-ticker.C:
			r.checkAndReconnect()
		}
	}
}

// checkAndReconnect scans the client pool for dead entries.
// When a dead client is found, it is evicted and a new one is pre-warmed
// so the next user message does not pay the cold-start penalty.
func (r *Router) checkAndReconnect() {
	r.mu.RLock()
	agentIDs := make([]string, 0, len(r.clients))
	for id, client := range r.clients {
		if !isReusableClient(client) {
			agentIDs = append(agentIDs, id)
		}
	}
	r.mu.RUnlock()

	if len(agentIDs) == 0 {
		return
	}

	log := slog.With("component", "agent_router_keepalive")
	for _, key := range agentIDs {
		agentID, cwd, launchArgs := splitClientCacheKeyParts(key)
		// A credential client is one-shot: when it dies the run is over or
		// over soon, and a replacement without the bound reference would be a
		// different client. Evict, never pre-warm.
		if clientCacheKeyHasCredential(key) {
			if r.evictCachedClient(key) {
				log.Info("evicted dead credential-bound client without pre-warm", "event", "keepalive_evict_credential_client", "agent", agentID, "cwd", cwd)
			}
			continue
		}
		if !r.canSpawnFreshLifecycleClient(agentID) {
			if r.evictCachedClient(key) {
				log.Info("detected dead local agent client, evicted without pre-warm", "event", "keepalive_evict_dead_local_client", "agent", agentID, "cwd", cwd)
			}
			continue
		}
		log.Info("detected dead agent client, pre-warming replacement", "event", "keepalive_reconnect", "agent", agentID, "cwd", cwd)
		if err := r.preWarm(r.keepAliveCtx, agentID, cwd, launchArgs...); err != nil {
			log.Warn("keepalive pre-warm failed, will retry on next check", "event", "keepalive_prewarm_failed", "agent", agentID, "cwd", cwd, "error", err)
		}
	}
}

func (r *Router) evictCachedClient(key string) bool {
	r.mu.Lock()
	client, ok := r.clients[key]
	if ok {
		delete(r.clients, key)
		r.rememberClientTombstoneLocked(key, client)
	}
	r.mu.Unlock()
	if ok {
		_ = client.Close()
	}
	return ok
}

// preWarm evicts a dead client entry and creates a fresh one in its place.
// The new client is fully initialized (initialize handshake complete) so it is
// ready for session/new + prompt on the next user message.
func (r *Router) preWarm(ctx context.Context, agentID string, cwd string, launchArgs ...string) error {
	log := slog.With("component", "agent_router", "agent", agentID)
	key := clientCacheKey(agentID, cwd, launchArgs...)

	r.mu.Lock()
	// Evict the dead entry
	delete(r.clients, key)

	// Create a fresh client under the write lock
	client, kind, err := r.createClient(ctx, agentID, clientLaunch{cwd: cwd, launchArgs: launchArgs})
	if err != nil {
		r.mu.Unlock()
		return err
	}
	r.clients[key] = client
	r.mu.Unlock()

	log.Info("keepalive: pre-warmed agent client", "event", "keepalive_prewarmed", "protocol_kind", kind)
	return nil
}

// bindRunCredential assembles the runtime-owned credential entry for one run's
// ACP child. The worker pins which delivery names may carry a reference at
// all, the referenced file must be the owner's sealed regular file, and the
// entry replaces any same-name configuration so the runtime assembly is what
// the child sees. The value is never read here: only the reference crosses the
// launch boundary.
func (r *Router) bindRunCredential(endpoint middleware.ProtocolEndpoint, credential runCredential, log *slog.Logger) (middleware.ProtocolEndpoint, error) {
	if !credential.set() {
		return endpoint, nil
	}
	if r.credentialEnvPolicy.Empty() || !r.credentialEnvPolicy.Allows(credential.env) {
		return endpoint, fmt.Errorf("credential_ref rejected: the worker pinned no credential delivery name %q", credential.env)
	}
	if err := agentlaunch.ValidateCredentialFile(credential.path); err != nil {
		return endpoint, fmt.Errorf("credential_ref rejected: %w", err)
	}
	env := make([]string, 0, len(endpoint.Env)+1)
	for _, entry := range endpoint.Env {
		if name, _, ok := strings.Cut(entry, "="); ok && name == credential.env {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, credential.env+"="+credential.path)
	endpoint.Env = env
	log.Info("bound run credential reference", "event", "run_credential_bound",
		"credential_env", credential.env, "credential_digest", runconfig.RunCredentialDigest(credential.env, credential.path)[:16])
	return endpoint, nil
}

// Route finds the matching Agent Endpoint, connects a JSON-RPC struct, and executes the Prompt.
func (r *Router) Route(ctx context.Context, req middleware.RouteRequest) (string, string, []middleware.ToolCall, middleware.ConversationMetadata, error) {
	launch := clientLaunch{
		cwd:            r.effectiveCwd(req.WorkspacePath),
		credential:     runCredential{env: req.CredentialEnv, path: req.CredentialPath},
		mcpBinding:     req.MCPBinding,
		launchArgs:     req.AgentLaunchArgs,
		runContextPath: req.MCPRunContextPath,
	}
	key := credentialClientCacheKey(req.AgentID, launch)
	client, release, err := r.acquireRouteClient(ctx, req.AgentID, launch)
	if err != nil {
		return "", "", nil, middleware.ConversationMetadata{}, err
	}
	defer release()
	// A run-bound credential client is one-shot: its process holds the
	// reference in its environment, and the reference is bound to exactly one
	// run. When the run's turn ends, the client and its process go with it,
	// so the next run starts fresh even for the same reference.
	defer func() {
		if clientCacheKeyHasCredential(key) {
			r.evictCachedClient(key)
		}
	}()
	output, remoteSessionID, tools, metadata, err := r.executePrompt(ctx, client, req)
	if err != nil {
		r.evictClientAfterTurnFailure(key, client, remoteSessionID, err)
	}
	return output, remoteSessionID, tools, metadata, err
}

func (r *Router) createClient(ctx context.Context, agentID string, launch clientLaunch) (middleware.ConversationClient, middleware.ProtocolKind, error) {
	log := slog.With("component", "agent_router", "agent", agentID)
	endpoint, err := r.resolver.GetAgentEndpoint(agentID)
	if err != nil {
		return nil, "", fmt.Errorf("router failed to resolve endpoint for agent %s: %w", agentID, err)
	}
	resolved, err := agentlaunch.ResolveEndpoint(agentID, endpoint, launch.launchArgs...)
	if err != nil {
		return nil, "", fmt.Errorf("agent launch policy rejected: %w", err)
	}
	endpoint = resolved.Endpoint
	endpoint, err = r.bindRunCredential(endpoint, launch.credential, log)
	if err != nil {
		return nil, "", err
	}
	// Matrix-owned runtime files reach a sandboxed worker projected read-only
	// at their own absolute path: the association and the credential are read
	// exactly where their environment points, and no directory is exposed.
	for _, path := range []string{launch.credential.path, launch.runContextPath} {
		if strings.TrimSpace(path) != "" {
			endpoint.RuntimeFileMounts = append(endpoint.RuntimeFileMounts, strings.TrimSpace(path))
		}
	}
	// A named binding may reach one approved Unix socket for the run - and a
	// run without that binding gets no socket.
	if binding, ok := r.mcpBindings[launch.mcpBinding]; ok && strings.TrimSpace(binding.Socket) != "" {
		endpoint.RuntimeSocketMounts = append(endpoint.RuntimeSocketMounts, strings.TrimSpace(binding.Socket))
	}
	// The address is where the provider lives, and this line is written whether or
	// not anyone reads it: it goes through the redaction policy, which withholds
	// it unless the operator opted in. The command stays: it is the local program
	// Matrix launches, not a remote host.
	log.Info("resolved agent endpoint", "event", "endpoint_resolved", "protocol_kind", endpoint.Kind, "transport", endpoint.Transport, "address", logredact.Endpoint(endpoint.Address), "command", endpoint.Command)

	factory, ok := r.factory[endpoint.Kind]
	if !ok {
		return nil, "", fmt.Errorf("unsupported protocol kind: %s", endpoint.Kind)
	}
	systemPrompt, err := r.systemPromptFor(agentID, endpoint)
	if err != nil {
		return nil, "", err
	}
	client, err := factory.NewClient(r.providerClientContext(ctx), endpoint, middleware.ConversationFactoryDeps{
		FS:        r.fs,
		Cwd:       launch.cwd,
		Process:   r.proc,
		TrustMode: r.trustMode,

		TerminalLaunchers: r.terminalLaunchers,

		AgentID:             agentID,
		ElicitationFrontend: r.elicitation,
		TerminalAuth:        r.terminalAuth,
		SystemPrompt:        systemPrompt,
	})
	if err != nil {
		return nil, "", annotateProviderFailureAgent(err, agentID)
	}
	return client, endpoint.Kind, nil
}

// systemPromptFor resolves the client-owned system prompt an agent configured.
// A resolver without the optional prompt surface leaves it unset. A configured
// prompt on a non-ACP agent is an error rather than a value silently dropped:
// the operator wrote instructions Matrix cannot deliver on that protocol.
func (r *Router) systemPromptFor(agentID string, endpoint middleware.ProtocolEndpoint) (middleware.SystemPrompt, error) {
	resolver, ok := r.resolver.(middleware.AgentSystemPromptResolver)
	if !ok {
		return middleware.SystemPrompt{}, nil
	}
	prompt, err := resolver.GetAgentSystemPrompt(agentID)
	if err != nil {
		return middleware.SystemPrompt{}, err
	}
	if prompt.IsZero() {
		return middleware.SystemPrompt{}, nil
	}
	if err := middleware.ValidateSystemPrompt(prompt); err != nil {
		return middleware.SystemPrompt{}, fmt.Errorf("agent %s system prompt: %w", agentID, err)
	}
	if endpoint.Kind != middleware.ProtocolKindACP {
		return middleware.SystemPrompt{}, fmt.Errorf("agent %s configures a system prompt, which only the ACP protocol carries", agentID)
	}
	return prompt, nil
}

func (r *Router) providerClientContext(fallback context.Context) context.Context {
	ctx := r.clientCtx
	if ctx != nil && ctx.Err() == nil {
		return ctx
	}
	return fallback
}

// ----------------------------------------------------------------------------
// Session management
// ----------------------------------------------------------------------------

func isSessionNotFoundError(err error) bool {
	if errors.Is(err, middleware.ErrSessionNotFound) {
		return true
	}
	// ACP assigns "resource not found" a code, so a peer that reports a lost
	// session the documented way is recognised without reading its prose.
	var rpcErr *zedacp.RPCError
	if errors.As(err, &rpcErr) && rpcErr != nil && rpcErr.Code == zedacp.ErrCodeResourceNotFound {
		return true
	}
	// Fallback for agents that return plain text errors
	return strings.Contains(strings.ToLower(err.Error()), "session not found")
}

// pickAutoApproveConfigOption finds the most permissive config-option value
// when the agent exposes ACP's preferred session config options surface.
func pickAutoApproveConfigOption(resp *middleware.NewSessionResponse) (string, string) {
	if resp == nil || len(resp.ConfigOptions) == 0 {
		return "", ""
	}
	for _, opt := range resp.ConfigOptions {
		if opt.Category != "mode" && !strings.EqualFold(opt.ID, "mode") {
			continue
		}
		if value := pickPreferredID(configOptionIDs(opt.Options)); value != "" {
			return opt.ID, value
		}
	}
	return "", ""
}

func configOptionIDs(values []middleware.ConfigOptionValue) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, value.ID)
	}
	return out
}

// pickAutoApproveMode finds the most permissive stable mode from the session/new response
// when the provider does not return stable config options.
// Priority: build > yolo > auto > autoEdit > code > agent > first available.
// Mode IDs are agent-defined strings, so we match case-insensitively against
// known write-enabled mode names. "build" is opencode's write mode, "yolo" is
// Zed's auto-approve mode, "code" is Claude Code's default mode.
func pickAutoApproveMode(resp *middleware.NewSessionResponse) string {
	var available []string
	if resp.Modes != nil {
		for _, m := range resp.Modes.AvailableModes {
			available = append(available, m.ID)
		}
	}
	if len(available) == 0 {
		return ""
	}

	return pickPreferredID(available)
}

func pickPreferredID(available []string) string {
	if len(available) == 0 {
		return ""
	}
	priority := []string{"build", "yolo", "auto", "autoEdit", "code", "agent"}
	for _, preferred := range priority {
		for _, id := range available {
			if strings.EqualFold(id, preferred) {
				return id
			}
		}
	}
	// Fallback: use the first mode (typically the default write-enabled agent)
	return available[0]
}

// ----------------------------------------------------------------------------
// Prompt execution
// ----------------------------------------------------------------------------

// executePrompt handles the standard ACP flow:
//  1. Create session (if not already existing)
//  2. Set agent mode to most permissive available
//  3. Dispatch prompt with streaming observer
//  4. Collect final response and return
func (r *Router) executePrompt(ctx context.Context, client middleware.ConversationClient, req middleware.RouteRequest) (string, string, []middleware.ToolCall, middleware.ConversationMetadata, error) {
	mcpServers := req.McpServers
	if binding := strings.TrimSpace(req.MCPBinding); binding != "" {
		mount, err := r.mcpBindingMount(binding, req.MCPRunContextPath)
		if err != nil {
			return "", "", nil, middleware.ConversationMetadata{}, err
		}
		mcpServers = append(append([]middleware.McpServerConfig(nil), req.McpServers...), mount)
	}
	turn := middleware.ConversationTurn{
		AgentID: req.AgentID,
		// A run-bound credential never follows a replacement session: when
		// there is a session to resume and it cannot be resumed, the run
		// fails and the authorization is not quietly transferred somewhere
		// else. A run with no session yet creates one, which is the start of
		// the association, not a replacement of it.
		StrictSession:            req.StrictSession || (req.CredentialEnv != "" && req.AgentSessionID != ""),
		ModelID:                  req.ModelID,
		FallbackModelID:          req.FallbackModelID,
		LogicalSessionID:         req.LogicalSessionID,
		RemoteSessionID:          req.AgentSessionID,
		WorkspacePath:            req.WorkspacePath,
		Message:                  req.Message,
		ContentBlocks:            req.ContentBlocks,
		ExtensionURIs:            req.ExtensionURIs,
		ReferencedRemoteSessions: req.ReferencedRemoteSessions,
		SidecarCapsules:          req.SidecarCapsules,
		Tools:                    req.Tools,
		McpServers:               mcpServers,
		MCPBinding:               req.MCPBinding,
		MCPRunContextPath:        req.MCPRunContextPath,
		AdditionalDirectories:    req.AdditionalDirectories,
		CallerRef:                req.CallerRef,
		ThoughtNotifier:          req.ThoughtNotifier,
		LiveContextAttach:        req.LiveContextAttach,
	}
	result, err := client.ExecuteTurn(ctx, turn)
	if err != nil && turn.RemoteSessionID != "" && isSessionNotFoundError(err) && !req.StrictSession && req.CredentialEnv == "" {
		turn.RemoteSessionID = ""
		result, err = client.ExecuteTurn(ctx, turn)
	}
	result.Metadata = metadataWithContentBlocks(result.Metadata, result.ContentBlocks)
	if err != nil {
		return "", result.RemoteSessionID, result.ToolCalls, result.Metadata, err
	}
	return result.Output, result.RemoteSessionID, result.ToolCalls, metadataWithStopReason(result.Metadata, result.StopReason), nil
}

func metadataWithContentBlocks(metadata middleware.ConversationMetadata, blocks []middleware.Content) middleware.ConversationMetadata {
	if len(blocks) == 0 {
		return metadata
	}
	if metadata.Meta == nil {
		metadata.Meta = map[string]interface{}{}
	}
	metadata.Meta["content_blocks"] = append([]middleware.Content(nil), blocks...)
	return metadata
}

// SetElicitationFrontend wires the neutral elicitation port. Passing nil
// (or never calling) keeps clientCapabilities.elicitation unadvertised and
// inbound requests answered with an explicit decline.
func (r *Router) SetElicitationFrontend(frontend middleware.ElicitationFrontend) {
	r.elicitation = frontend
}

// SetTerminalAuth enables ACP v2 terminal authentication, where Matrix runs the
// configured agent program itself to complete a login. Off unless an operator
// turns it on: advertising capabilities.auth.terminal changes what real agents
// offer, and the login process is interactive, so it is a deliberate choice.
func (r *Router) SetTerminalAuth(enabled bool) {
	r.terminalAuth = enabled
}
