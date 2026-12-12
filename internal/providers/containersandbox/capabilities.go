package containersandbox

import (
	"context"
	"fmt"
	"path/filepath"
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

// inspectEngineProfile reads the engine's own info record. Both the docker
// and the podman CLI shapes are accepted, because the qualified rootless
// profile runs on the engine's own CLI; a compatibility API response is never
// proof of anything but these declared facts.
func inspectEngineProfile(ctx context.Context, engine string) (engineProfile, error) {
	output, err := engineCommand(ctx, engine, childenv.Environment(), "info", "--format", "{{json .}}")
	if err != nil {
		return engineProfile{}, err
	}
	record := string(output)
	if !strings.Contains(record, `"OSType":"linux"`) && !strings.Contains(record, `"os":"linux"`) {
		return engineProfile{}, fmt.Errorf("sandbox engine is not running Linux containers")
	}
	return engineProfile{
		rootless: strings.Contains(record, "rootless"),
		podman:   engineIsPodmanCLI(engine),
	}, nil
}

// engineIsPodmanCLI reports whether the configured engine command is
// podman's own CLI. Only that CLI accepts the qualified rootless namespace
// mode; a compatibility CLI cannot express it.
func engineIsPodmanCLI(engine string) bool {
	return strings.Contains(strings.ToLower(filepath.Base(engine)), "podman")
}
