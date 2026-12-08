//go:build windows

package agentlaunch

import (
	"fmt"
	"os"
)

// validateCredentialFileOwner refuses on Windows: POSIX owner-only mode has no
// meaning there, and an unsupported target fails closed instead of delivering
// a credential reference under weaker rules.
func validateCredentialFileOwner(info os.FileInfo) error {
	return fmt.Errorf("credential_ref is not supported on this platform")
}
