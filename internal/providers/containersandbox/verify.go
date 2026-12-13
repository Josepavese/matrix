package containersandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Josepavese/matrix/internal/logic/childenv"
	"github.com/Josepavese/matrix/internal/middleware"
)

func inspectLocalImage(ctx context.Context, engine, image string) (string, error) {
	if err := verifyLocalEngineEndpoint(ctx, engine); err != nil {
		return "", err
	}
	if _, err := inspectEngineProfile(ctx, engine); err != nil {
		return "", err
	}
	output, err := engineCommand(ctx, engine, childenv.Environment(), "image", "inspect", "--format", "{{json .}}", image)
	if err != nil {
		return "", fmt.Errorf("sandbox image unavailable locally; automatic pull is disabled")
	}
	var info struct {
		ID     string
		Os     string
		Config struct{ Volumes map[string]interface{} }
	}
	if json.Unmarshal(output, &info) != nil || info.Os != "linux" {
		return "", fmt.Errorf("sandbox requires a cached Linux container image")
	}
	identity, err := immutableImageIdentity(info.ID)
	if err != nil {
		return "", err
	}
	if len(info.Config.Volumes) != 0 {
		return "", fmt.Errorf("sandbox image declares uncontrolled persistent volumes")
	}
	return identity, nil
}

// verifyEnforcedLimits reads the kernel's own record of what the container
// may use - the cgroup v2 controller files of the container's init process -
// and compares it with the requested boundary. A compatibility API response
// is never the proof: when the kernel records cannot be read or disagree,
// the launch is refused.
// runningInitPID watches for the container's init process while it runs: the
// kernel's record exists only in that window.
func runningInitPID(ctx context.Context, engine, name string) string {
	for attempt := 0; attempt < 600; attempt++ {
		pidOutput, err := engineCommand(ctx, engine, childenv.Environment(), "inspect", "--format", "{{.State.Pid}}", name)
		if err != nil {
			return ""
		}
		if pid := strings.TrimSpace(string(pidOutput)); pid != "" && pid != "0" {
			return pid
		}
		time.Sleep(5 * time.Millisecond)
	}
	return ""
}

// containsSecurityOpt accepts either engine's spelling of no-new-privileges.
func containsSecurityOpt(options []string) bool {
	for _, option := range options {
		if strings.HasPrefix(option, "no-new-privileges") {
			return true
		}
	}
	return false
}

// verifyPrivilegeState is the native privilege attestation: the kernel's own
// record inside the running container. Any effective or bounding capability,
// or a missing no-new-privileges, refuses the launch - regardless of what the
// engine says it was asked for.
func verifyPrivilegeState(ctx context.Context, engine, name string) error {
	output, err := engineCommand(ctx, engine, childenv.Environment(), "exec", name, "cat", "/proc/self/status")
	if err != nil {
		return fmt.Errorf("sandbox privilege boundary cannot be verified")
	}
	want := map[string]string{"CapEff": "0000000000000000", "CapBnd": "0000000000000000", "NoNewPrivs": "1"}
	for _, line := range strings.Split(string(output), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if expected, tracked := want[key]; tracked {
			if strings.TrimSpace(value) != expected {
				return fmt.Errorf("sandbox privilege boundary was not applied")
			}
			delete(want, key)
		}
	}
	if len(want) != 0 {
		return fmt.Errorf("sandbox privilege boundary cannot be verified")
	}
	return nil
}

// verifyEnforcedLimits runs once the container is up: the kernel's record
// exists only while the container runs, and the peer must never see a first
// byte of output from an unverified boundary.
func verifyEnforcedLimits(ctx context.Context, engine, name string, policy middleware.ContainerSandbox) error {
	pid := runningInitPID(ctx, engine, name)
	if pid == "" {
		return fmt.Errorf("sandbox enforced limits cannot be verified")
	}
	group, err := cgroupV2Path(pid)
	if err != nil {
		return err
	}
	limits := map[string]string{
		"memory.max":      strconv.FormatUint(policy.MemoryBytes, 10),
		"memory.swap.max": "0",
		"cpu.max":         strconv.FormatUint(uint64(policy.CPUs)*100000, 10) + " 100000",
		"pids.max":        strconv.FormatUint(uint64(policy.Pids), 10),
	}
	for file, want := range limits {
		raw, err := os.ReadFile(filepath.Join(group, file))
		if err != nil {
			return fmt.Errorf("sandbox enforced limits cannot be verified")
		}
		if got := strings.TrimSpace(string(raw)); got != want {
			return fmt.Errorf("sandbox enforced %s limit was not applied", file)
		}
	}
	return nil
}

// immutableImageIdentity accepts exactly one full content digest, in either
// form engines report it - the docker-style "sha256:<hex>" or the bare
// 64-hex native podman ID - and returns the canonical form. A short or
// otherwise ambiguous identifier is refused: the image behind this run must
// be the one cached and inspected, byte for byte.
func immutableImageIdentity(id string) (string, error) {
	hex := strings.TrimSpace(id)
	hex = strings.TrimPrefix(hex, "sha256:")
	hex = strings.ToLower(hex)
	if len(hex) != 64 {
		return "", fmt.Errorf("sandbox requires a cached Linux container image")
	}
	for _, r := range hex {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return "", fmt.Errorf("sandbox requires a cached Linux container image")
		}
	}
	return "sha256:" + hex, nil
}

// verifyLocalEngineEndpoint requires an engine that runs locally: the
// boundary evidence this package reads - the kernel's cgroup record and the
// guest files - exists only on the machine that runs the container.
func verifyLocalEngineEndpoint(ctx context.Context, engine string) error {
	if engineIsPodmanCLI(engine) {
		// podman's own CLI has no docker-style context; its info record is
		// the locality evidence.
		output, err := engineCommand(ctx, engine, childenv.Environment(), "info", "--format", "{{json .}}")
		if err != nil {
			return fmt.Errorf("sandbox requires a local engine endpoint")
		}
		record := string(output)
		if strings.Contains(record, `"serviceIsRemote":true`) {
			return fmt.Errorf("sandbox requires a local engine endpoint")
		}
		return nil
	}
	endpoint, err := engineCommand(ctx, engine, childenv.Environment(), "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if err != nil {
		return err
	}
	address := strings.TrimSpace(string(endpoint))
	if !strings.HasPrefix(address, "unix://") && !strings.HasPrefix(address, "npipe://") {
		return fmt.Errorf("sandbox requires a local engine endpoint")
	}
	return nil
}

// verifyMountTree reads the kernel's own mount tree inside the running
// container and refuses any mount strictly under a protected root: the
// boundary is the actual tree, not the declared arguments - a recursive bind
// that leaked a host nested mount must not survive this check.
func verifyMountTree(ctx context.Context, engine, name string) error {
	output, err := engineCommand(ctx, engine, childenv.Environment(), "exec", name, "cat", "/proc/self/mountinfo")
	if err != nil {
		return fmt.Errorf("sandbox mount tree cannot be verified")
	}
	roots := []string{GuestWorkspace, "/home/matrix"}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Split(line, " ")
		if len(fields) < 5 {
			continue
		}
		target := mountinfoPath(fields[4])
		for _, root := range roots {
			if target != root && strings.HasPrefix(target, root+"/") {
				return fmt.Errorf("sandbox mount tree leaks a nested mount under %s", root)
			}
		}
	}
	return nil
}

// mountinfoPath decodes the octal escapes a mountinfo path carries.
func mountinfoPath(escaped string) string {
	var b strings.Builder
	for i := 0; i < len(escaped); i++ {
		if escaped[i] == '\\' && i+3 < len(escaped) {
			var value byte
			ok := true
			for _, r := range []byte{escaped[i+1], escaped[i+2], escaped[i+3]} {
				if r < '0' || r > '7' {
					ok = false
					break
				}
				value = value*8 + (r - '0')
			}
			if ok {
				b.WriteByte(value)
				i += 3
				continue
			}
		}
		b.WriteByte(escaped[i])
	}
	return filepath.Clean(b.String())
}

// cgroupV2Path resolves the container init process's control group in the
// host hierarchy.
func cgroupV2Path(pid string) (string, error) {
	raw, err := os.ReadFile(filepath.Join("/proc", pid, "cgroup"))
	if err != nil {
		return "", fmt.Errorf("sandbox enforced limits cannot be verified")
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if rest, ok := strings.CutPrefix(line, "0::"); ok {
			group := filepath.Join("/sys/fs/cgroup", strings.TrimPrefix(rest, "/"))
			if info, err := os.Stat(group); err == nil && info.IsDir() {
				return group, nil
			}
		}
	}
	return "", fmt.Errorf("sandbox enforced limits cannot be verified")
}

func verifyBoundary(ctx context.Context, engine, name string, launch Launch) error {
	policy := launch.Policy
	output, err := engineCommand(ctx, engine, childenv.Environment(), "inspect", "--format", "{{json .HostConfig}}", name)
	if err != nil {
		return err
	}
	var cfg struct {
		ReadonlyRootfs bool
		Privileged     bool
		NetworkMode    string
		Memory         uint64
		MemorySwap     uint64
		NanoCpus       uint64
		PidsLimit      uint32
		CapDrop        []string
		SecurityOpt    []string
	}
	if json.Unmarshal(output, &cfg) != nil {
		return fmt.Errorf("sandbox boundary cannot be verified")
	}
	if !cfg.ReadonlyRootfs || cfg.Privileged || cfg.NetworkMode != policy.Network {
		return fmt.Errorf("sandbox root/network boundary was not applied")
	}
	if !matchesResources(cfg.Memory, cfg.MemorySwap, cfg.NanoCpus, policy) || cfg.PidsLimit != policy.Pids {
		return fmt.Errorf("sandbox resource limits were not applied")
	}
	// The engines spell the privilege policy differently - podman expands a
	// dropped capability set and omits the ":true" - so the shape check only
	// requires the policy to be present. The criterion is the kernel's own
	// record, read from the running container below.
	if len(cfg.CapDrop) == 0 || !containsSecurityOpt(cfg.SecurityOpt) {
		return fmt.Errorf("sandbox privilege boundary was not applied")
	}

	return verifyMountBoundary(ctx, engine, name, launch)
}

func contains(values []string, desired string) bool {
	for _, value := range values {
		if value == desired {
			return true
		}
	}
	return false
}

func matchesResources(memory, swap, cpus uint64, policy middleware.ContainerSandbox) bool {
	return memory == policy.MemoryBytes && swap == policy.MemoryBytes && cpus == uint64(policy.CPUs)*1000000000
}
