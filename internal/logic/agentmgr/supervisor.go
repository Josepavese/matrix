package agentmgr

import (
	"context"
	"errors"
	"fmt"
	"github.com/Josepavese/matrix/internal/logic/agentstore"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Josepavese/matrix/internal/logic/agentcfg"
	"github.com/Josepavese/matrix/internal/logic/agentinstall"
	"github.com/Josepavese/matrix/internal/logic/agentlaunch"
	"github.com/Josepavese/matrix/internal/middleware"
)

const (
	maxFastCrashes  = 5
	fastCrashWindow = 5 * time.Second
)

// AgentProcess tracks a running agent child process
type AgentProcess struct {
	AgentID string
	Port    int
	Handle  middleware.ProcessHandle
}

type supervisedRun struct {
	AgentID   string
	Handle    middleware.ProcessHandle
	StartedAt time.Time
}

type supervisedStartRequest struct {
	agentID  string
	port     int
	protocol string
	mode     string
	spec     middleware.CommandSpec
}

// Supervisor manages the lifecycle, routing ports, and SSOT persistence of agent CLIs.
type Supervisor struct {
	proc     middleware.Process
	net      middleware.Network
	store    middleware.Storage
	registry *Registry

	mu       sync.RWMutex
	running  map[string]*AgentProcess
	lifetime context.Context
	watching map[string]chan struct{}
	failed   map[string]bool
}

// NewSupervisor instantiates the APM.
func NewSupervisor(proc middleware.Process, netprov middleware.Network, store middleware.Storage, reg *Registry) *Supervisor {
	return &Supervisor{
		proc:     proc,
		net:      netprov,
		store:    store,
		registry: reg,
		running:  make(map[string]*AgentProcess),
	}
}

// StartAll starts supervised agents and records the on-demand configuration.
func (s *Supervisor) StartAll(ctx context.Context) error {
	log := slog.With("component", "agent_supervisor")
	s.mu.Lock()
	s.lifetime = ctx
	s.mu.Unlock()

	for _, agentID := range s.registry.List() {
		cfg, err := s.registry.Get(agentID)
		if err != nil {
			log.Warn("agent missing from registry during start-all", "event", "registry_lookup_failed", "agent", agentID, "error", err)
			continue
		}

		endpoint := protocolEndpointFromAgentConfig(cfg)

		if endpoint.Kind == middleware.ProtocolKindACP && (endpoint.Transport == "ws" || endpoint.Transport == "http") {
			s.startSupervised(ctx, log, agentID, cfg)
			continue
		}
		s.recordOnDemand(log, agentID, cfg)
	}
	return nil
}

func (s *Supervisor) recordOnDemand(log *slog.Logger, agentID string, cfg AgentConfig) {
	endpoint := protocolEndpointFromAgentConfig(cfg)
	resolved, policyErr := agentlaunch.ResolveEndpoint(agentID, endpoint)
	if policyErr != nil {
		s.persistRuntimeState(log, RuntimeState{AgentID: agentID, Protocol: string(endpoint.Kind), Mode: runtimeMode(endpoint), Status: "launch_policy_invalid", Error: policyErr.Error()})
		log.Warn("agent launch policy is not applicable", "event", "agent_launch_policy_invalid", "agent", agentID, "error", policyErr)
		return
	}
	endpoint = resolved.Endpoint
	if endpoint.Sandbox != nil && endpoint.Sandbox.Container != nil {
		s.persistRuntimeState(log, RuntimeState{AgentID: agentID, Protocol: string(endpoint.Kind), Mode: runtimeMode(endpoint), Status: "sandbox_requires_workspace_probe"})
		return
	}
	if endpoint.Kind == middleware.ProtocolKindACP && endpoint.Transport == "stdio" && !s.proc.HasExecutable(cfg.Command) {
		s.persistRuntimeState(log, RuntimeState{AgentID: agentID, Protocol: string(endpoint.Kind), Mode: runtimeMode(endpoint), Status: "missing_executable", Error: "executable not found in PATH"})
		log.Warn("agent not found in path, skipping supervision", "event", "agent_missing", "agent", agentID, "command", cfg.Command)
		return
	}
	status := "ready_on_demand"
	if endpoint.Kind == middleware.ProtocolKindACP && endpoint.Transport == "stdio" {
		status = deferredOnDemandStatus
	}
	s.persistRuntimeState(log, RuntimeState{AgentID: agentID, Protocol: string(endpoint.Kind), Mode: runtimeMode(endpoint), Status: status})
	log.Info("agent is on-demand, skipping background supervision", "event", "agent_on_demand", "agent", agentID, "protocol_kind", endpoint.Kind, "transport", endpoint.Transport)
}

var _ middleware.AgentSystemPromptResolver = (*Supervisor)(nil)

// GetAgentSystemPrompt returns the client-owned system prompt configured for an
// agent. It reads the same registry view the endpoint comes from, so a prompt is
// never paired with a different configuration than the one it was written for.
func (s *Supervisor) GetAgentSystemPrompt(agentID string) (middleware.SystemPrompt, error) {
	cfg, err := s.registry.Get(agentID)
	if err != nil {
		return middleware.SystemPrompt{}, errors.Join(middleware.ErrAgentNotFound, fmt.Errorf("agent %s configuration not found in registry: %w", agentID, err))
	}
	return middleware.SystemPrompt{Mode: cfg.SystemPromptMode, Text: cfg.SystemPrompt}, nil
}

// GetAgentEndpoint returns the normalized endpoint description for the agent.
// verifyFrozenArtifact re-measures a frozen install against its read-only
// inventory before the peer starts, and returns the guest identities that bind
// a sandboxed worker to the same store generation. The evidence is what the
// operator approved: absent or mismatched, the start is refused - nothing is
// resolved, downloaded or repaired at launch.
func (s *Supervisor) verifyFrozenArtifact(agentID string) ([]middleware.GuestFileIdentity, error) {
	meta, err := agentcfg.LoadMeta(s.store, agentID)
	if err != nil {
		return nil, err
	}
	verification := meta.ArtifactVerification
	if verification == nil || strings.TrimSpace(verification.Closure) == "" {
		return nil, nil
	}
	if err := agentinstall.VerifyInstalledArtifact(verification.Closure); err != nil {
		return nil, err
	}
	inventory, err := agentinstall.ReadInventory(verification.Closure)
	if err != nil {
		return nil, err
	}
	entry := filepath.Join(verification.Closure, filepath.FromSlash(inventory.Entry))
	return []middleware.GuestFileIdentity{{Path: entry, SHA256: inventory.EntrySHA256}}, nil
}

// resolveGuestIdentity names the identity a sandboxed worker must carry: the
// frozen inventory when the install is frozen, else the published store
// generation the install came from.
func (s *Supervisor) resolveGuestIdentity(agentID, launcher string) ([]middleware.GuestFileIdentity, error) {
	identity, err := s.verifyFrozenArtifact(agentID)
	if err != nil || len(identity) > 0 {
		return identity, err
	}
	return s.storeGuestIdentity(agentID, launcher)
}

// storeGuestIdentity binds a store-backed install to its published generation:
// the launcher identity a guest must carry before any run starts. The same
// verdict covers the missing-launcher case: absent evidence refuses.
func (s *Supervisor) storeGuestIdentity(agentID, launcher string) ([]middleware.GuestFileIdentity, error) {
	meta, err := agentcfg.LoadMeta(s.store, agentID)
	if err != nil {
		return nil, err
	}
	if meta.Reference == nil {
		return nil, nil
	}
	// The store root is the absolute path the install recorded; the open is
	// the read-only consumer role, which fails closed on a writable layout.
	store, err := agentstore.OpenConsumer(meta.Reference.Store, "")
	if err != nil {
		return nil, err
	}
	generation, err := store.Get(meta.Reference.Digest)
	if err != nil {
		return nil, err
	}
	if err := verifyStoreLauncher(store, generation, agentID, launcher); err != nil {
		return nil, err
	}
	manifest, err := store.Manifest(generation.Digest)
	if err != nil {
		return nil, err
	}
	for _, entry := range manifest.Entries {
		if filepath.ToSlash(entry.Path) == generation.Launcher {
			return []middleware.GuestFileIdentity{{Path: launcher, SHA256: entry.SHA256}}, nil
		}
	}
	return nil, fmt.Errorf("store generation %s records no launcher identity", generation.Digest)
}

func (s *Supervisor) GetAgentEndpoint(agentID string) (middleware.ProtocolEndpoint, error) {
	cfg, err := s.registry.Get(agentID)
	if err != nil {
		return middleware.ProtocolEndpoint{}, errors.Join(middleware.ErrAgentNotFound, fmt.Errorf("agent %s configuration not found in registry: %w", agentID, err))
	}
	if !cfg.IsActive() {
		return middleware.ProtocolEndpoint{}, fmt.Errorf("agent %s is configured but inactive", agentID)
	}
	endpoint := protocolEndpointFromAgentConfig(cfg)

	// On-demand ACP stdio agents are spawned by the router. A frozen install
	// starts only on verified evidence: the read-only inventory is re-measured
	// before the peer launches, and an absent or mismatched one refuses.
	if endpoint.Kind == middleware.ProtocolKindACP && endpoint.Transport == "stdio" {
		identity, err := s.resolveGuestIdentity(agentID, cfg.Command)
		if err != nil {
			return middleware.ProtocolEndpoint{}, err
		}
		// The same evidence binds a sandboxed worker: the guest executable
		// must be the approved store generation before any run starts.
		endpoint.GuestFileIdentity = identity
		endpoint.Command = cfg.Command
		return endpoint, nil
	}

	if endpoint.Kind == middleware.ProtocolKindA2A {
		if endpoint.Address == "" {
			endpoint.Address = cfg.Command
		}
		return endpoint, nil
	}

	if isRemoteACPEndpoint(cfg, endpoint) {
		return endpoint, nil
	}
	if err := s.ensureSupervision(agentID, cfg); err != nil {
		return middleware.ProtocolEndpoint{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	p, ok := s.running[agentID]
	if !ok {
		return middleware.ProtocolEndpoint{}, fmt.Errorf("agent %s is not currently running or tracked by APM", agentID)
	}

	endpoint.Address = fmt.Sprintf("127.0.0.1:%d", p.Port)
	return endpoint, nil
}

// watchdog keeps an agent alive. If it dies, it restarts with backoff.
// If the agent crashes too quickly too many times (crash-loop), it gives up.
func (s *Supervisor) watchdog(ctx context.Context, agentID string, cfg AgentConfig) {
	log := slog.With("component", "agent_supervisor", "agent", agentID)

	consecutiveFastCrashes := 0

	for {
		select {
		case <-ctx.Done():
			log.Info("shutting down agent supervisor", "event", "supervisor_stopped")
			return
		default:
		}

		port, ok := s.allocatePort(ctx, log)
		if !ok {
			continue
		}

		args := injectPortArgs(cfg.Args, port)
		endpoint := protocolEndpointFromAgentConfig(cfg)
		processCwd, cwdErr := agentlaunch.ResolveProcessCwd(endpoint)
		if cwdErr != nil {
			// An unusable declared process cwd stops the launch: starting the
			// child somewhere else would be a silent substitution, and it is
			// exactly the wrong directory that this declaration exists to
			// prevent.
			s.persistRuntimeState(log, RuntimeState{AgentID: agentID, Protocol: string(endpoint.Kind), Mode: runtimeMode(endpoint), Status: "process_cwd_invalid", Error: cwdErr.Error()})
			log.Error("refusing to start supervised agent: declared process cwd is unusable",
				"event", "agent_process_cwd_invalid", "error", cwdErr, "retry_in", "5s")
			if !delayOrDone(ctx, 5*time.Second) {
				return
			}
			continue
		}
		log.Info("starting supervised agent", "event", "agent_starting", "port", port, "command", cfg.Command, "args", args, "process_cwd", processCwd)
		spec := middleware.CommandSpec{Runner: cfg.Command, Args: args, Env: cfg.Env, EnvIsolation: cfg.EnvIsolation, Dir: processCwd}
		s.persistRuntimeState(log, RuntimeState{AgentID: agentID, Protocol: string(endpoint.Kind), Mode: runtimeMode(endpoint), Status: "starting", Port: port, Address: fmt.Sprintf("127.0.0.1:%d", port)})

		run, ok := s.startAgent(ctx, log, supervisedStartRequest{
			agentID:  agentID,
			port:     port,
			protocol: string(endpoint.Kind),
			mode:     runtimeMode(endpoint),
			spec:     spec,
		})
		if !ok {
			continue
		}
		if !s.handleExit(ctx, log, run, &consecutiveFastCrashes) {
			return
		}
	}
}

func (s *Supervisor) allocatePort(ctx context.Context, log *slog.Logger) (int, bool) {
	port, err := s.net.GetFreePort()
	if err != nil {
		log.Warn("failed to get free port for agent, retrying", "event", "port_allocation_failed", "error", err, "retry_in", "5s")
		delayOrDone(ctx, 5*time.Second)
		return 0, false
	}
	return port, true
}

func injectPortArgs(args []string, port int) []string {
	out := make([]string, len(args))
	for i, arg := range args {
		out[i] = strings.ReplaceAll(arg, "{PORT}", fmt.Sprintf("%d", port))
	}
	return out
}

func (s *Supervisor) startAgent(ctx context.Context, log *slog.Logger, req supervisedStartRequest) (supervisedRun, bool) {
	startedAt := time.Now()
	handle, err := s.proc.Start(req.spec)
	if err != nil {
		s.persistRuntimeState(log, RuntimeState{AgentID: req.agentID, Protocol: "unknown", Mode: "supervised", Status: "start_failed", Error: err.Error()})
		log.Warn("failed to start supervised agent, retrying", "event", "agent_start_failed", "error", err, "retry_in", "5s")
		delayOrDone(ctx, 5*time.Second)
		return supervisedRun{}, false
	}

	s.mu.Lock()
	s.running[req.agentID] = &AgentProcess{AgentID: req.agentID, Port: req.port, Handle: handle}
	if ready := s.watching[req.agentID]; ready != nil {
		select {
		case <-ready:
		default:
			close(ready)
		}
	}
	s.mu.Unlock()
	s.persistRuntimeState(log, RuntimeState{AgentID: req.agentID, Protocol: req.protocol, Mode: req.mode, Status: "running", Port: req.port, Address: fmt.Sprintf("127.0.0.1:%d", req.port), PID: handle.GetPID()})
	return supervisedRun{AgentID: req.agentID, Handle: handle, StartedAt: startedAt}, true
}

func (s *Supervisor) handleExit(ctx context.Context, log *slog.Logger, run supervisedRun, consecutiveFastCrashes *int) bool {
	err := run.Handle.Wait()
	elapsed := time.Since(run.StartedAt)
	log.Warn("supervised agent exited", "event", "agent_exited", "elapsed", elapsed.Round(time.Millisecond), "error", err)

	s.unregisterRunning(run.AgentID)

	if elapsed >= fastCrashWindow {
		s.persistRuntimeState(log, RuntimeState{AgentID: run.AgentID, Mode: "supervised", Status: "stopped", Error: errorString(err)})
		*consecutiveFastCrashes = 0
		return delayOrDone(ctx, 2*time.Second)
	}

	*consecutiveFastCrashes++
	if *consecutiveFastCrashes >= maxFastCrashes {
		s.persistRuntimeState(log, RuntimeState{AgentID: run.AgentID, Mode: "supervised", Status: "crash_loop", Error: errorString(err)})
		log.Error("agent entered crash loop, giving up", "event", "agent_crash_loop", "crashes", maxFastCrashes, "window", fastCrashWindow)
		return false
	}

	s.persistRuntimeState(log, RuntimeState{AgentID: run.AgentID, Mode: "supervised", Status: "fast_crash", Error: errorString(err)})
	log.Warn("agent fast-crash detected, delaying restart", "event", "agent_fast_crash", "count", *consecutiveFastCrashes, "max", maxFastCrashes, "retry_in", "3s")
	return delayOrDone(ctx, 3*time.Second)
}

func delayOrDone(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *Supervisor) unregisterRunning(agentID string) {
	s.mu.Lock()
	delete(s.running, agentID)
	s.mu.Unlock()
}

func (s *Supervisor) persistRuntimeState(log *slog.Logger, state RuntimeState) {
	if state.AgentID == "" {
		return
	}
	if err := SaveRuntimeState(s.store, state); err != nil {
		log.Warn("failed to persist runtime state", "event", "runtime_state_persist_failed", "agent", state.AgentID, "error", err)
	}
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
