package containersandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/childenv"
)

// engineProfile is what the engine says about itself: the platform and the
// one qualified rootless shape. A compatibility API response is never proof
// that limits are supported or missing - the enforced limits are read from
// the kernel for the actual container, and refuse the launch when they cannot
// be verified.
type engineProfile struct {
	rootless bool
	podman   bool
}

// keepIDUserNamespace reports whether the qualified rootless profile must map
// the launch UID to itself, so the host listener observes the connecting
// worker's own UID on the approved Unix socket.
func (p engineProfile) keepIDUserNamespace() bool {
	return p.rootless && p.podman
}

func inspectEngineProfile(ctx context.Context, engine string) (engineProfile, error) {
	output, err := engineCommand(ctx, engine, childenv.Environment(), "info", "--format", `{"os":{{json .OSType}},"security":{{json .SecurityOptions}}}`)
	if err != nil {
		return engineProfile{}, err
	}
	var info struct {
		OS       string
		Security []string
	}
	if json.Unmarshal(output, &info) != nil {
		return engineProfile{}, fmt.Errorf("sandbox engine profile unavailable")
	}
	if info.OS != "linux" {
		return engineProfile{}, fmt.Errorf("sandbox engine is not running Linux containers")
	}
	profile := engineProfile{}
	for _, option := range info.Security {
		if strings.Contains(option, "rootless") {
			profile.rootless = true
		}
	}
	// The engine's own version record names the implementation; a
	// compatibility API surface does not.
	versions, err := engineCommand(ctx, engine, childenv.Environment(), "version", "--format", "{{json .Server.Components}}")
	if err == nil {
		var components []struct{ Name string }
		if json.Unmarshal(versions, &components) == nil {
			for _, component := range components {
				if strings.Contains(strings.ToLower(component.Name), "podman") {
					profile.podman = true
				}
			}
		}
	}
	return profile, nil
}
