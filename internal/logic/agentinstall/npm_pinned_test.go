package agentinstall

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/agentcfg"
	execprov "github.com/Josepavese/matrix/internal/providers/exec"
	"github.com/Josepavese/matrix/internal/providers/osfs"
)

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInventoryClosureBindsEntryAndAggregate(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "node_modules", "pkg", "dist", "index.js"), "console.log(1)")
	mustWrite(t, filepath.Join(root, "node_modules", "pkg", "package.json"), "{}")
	pin := PinnedNPM{Package: "pkg", Version: "1.0.0", Entry: "node_modules/pkg/dist/index.js"}

	first, err := InventoryClosure(root, pin)
	if err != nil {
		t.Fatal(err)
	}
	if first.EntrySHA256 == "" || first.ClosureSHA256 == "" || len(first.Files) != 2 {
		t.Fatalf("incomplete inventory: %+v", first)
	}
	second, err := InventoryClosure(root, pin)
	if err != nil {
		t.Fatal(err)
	}
	if first.ClosureSHA256 != second.ClosureSHA256 {
		t.Fatal("the aggregate identity must be stable")
	}
	// The aggregate covers the whole closure: a changed file changes it.
	mustWrite(t, filepath.Join(root, "node_modules", "pkg", "package.json"), "{\"x\":1}")
	third, err := InventoryClosure(root, pin)
	if err != nil {
		t.Fatal(err)
	}
	if third.ClosureSHA256 == first.ClosureSHA256 {
		t.Fatal("the aggregate identity must cover every file")
	}
	// An entry outside the closure is refused, not invented.
	if _, err := InventoryClosure(root, PinnedNPM{Package: "pkg", Version: "1.0.0", Entry: "missing.js"}); err == nil {
		t.Fatal("a missing entry must refuse the inventory")
	}
}

func TestVerifyInstalledArtifactRefusesAbsentAndMismatchedEvidence(t *testing.T) {
	root := t.TempDir()
	entry := filepath.Join(root, "node_modules", "pkg", "dist", "index.js")
	mustWrite(t, entry, "console.log(1)")
	mustWrite(t, filepath.Join(root, "node_modules", "pkg", "package.json"), "{}")
	pin := PinnedNPM{Package: "pkg", Version: "1.0.0", Entry: "node_modules/pkg/dist/index.js"}

	// Absent evidence refuses the start.
	if err := VerifyInstalledArtifact(root); err == nil {
		t.Fatal("absent evidence must refuse")
	}

	inventory, err := InventoryClosure(root, pin)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteInventory(root, inventory); err != nil {
		t.Fatal(err)
	}
	if err := VerifyInstalledArtifact(root); err != nil {
		t.Fatalf("verified evidence must pass: %v", err)
	}

	// A changed executable refuses the start.
	mustWrite(t, entry, "console.log(2)")
	if err := VerifyInstalledArtifact(root); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("a changed executable must refuse, got %v", err)
	}
}

// TestInstallPinnedNPMMaterializesAVerifiedClosure is the owner-led frozen
// install of the acceptance: the exact version is materialized, the inventory
// is written read-only and bound to the executable, and the registration runs
// the inventoried entry - no npx, no resolution at launch.
func TestInstallPinnedNPMMaterializesAVerifiedClosure(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm is required for the frozen install proof")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is required for the frozen install proof")
	}
	packDir := t.TempDir()
	source := t.TempDir()
	mustWrite(t, filepath.Join(source, "package.json"), `{"name":"matrix-fixture-provider","version":"1.0.0","bin":{"fixture":"index.js"}}`)
	mustWrite(t, filepath.Join(source, "index.js"), "#!/usr/bin/env node\nconsole.log('fixture')\n")
	pack := exec.Command("npm", "pack", "--pack-destination", packDir)
	pack.Dir = source
	if out, err := pack.CombinedOutput(); err != nil {
		t.Skipf("npm pack unavailable: %v %s", err, out)
	}
	tarballs, _ := filepath.Glob(filepath.Join(packDir, "*.tgz"))
	if len(tarballs) != 1 {
		t.Skip("npm pack produced no tarball")
	}

	target := filepath.Join(t.TempDir(), "agent")
	pin := PinnedNPM{Package: "matrix-fixture-provider", Version: "1.0.0", Entry: "node_modules/matrix-fixture-provider/index.js", Source: tarballs[0]}
	var registered *agentcfg.ArtifactVerification
	err := InstallPinnedNPM(context.Background(), Config{
		FS: osfs.NewFSProvider(), Process: execprov.NewProvider(), Target: target,
	}, pin, func(cfg agentcfg.Config, verification *agentcfg.ArtifactVerification) error {
		registered = verification
		if strings.Contains(cfg.Command+strings.Join(cfg.Args, " "), "npx") {
			t.Fatal("the launcher must not resolve through npx")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if registered == nil || registered.Closure != target {
		t.Fatalf("the registration must bind the materialized closure: %+v", registered)
	}
	if err := VerifyInstalledArtifact(target); err != nil {
		t.Fatalf("the installed artifact must verify: %v", err)
	}
	info, err := os.Stat(filepath.Join(target, InventoryFileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o222 != 0 {
		t.Fatalf("the inventory must be read-only, got %v", info.Mode())
	}
}
