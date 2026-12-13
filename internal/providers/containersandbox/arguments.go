package containersandbox

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/childenv"
	"github.com/Josepavese/matrix/internal/providers/osfs"
)

func mountPaths(workspace, state string) (string, string, error) {
	var err error
	workspace, err = canonicalMount(workspace)
	if err != nil {
		return "", "", err
	}
	state, err = canonicalMount(state)
	if err != nil {
		return "", "", err
	}
	if inside(workspace, state) || inside(state, workspace) {
		return "", "", fmt.Errorf("sandbox state and workspace must be separate directories")
	}
	if home, err := osfs.NewFSProvider().UserHomeDir(); err == nil && (inside(state, home) || inside(workspace, home)) {
		return "", "", fmt.Errorf("sandbox cannot expose the user home or its ancestors")
	}
	return workspace, state, nil
}

func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// regularFileMount admits one explicitly named runtime file: an existing
// regular file, never a directory or a device.
func regularFileMount(source string) (string, error) {
	resolved, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", fmt.Errorf("sandbox runtime file mount: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("sandbox runtime file mount: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("sandbox runtime file mount requires a regular file: %s", filepath.Base(source))
	}
	return resolved, nil
}

// usernsMode names the qualified rootless shape: the launch UID maps to
// itself, so the host listener observes the connecting worker's own UID on
// an approved Unix socket. Every other engine keeps its own namespace policy.
func usernsMode(profile engineProfile) string {
	if profile.keepIDUserNamespace() {
		return "keep-id"
	}
	return "host"
}

// verifySocketIdentity keeps the approved socket honest: a rootless mapping
// that cannot preserve the launch UID would hand the listener a different
// peer identity, so the launch is refused instead of projecting the socket.
func verifySocketIdentity(launch Launch, profile engineProfile) error {
	if len(launch.SocketMounts) == 0 {
		return nil
	}
	if profile.rootless && !profile.keepIDUserNamespace() {
		return fmt.Errorf("sandbox approved socket needs the qualified rootless engine profile")
	}
	return nil
}

// appendRuntimeMounts projects the Matrix-owned runtime paths at their own
// absolute paths, read-only and path-scoped: the peer and its tool servers
// reach exactly where their environment points, and no directory is exposed.
// An approved Unix socket is projected the same way: the kernel bind keeps
// the listener's peer credentials.
func appendRuntimeMounts(args []string, launch Launch, podman bool) ([]string, error) {
	for _, source := range launch.FileMounts {
		mounted, err := regularFileMount(source)
		if err != nil {
			return nil, err
		}
		args = append(args, "--mount", mountArgument(mounted, mounted, true, podman))
	}
	for _, source := range launch.SocketMounts {
		mounted, err := socketMount(source)
		if err != nil {
			return nil, err
		}
		args = append(args, "--mount", mountArgument(mounted, mounted, true, podman))
	}
	return args, nil
}

// socketMount admits one approved Unix stream socket: an existing socket
// file, never a directory, device or regular file. A missing or non-socket
// path refuses the launch instead of starting open.
func socketMount(source string) (string, error) {
	resolved, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", fmt.Errorf("sandbox runtime socket mount: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("sandbox runtime socket mount: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return "", fmt.Errorf("sandbox runtime socket mount requires a socket: %s", filepath.Base(source))
	}
	return resolved, nil
}

// bindOption names the engine's own non-recursive bind spelling: docker
// deprecates the old flag and podman rejects the new one, so the launch emits
// exactly what its CLI accepts and the mount tree is verified afterwards.
func bindOption(podman bool) string {
	if podman {
		return "bind-nonrecursive"
	}
	return "bind-recursive=disabled"
}

func mountArgument(source, target string, readOnly, podman bool) string {
	fields := []string{"type=bind", "src=" + source, "dst=" + target, bindOption(podman)}
	if readOnly {
		fields = append(fields, "readonly")
	}
	var buffer strings.Builder
	writer := csv.NewWriter(&buffer)
	_ = writer.Write(fields)
	writer.Flush()
	return strings.TrimSuffix(buffer.String(), "\n")
}

type boundaryPaths struct {
	name, image, workspace, state string
	profile                       engineProfile
}

func createArguments(launch Launch, paths boundaryPaths) ([]string, []string, error) {
	name, image, workspace, state := paths.name, paths.image, paths.workspace, paths.state
	policy := launch.Policy
	args := []string{"create", "--name", name, "--pull", "never", "--interactive", "--init", "--read-only", "--log-driver", "none", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--network", policy.Network, "--user", policy.User,
		"--userns", usernsMode(paths.profile),
		"--memory", strconv.FormatUint(policy.MemoryBytes, 10), "--memory-swap", strconv.FormatUint(policy.MemoryBytes, 10), "--cpus", strconv.FormatUint(uint64(policy.CPUs), 10), "--pids-limit", strconv.FormatUint(uint64(policy.Pids), 10),
		"--mount", mountArgument(workspace, GuestWorkspace, policy.WorkspaceAccess == "read-only", paths.profile.podman), "--mount", mountArgument(state, "/home/matrix", false, paths.profile.podman),
		"--workdir", GuestWorkspace, "--tmpfs", "/tmp:rw,nosuid,nodev,noexec,size=64m", "--env", "HOME=/home/matrix"}
	if err := verifySocketIdentity(launch, paths.profile); err != nil {
		return nil, nil, err
	}
	args, err := appendRuntimeMounts(args, launch, paths.profile.podman)
	if err != nil {
		return nil, nil, err
	}
	env := childenv.Environment()
	seen := map[string]bool{"HOME": true}
	for _, entry := range launch.Env {
		key, _, ok := strings.Cut(entry, "=")
		if key == "MATRIX_SANDBOX" {
			continue
		}
		if !ok || key == "" || strings.ContainsAny(key, "\x00\r\n") || seen[key] {
			return nil, nil, fmt.Errorf("invalid or duplicate container environment name")
		}
		if strings.HasPrefix(key, "DOCKER_") {
			return nil, nil, fmt.Errorf("container environment conflicts with engine control")
		}
		seen[key] = true
		args = append(args, "--env", key)
		env = append(env, entry)
	}
	if launch.Command == "" {
		return nil, nil, fmt.Errorf("container agent command required")
	}
	args = append(args, "--entrypoint", launch.Command, image)
	args = append(args, launch.Args...)
	return args, env, nil
}

func canonicalMount(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("sandbox mount directory is required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", fmt.Errorf("sandbox mount directory unavailable")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("sandbox mounts require existing directories")
	}
	if filepath.Dir(resolved) == resolved {
		return "", fmt.Errorf("sandbox cannot mount a filesystem root")
	}
	return resolved, nil
}
