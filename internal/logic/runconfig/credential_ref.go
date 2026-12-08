package runconfig

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// The run credential reference is the contract of issue #34: an authenticated
// submitter binds an owner-managed credential reference to exactly one run and
// the ACP child process that serves it. Only the reference crosses the launch
// boundary. The value never enters Matrix: it lives in the owner's sealed
// file, and Matrix records digests of the reference, never the reference or
// the value.

// CredentialEnvMaxBytes bounds the environment name a reference is delivered
// under.
const CredentialEnvMaxBytes = 256

// CredentialPathMaxBytes bounds the referenced path.
const CredentialPathMaxBytes = 4096

var credentialEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// NormalizeCredentialEnv validates the environment name a run's credential
// reference is delivered under. The name is the agent's own configuration
// surface; the worker pins which names may carry a reference at all.
func NormalizeCredentialEnv(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", fmt.Errorf("credential_ref.env must not be empty")
	case len(name) > CredentialEnvMaxBytes:
		return "", fmt.Errorf("credential_ref.env exceeds %d bytes", CredentialEnvMaxBytes)
	case !credentialEnvName.MatchString(name):
		return "", fmt.Errorf("credential_ref.env must be an environment variable name")
	}
	return name, nil
}

// NormalizeCredentialPath validates the referenced path. The reference is an
// exact absolute path to the owner's sealed file: no traversal spellings, no
// relative names, nothing a check and a later read could disagree on.
func NormalizeCredentialPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	switch {
	case path == "":
		return "", fmt.Errorf("credential_ref.path must not be empty")
	case strings.ContainsRune(path, 0):
		return "", fmt.Errorf("credential_ref.path must not contain NUL")
	case len(path) > CredentialPathMaxBytes:
		return "", fmt.Errorf("credential_ref.path exceeds %d bytes", CredentialPathMaxBytes)
	case !filepath.IsAbs(path):
		return "", fmt.Errorf("credential_ref.path must be an absolute path")
	case filepath.Clean(path) != path:
		return "", fmt.Errorf("credential_ref.path must be a canonical absolute path")
	}
	return path, nil
}

// RunCredentialDigest identifies a credential reference in traces without
// exporting it: the digest covers the delivery name and the referenced path,
// and neither value is recoverable from it.
func RunCredentialDigest(env, path string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(env+"\x00"+path)))
}
