package runconfig

import (
	"strings"
	"testing"
)

func TestNormalizeCredentialEnv(t *testing.T) {
	for _, valid := range []string{"DEEPSEEK_API_KEY_FILE", "_X", "a1"} {
		if got, err := NormalizeCredentialEnv(valid); err != nil || got != valid {
			t.Fatalf("env %q: got %q, %v", valid, got, err)
		}
	}
	for _, invalid := range []string{"", "  ", "1BAD", "WITH SPACE", "WITH=EQ", "WITH\x00NUL", strings.Repeat("A", CredentialEnvMaxBytes+1)} {
		if _, err := NormalizeCredentialEnv(invalid); err == nil {
			t.Fatalf("env %q must be refused", invalid)
		}
	}
}

func TestNormalizeCredentialPath(t *testing.T) {
	if got, err := NormalizeCredentialPath("/run/owner/7f3a.key"); err != nil || got != "/run/owner/7f3a.key" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, invalid := range []string{
		"", "relative.key", "/run/owner/../other.key", "/run/owner//other.key", "/run/owner/./x.key",
		"/run/owner/x\x00.key", strings.Repeat("/a", CredentialPathMaxBytes),
	} {
		if _, err := NormalizeCredentialPath(invalid); err == nil {
			t.Fatalf("path %q must be refused", invalid)
		}
	}
}

func TestRunCredentialDigestIdentifiesWithoutExporting(t *testing.T) {
	first := RunCredentialDigest("DEEPSEEK_API_KEY_FILE", "/run/owner/a.key")
	second := RunCredentialDigest("DEEPSEEK_API_KEY_FILE", "/run/owner/b.key")
	if first == second {
		t.Fatal("different references must digest differently")
	}
	if first == RunCredentialDigest("OTHER_FILE", "/run/owner/a.key") {
		t.Fatal("different delivery names must digest differently")
	}
	if strings.Contains(first, "a.key") || strings.Contains(first, "DEEPSEEK") {
		t.Fatal("the digest must not export the reference")
	}
}
