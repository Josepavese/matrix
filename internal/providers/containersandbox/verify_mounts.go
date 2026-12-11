package containersandbox

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Josepavese/matrix/internal/logic/childenv"
	"github.com/Josepavese/matrix/internal/middleware"
)

func verifyMountBoundary(ctx context.Context, engine, name string, launch Launch) error {
	policy := launch.Policy
	output, err := engineCommand(ctx, engine, childenv.Environment(), "inspect", "--format", "{{json .}}", name)
	if err != nil {
		return err
	}
	var container struct {
		Config struct{ User string }
		Mounts []struct {
			Type, Destination string
			RW                bool
		}
		HostConfig struct{ LogConfig struct{ Type string } }
	}
	if json.Unmarshal(output, &container) != nil {
		return fmt.Errorf("sandbox mounts cannot be verified")
	}
	if container.Config.User != policy.User || container.HostConfig.LogConfig.Type != "none" {
		return fmt.Errorf("sandbox user/log retention was not applied")
	}
	declared, err := declaredMountDestinations(launch.FileMounts, launch.SocketMounts)
	if err != nil {
		return err
	}
	if len(container.Mounts) != len(declared) {
		return fmt.Errorf("sandbox contains undeclared persistent mounts")
	}
	seen := map[string]bool{}
	for _, mount := range container.Mounts {
		if err := verifyMountDestination(mount.Type, mount.Destination, mount.RW, policy); err != nil {
			if !declaredRuntimeFile(mount, declared) {
				return err
			}
		}
		seen[mount.Destination] = true
	}
	if len(seen) != len(declared) {
		return fmt.Errorf("sandbox mount destinations overlap")
	}
	return nil
}

// declaredMountDestinations is the declared set: the workspace boundary pair
// plus the explicitly named runtime files, each at its own absolute path.
func declaredMountDestinations(fileMounts, socketMounts []string) (map[string]bool, error) {
	declared := map[string]bool{GuestWorkspace: true, "/home/matrix": true}
	for _, source := range fileMounts {
		resolved, err := regularFileMount(source)
		if err != nil {
			return nil, err
		}
		if declared[resolved] {
			return nil, fmt.Errorf("sandbox mount destinations overlap")
		}
		declared[resolved] = true
	}
	for _, source := range socketMounts {
		resolved, err := socketMount(source)
		if err != nil {
			return nil, err
		}
		if declared[resolved] {
			return nil, fmt.Errorf("sandbox mount destinations overlap")
		}
		declared[resolved] = true
	}
	return declared, nil
}

// declaredRuntimeFile reports whether a mount is an admitted runtime file
// projection: its own read-only bind at its own declared path.
func declaredRuntimeFile(mount struct {
	Type, Destination string
	RW                bool
}, declared map[string]bool) bool {
	return declared[mount.Destination] && mount.Type == "bind" && !mount.RW
}

func verifyMountDestination(kind, destination string, writable bool, policy middleware.ContainerSandbox) error {
	if kind != "bind" {
		return fmt.Errorf("sandbox persistent mount is not a declared bind")
	}
	switch destination {
	case GuestWorkspace:
		if writable != (policy.WorkspaceAccess == "workspace-write") {
			return fmt.Errorf("sandbox workspace access was not applied")
		}
	case "/home/matrix":
		if !writable {
			return fmt.Errorf("sandbox session state is not writable")
		}
	default:
		return fmt.Errorf("sandbox exposes an undeclared destination")
	}
	return nil
}
