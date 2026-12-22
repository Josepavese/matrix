// Package containersandbox supplies the same explicit Docker CLI boundary on
// Linux, Windows and macOS. The engine must run local Linux containers.
package containersandbox

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Josepavese/matrix/internal/logic/agentlaunch"
	"github.com/Josepavese/matrix/internal/logic/childenv"
	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/Josepavese/matrix/pkg/zedacp"
)

const GuestWorkspace = "/workspace"

type Launch struct {
	Policy    middleware.ContainerSandbox
	Workspace string
	Command   string
	Args      []string
	Env       []string
	Identity  string
	// FileMounts are Matrix-owned runtime files projected into the guest at
	// the same absolute path, read-only and file-scoped: the run association
	// and the run credential reach the peer and its tool servers exactly where
	// their environment says they are, without exposing any directory.
	FileMounts []string
	// SocketMounts are the approved Unix stream sockets projected at their
	// own absolute path for the run: the listener on the host sees the
	// connecting worker's peer credentials. A missing or non-socket path
	// refuses the launch.
	SocketMounts []string
	// GuestFileEvidence binds the guest to the selected store generation
	// before the run: each named guest file must hash to the approved value,
	// or the container is refused. Absent evidence is a refusal, not a pass.
	GuestFileEvidence []GuestFileEvidence
}

// GuestFileEvidence is one approved guest file identity.
type GuestFileEvidence struct {
	Path   string
	SHA256 string
}

type Transport struct {
	middleware.AgentTransport
	engine   string
	name     string
	once     sync.Once
	err      error
	done     chan struct{}
	evidence middleware.SandboxExecutionEvidence
}

// Start creates first, then attaches. Cleanup therefore owns an existing named
// container even if process startup or attachment fails, eliminating the race
// between killing a docker-run client and the daemon creating its container.
func Start(ctx context.Context, launch Launch) (*Transport, error) {
	owner, err := prepare(ctx, launch)
	if err != nil {
		return nil, err
	}
	limits := make(chan error, 1)
	go func() {
		limits <- errors.Join(
			verifyEnforcedLimits(ctx, owner.engine, owner.name, launch.Policy),
			verifyMountTree(ctx, owner.engine, owner.name),
			verifyPrivilegeState(ctx, owner.engine, owner.name),
		)
	}()
	stream, err := zedacp.NewStdioTransportWith(ctx, owner.engine, zedacp.StdioSpawnSpec{Env: childenv.Environment()}, "start", "--attach", "--interactive", owner.name)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("container sandbox attachment failed"), owner.Close())
	}
	owner.AgentTransport = stream
	// The kernel's own record of the enforced limits is the proof; a
	// compatibility API response never is. The watcher starts with the
	// container, so the running boundary is observed, and the peer is refused
	// before it reads when the record cannot be verified.
	if err := <-limits; err != nil {
		return nil, errors.Join(err, owner.Close())
	}
	go func() {
		select {
		case <-ctx.Done():
			_ = owner.Close()
		case <-owner.done:
		}
	}()
	return owner, nil
}

func prepare(ctx context.Context, launch Launch) (*Transport, error) {
	if _, err := agentlaunch.ReadSandbox(middleware.ProtocolEndpoint{Sandbox: &middleware.SandboxPolicy{Container: &launch.Policy}}); err != nil {
		return nil, err
	}
	engine, err := exec.LookPath(launch.Policy.Engine)
	if err != nil {
		return nil, fmt.Errorf("container sandbox engine unavailable")
	}
	image, err := inspectLocalImage(ctx, engine, launch.Policy.Image)
	if err != nil {
		return nil, err
	}
	workspace, state, err := mountPaths(launch.Workspace, launch.Policy.StateDir)
	if err != nil {
		return nil, err
	}
	state, err = prepareStateDirectory(state, workspace, launch.Identity, launch.Command)
	if err != nil {
		return nil, err
	}
	profile, err := inspectEngineProfile(ctx, engine)
	if err != nil {
		return nil, err
	}
	name := "matrix-sandbox-" + strings.ToLower(rand.Text())
	args, env, err := createArguments(launch, boundaryPaths{name, image, workspace, state, profile})
	if err != nil {
		return nil, err
	}
	owner := &Transport{engine: engine, name: name, done: make(chan struct{})}
	if _, err := engineCommand(ctx, engine, env, args...); err != nil {
		return nil, errors.Join(fmt.Errorf("container sandbox creation failed: %w", err), owner.Close())
	}
	if err := verifyBoundary(ctx, engine, name, launch); err != nil {
		return nil, errors.Join(err, owner.Close())
	}
	if err := verifyGuestEvidence(ctx, engine, name, launch.GuestFileEvidence); err != nil {
		return nil, errors.Join(err, owner.Close())
	}
	owner.evidence = middleware.SandboxExecutionEvidence{Mechanism: "local-docker-linux-containers", Verification: "engine_configuration_verified", ImageID: image, WorkspaceAccess: launch.Policy.WorkspaceAccess, Network: launch.Policy.Network}
	return owner, nil
}

// verifyGuestEvidence binds the guest to the approved identities before any
// prompt: the content of each named guest file is hashed on the host, and an
// absent, non-regular or mismatched identity refuses the container. The read
// needs no tooling inside the guest and returns no content to any channel.
func verifyGuestEvidence(ctx context.Context, engine, name string, evidence []GuestFileEvidence) error {
	for _, want := range evidence {
		digest, err := guestFileDigest(ctx, engine, name, want.Path)
		if err != nil {
			return err
		}
		if digest != strings.ToLower(strings.TrimSpace(want.SHA256)) {
			return fmt.Errorf("sandbox guest evidence mismatch for %s: the guest file is not the approved one", filepath.Base(want.Path))
		}
	}
	return nil
}

func (t *Transport) SandboxExecutionEvidence() middleware.SandboxExecutionEvidence { return t.evidence }

func (t *Transport) Close() error {
	t.once.Do(func() {
		defer close(t.done)
		// Remove through the daemon before terminating the attached client. Never
		// use a name from the request: only the random name created by this owner.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, t.err = engineCommand(ctx, t.engine, childenv.Environment(), "rm", "--force", t.name)
		if t.AgentTransport != nil {
			t.err = errors.Join(t.err, t.AgentTransport.Close())
		}
	})
	return t.err
}

// The engine phases have different lawful durations. Creation is the one that
// carries a rootless engine's cold preparation of the image's per-UID storage,
// which for a full-size artifact takes minutes; every other phase is a cheap
// engine read and stays short.
const (
	engineCommandTimeout = 15 * time.Second
	engineCreateTimeout  = 5 * time.Minute
)

// engineDeadline is the deadline of one engine phase.
func engineDeadline(args []string) time.Duration {
	if len(args) > 0 && args[0] == "create" {
		return engineCreateTimeout
	}
	return engineCommandTimeout
}

// engineFailure names what ended an engine call, so a lawful cold preparation
// that outlived its deadline is never reported as a rejected engine option:
// the caller's own cancellation, this phase's deadline and the engine's own
// refusal are three different results.
func engineFailure(args []string, parentErr, runErr error, deadline time.Duration) error {
	phase := "engine"
	if len(args) > 0 {
		phase = args[0]
	}
	switch {
	case parentErr != nil:
		return fmt.Errorf("sandbox engine operation cancelled (%s)", phase)
	case errors.Is(runErr, context.DeadlineExceeded):
		return fmt.Errorf("sandbox engine %s exceeded its %s deadline; a cold rootless engine prepares the image's per-UID storage on create", phase, deadline)
	default:
		return fmt.Errorf("sandbox engine operation failed (%s)", phase)
	}
}

func engineCommand(ctx context.Context, engine string, env []string, args ...string) ([]byte, error) {
	deadline := engineDeadline(args)
	runCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	cmd := exec.CommandContext(runCtx, engine, args...)
	cmd.Env = env
	cmd.WaitDelay = time.Second
	// No daemon error bodies, env values, image diagnostics or credentials are
	// returned to a channel. Machine-readable stdout is bounded before decoding.
	output := &boundedOutput{}
	cmd.Stdout = output
	err := cmd.Run()
	if err != nil {
		return nil, engineFailure(args, ctx.Err(), runCtx.Err(), deadline)
	}
	if output.overflow {
		return nil, fmt.Errorf("sandbox engine response exceeds limit")
	}
	return output.data, nil
}
