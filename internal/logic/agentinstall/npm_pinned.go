package agentinstall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/agentcfg"
)

// The frozen npm distribution path: an exact package version is materialized
// through the ordinary install path, the installed closure is inventoried one
// file at a time, and the aggregate identity is what the operator approved.
// Starting the peer resolves nothing and downloads nothing: it runs the
// inventoried entry and refuses when the evidence is absent or mismatched.

// InventoryFileName is the read-only evidence the install leaves behind.
const InventoryFileName = "matrix-artifact-inventory.json"

// PinnedNPM is the operator-approved freeze of one npm distribution.
type PinnedNPM struct {
	Package       string
	Version       string
	Entry         string // relative to the agent directory
	ClosureSHA256 string // optional operator pin of the aggregate identity
	// Source optionally names the install source instead of the registry -
	// a local tarball for an air-gapped or fixture install. The inventory and
	// the verification are the same either way.
	Source string
}

// Spec is the exact install source: the pinned version, or the named source.
func (p PinnedNPM) Spec() string {
	if strings.TrimSpace(p.Source) != "" {
		return p.Source
	}
	return p.Package + "@" + p.Version
}

// Inventory is the read-only verified inventory of one installed closure,
// bound to the executable the worker runs.
type Inventory struct {
	Package       string          `json:"package"`
	Version       string          `json:"version"`
	Entry         string          `json:"entry"`
	EntrySHA256   string          `json:"entry_sha256"`
	ClosureSHA256 string          `json:"closure_sha256"`
	Files         []InventoryFile `json:"files"`
}

// InventoryFile is one inventoried file.
type InventoryFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// InstallPinnedNPM materializes the exact pinned version and registers the
// inventoried entry as the launcher. No npx, no resolution at launch.
func InstallPinnedNPM(ctx context.Context, cfg Config, pin PinnedNPM, register func(agentcfg.Config, *agentcfg.ArtifactVerification) error) error {
	if pin.Package == "" || pin.Version == "" || pin.Entry == "" {
		return fmt.Errorf("frozen npm distribution requires package, exact version and entry")
	}
	nodePath, npmPath, err := runtimes(cfg.Process)
	if err != nil {
		return err
	}
	fmt.Printf("Installing frozen npm ACP provider '%s@%s' into %s\n", pin.Package, pin.Version, cfg.Target)
	spec := pin.Spec()
	var verification *agentcfg.ArtifactVerification
	installation := agentcfg.Config{
		Command: nodePath, Args: []string{filepath.Join(cfg.Target, filepath.FromSlash(pin.Entry))},
		Env: cfg.Env, Kind: "acp", Transport: "stdio",
	}
	err = ReplaceDirectory(cfg.FS, cfg.Target, func(staging string) error {
		if err := installPackage(ctx, npmInstall{process: cfg.Process, npmPath: npmPath, staging: staging, pkg: spec}); err != nil {
			return err
		}
		entryPath := filepath.Join(staging, filepath.FromSlash(pin.Entry))
		if _, err := cfg.FS.Stat(entryPath); err != nil {
			return fmt.Errorf("frozen npm entrypoint missing after install: %w", err)
		}
		inventory, err := InventoryClosure(staging, pin)
		if err != nil {
			return err
		}
		if err := WriteInventory(staging, inventory); err != nil {
			return err
		}
		verification = verificationFor(pin, inventory)
		verification.Closure = cfg.Target
		// A pinned identity must match or the install refuses; without a pin
		// the computed identity is recorded for the owner to approve.
		if pin.ClosureSHA256 != "" && verification.Status != agentcfg.ArtifactVerified {
			return fmt.Errorf("frozen npm closure %s@%s does not match the approved identity: %s", pin.Package, pin.Version, verification.Describe())
		}
		return nil
	}, func() error {
		return register(installation, verification)
	})
	return err
}

// InventoryClosure measures the installed closure one file at a time. The
// aggregate identity is the digest of the sorted path-and-digest manifest, so
// it is stable across machines and independent of file order.
func InventoryClosure(root string, pin PinnedNPM) (Inventory, error) {
	inventory := Inventory{Package: pin.Package, Version: pin.Version, Entry: filepath.ToSlash(pin.Entry)}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		// The inventory is the evidence of the closure, never part of it.
		if filepath.ToSlash(rel) == InventoryFileName {
			return nil
		}
		digest, err := fileSHA256(path)
		if err != nil {
			return err
		}
		inventory.Files = append(inventory.Files, InventoryFile{Path: filepath.ToSlash(rel), SHA256: digest, Size: info.Size()})
		if filepath.ToSlash(rel) == filepath.ToSlash(pin.Entry) {
			inventory.EntrySHA256 = digest
		}
		return nil
	})
	if err != nil {
		return Inventory{}, err
	}
	if inventory.EntrySHA256 == "" {
		return Inventory{}, fmt.Errorf("frozen npm entrypoint %s is not part of the installed closure", pin.Entry)
	}
	sort.Slice(inventory.Files, func(i, j int) bool { return inventory.Files[i].Path < inventory.Files[j].Path })
	h := sha256.New()
	for _, file := range inventory.Files {
		fmt.Fprintf(h, "%s\x00%s\x00%d\n", file.Path, file.SHA256, file.Size)
	}
	inventory.ClosureSHA256 = hex.EncodeToString(h.Sum(nil))
	return inventory, nil
}

// WriteInventory leaves the evidence read-only: the owner's approved identity
// is not editable in place.
func WriteInventory(root string, inventory Inventory) error {
	payload, err := json.MarshalIndent(inventory, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, InventoryFileName), payload, 0o444)
}

// verificationFor is the single answer to "was the closure verified?".
func verificationFor(pin PinnedNPM, inventory Inventory) *agentcfg.ArtifactVerification {
	verification := &agentcfg.ArtifactVerification{
		Status:   agentcfg.ArtifactDigestNotPublished,
		Artifact: pin.Package + "@" + pin.Version,
		Actual:   inventory.ClosureSHA256,
	}
	if pin.ClosureSHA256 != "" {
		verification.Expected = pin.ClosureSHA256
		if pin.ClosureSHA256 == inventory.ClosureSHA256 {
			verification.Verified = true
			verification.Status = agentcfg.ArtifactVerified
		}
	}
	return verification
}

// ReadInventory returns the recorded evidence of an installed closure.
func ReadInventory(root string) (Inventory, error) {
	payload, err := os.ReadFile(filepath.Join(root, InventoryFileName))
	if err != nil {
		return Inventory{}, fmt.Errorf("artifact evidence absent: %w", err)
	}
	var recorded Inventory
	if err := json.Unmarshal(payload, &recorded); err != nil {
		return Inventory{}, fmt.Errorf("artifact evidence unreadable: %w", err)
	}
	return recorded, nil
}

// VerifyInstalledArtifact re-measures the installed closure against its
// read-only inventory. It is the start-time refusal: a peer whose evidence is
// absent or mismatched never launches.
func VerifyInstalledArtifact(root string) error {
	payload, err := os.ReadFile(filepath.Join(root, InventoryFileName))
	if err != nil {
		return fmt.Errorf("artifact evidence absent: %w", err)
	}
	var recorded Inventory
	if err := json.Unmarshal(payload, &recorded); err != nil {
		return fmt.Errorf("artifact evidence unreadable: %w", err)
	}
	current, err := InventoryClosure(root, PinnedNPM{Package: recorded.Package, Version: recorded.Version, Entry: recorded.Entry})
	if err != nil {
		return fmt.Errorf("artifact evidence mismatch: %w", err)
	}
	if current.EntrySHA256 != recorded.EntrySHA256 {
		return fmt.Errorf("artifact evidence mismatch: the installed executable changed")
	}
	if current.ClosureSHA256 != recorded.ClosureSHA256 {
		return fmt.Errorf("artifact evidence mismatch: the installed closure changed")
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
