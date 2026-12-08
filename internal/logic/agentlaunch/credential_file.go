package agentlaunch

import (
	"fmt"
	"os"
	"path/filepath"
)

// ValidateCredentialFile checks the owner-managed sealed file a run's
// credential reference points at, at the moment the launch consumes it. The
// checks protect the credential as much as the launch: a reference that is not
// an owner-only regular file is refused rather than handed to a child, because
// the agent's own probe would reject it after the secret had already been
// exposed to a wider audience.
func ValidateCredentialFile(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return fmt.Errorf("the credential reference must be a canonical absolute path")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("credential reference is not readable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("the credential reference must be a regular file")
	}
	return validateCredentialFileOwner(info)
}
