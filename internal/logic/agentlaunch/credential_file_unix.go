//go:build !windows

package agentlaunch

import (
	"fmt"
	"os"
	"syscall"
)

// validateCredentialFileOwner requires the sealed file to belong to the
// runtime's own user and to be invisible to everyone else, the same rule the
// agent's own probe enforces.
func validateCredentialFileOwner(info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if ok && int(stat.Uid) != os.Getuid() {
		return fmt.Errorf("the credential reference must belong to the runtime user")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("the credential reference must be owner-only (mode 0600 or 0400)")
	}
	return nil
}
