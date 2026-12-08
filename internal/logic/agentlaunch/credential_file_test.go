//go:build !windows

package agentlaunch

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateCredentialFile(t *testing.T) {
	dir := t.TempDir()
	sealed := filepath.Join(dir, "owner.key")
	if err := os.WriteFile(sealed, []byte("synthetic-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCredentialFile(sealed); err != nil {
		t.Fatalf("the owner's sealed file must pass: %v", err)
	}
	readonly := filepath.Join(dir, "readonly.key")
	if err := os.WriteFile(readonly, []byte("synthetic-secret\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCredentialFile(readonly); err != nil {
		t.Fatalf("an owner-only read-only file must pass: %v", err)
	}

	group := filepath.Join(dir, "group.key")
	if err := os.WriteFile(group, []byte("synthetic-secret\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCredentialFile(group); err == nil {
		t.Fatal("a group-readable file must be refused")
	}
	if err := os.Chmod(group, 0o604); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCredentialFile(group); err == nil {
		t.Fatal("a world-readable file must be refused")
	}

	if err := os.Mkdir(filepath.Join(dir, "adir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCredentialFile(filepath.Join(dir, "adir")); err == nil {
		t.Fatal("a directory must be refused")
	}
	symlink := filepath.Join(dir, "link.key")
	if err := os.Symlink(sealed, symlink); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCredentialFile(symlink); err == nil {
		t.Fatal("a symlink must be refused")
	}
	if err := ValidateCredentialFile(filepath.Join(dir, "missing.key")); err == nil {
		t.Fatal("a missing file must be refused")
	}
	if err := ValidateCredentialFile("relative.key"); err == nil {
		t.Fatal("a relative path must be refused")
	}
	if err := ValidateCredentialFile(dir + "/./owner.key"); err == nil {
		t.Fatal("a noncanonical spelling must be refused")
	}
}
