package agentmgr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Josepavese/matrix/internal/logic/agentcfg"
	"github.com/Josepavese/matrix/internal/logic/agentstore"
)

// RegistryManifest fetches the governed registry entry for one agent. It is the
// read path the store commands use for drift checks; the installer itself keeps
// using the registry client directly.
func (inst *Installer) RegistryManifest(ctx context.Context, agentID string) (*AgentManifest, error) {
	return inst.registry.FetchManifest(ctx, agentID)
}

// PlatformKey is the registry platform key the current build resolves
// distributions for (for example linux-x86_64).
func (inst *Installer) PlatformKey() string {
	return inst.registry.PlatformKey()
}

// PublishToStore ensures the current registry artifact is present. A verified
// generation is reused without downloading the archive again. Optional publish
// options apply only when the generation is first created; a replay returns
// the existing records and does not download the archive again.
func (inst *Installer) PublishToStore(ctx context.Context, agentID, storeRoot string, options ...agentstore.PublishOptions) (agentstore.Generation, error) {
	opts := agentstore.PublishOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	expected, err := inst.registryGeneration(ctx, agentID)
	if err != nil {
		return agentstore.Generation{}, err
	}
	store, err := agentstore.OpenPublisher(storeRoot, inst.home, inst.locker)
	if err != nil {
		return agentstore.Generation{}, err
	}
	existing, err := store.MatchGeneration(expected)
	if !errors.Is(err, agentstore.ErrGenerationMissing) {
		return existing, err
	}
	tmpFile, cleanup, err := inst.downloadArchive(ctx, expected.AgentID, expected.Version, expected.Artifact)
	if err != nil {
		return agentstore.Generation{}, err
	}
	defer cleanup()
	return store.WithPublishOptions(opts).PublishArchive(inst.archive, tmpFile, expected.Digest, expected)
}

// registryGeneration selects a binary distribution and requires a valid archive
// digest. Publisher and consumer use the same declaration for an exact match.
func (inst *Installer) registryGeneration(ctx context.Context, agentID string) (agentstore.Generation, error) {
	manifest, err := inst.registry.FetchManifest(ctx, agentID)
	if err != nil {
		return agentstore.Generation{}, err
	}
	dist, err := inst.registry.ResolveDistribution(manifest)
	if err != nil {
		return agentstore.Generation{}, fmt.Errorf("agent %q has no binary distribution for the store: %w", manifest.ID, err)
	}
	digest := strings.ToLower(strings.TrimSpace(dist.SHA256))
	platform := inst.registry.PlatformKey()
	if !isHexSHA256(digest) {
		return agentstore.Generation{}, fmt.Errorf("refusing %q: the registry index publishes no valid sha256 for %s (%s); the store only carries verified bytes", manifest.ID, dist.Archive, platform)
	}
	if err := inst.registry.validateArtifactURL(dist.Archive); err != nil {
		return agentstore.Generation{}, err
	}
	resolved, err := inst.registry.ResolveAnyDistribution(manifest)
	if err != nil {
		return agentstore.Generation{}, err
	}
	return agentstore.Generation{
		AgentID: manifest.ID, Version: manifest.Version, Platform: platform,
		Artifact: dist.Archive, Digest: digest, Launcher: dist.Cmd, Args: resolved.Args,
		License: manifest.License, Repository: manifest.Repository,
	}, nil
}

// ResolveStoreGeneration verifies the exact archive digest declared by the
// current registry on this platform. A version label alone carries no identity.
func (inst *Installer) ResolveStoreGeneration(ctx context.Context, agentID, storeRoot string) (agentstore.Generation, error) {
	expected, err := inst.registryGeneration(ctx, agentID)
	if err != nil {
		return agentstore.Generation{}, err
	}
	store, err := agentstore.OpenConsumer(storeRoot, inst.home)
	if err != nil {
		return agentstore.Generation{}, err
	}
	resolved, err := store.MatchGeneration(expected)
	if errors.Is(err, agentstore.ErrGenerationMissing) {
		return agentstore.Generation{}, fmt.Errorf("%w: store %s has no verified generation for %s %s (%s) at digest %s; publish it first with `matrix agent store publish %s --store %s`", err, store.Root(), agentID, expected.Version, expected.Platform, expected.Digest, agentID, store.Root())
	}
	return resolved, err
}

// InstallFromStore registers an agent whose software is a verified generation of
// the shared immutable store instead of a copy under this PAL home. It never
// touches the network: the generation is verified against the digest-addressed
// store, and the per-home reference is the only state written beside the Vault
// record.
func (inst *Installer) InstallFromStore(ctx context.Context, agentID, storeRoot, digest string) error {
	_ = ctx
	if strings.TrimSpace(inst.home) == "" {
		return fmt.Errorf("cannot record a store reference for %q: the installer has no PAL home", agentID)
	}
	store, err := agentstore.OpenConsumer(storeRoot, inst.home)
	if err != nil {
		return err
	}
	gen, err := store.Get(digest)
	if err != nil {
		return err
	}
	if gen.AgentID != agentID {
		return fmt.Errorf("store generation %s belongs to agent %q, not %q", gen.Digest, gen.AgentID, agentID)
	}
	platform := inst.registry.PlatformKey()
	if gen.Platform != platform {
		return fmt.Errorf("store generation %s was published for %s, but this host resolves %s; publish a generation for this platform", gen.Digest, gen.Platform, platform)
	}
	if err := store.Verify(digest); err != nil {
		return fmt.Errorf("store generation %s failed verification; refusing to install %q: %w", digest, agentID, err)
	}
	blobDir, err := store.BlobDir(digest)
	if err != nil {
		return err
	}
	launcher, err := storedLauncherPath(blobDir, gen.Launcher)
	if err != nil {
		return err
	}
	if err := inst.saveStoreRecord(gen, store.Root(), launcher); err != nil {
		return err
	}
	inst.progressf("Installed %s %s from store generation %s (launcher %s)\n", gen.AgentID, gen.Version, gen.Digest, launcher)
	return nil
}

// storedLauncherPath resolves the generation launcher inside its published
// tree, refusing absolute or escaping values, and proves it is a regular file.
func storedLauncherPath(blobDir, launcher string) (string, error) {
	launcher = strings.TrimSpace(launcher)
	if launcher == "" || filepath.IsAbs(launcher) {
		return "", fmt.Errorf("store generation publishes launcher %q, which is empty or absolute; refusing to install", launcher)
	}
	clean := filepath.Clean(filepath.FromSlash(launcher))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("store generation launcher %q escapes the published tree; refusing to install", launcher)
	}
	path := filepath.Join(blobDir, clean)
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("store generation launcher %s is missing: %w", path, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("store generation launcher %s is a directory, not a program", path)
	}
	return path, nil
}

// saveStoreRecord protects both generations until the atomic Vault commit is
// observed. An interrupted or uncertain commit leaves both safe from GC.
func (inst *Installer) saveStoreRecord(gen agentstore.Generation, root, launcher string) error {
	update, err := agentstore.LockReferences(inst.home, inst.locker)
	if err != nil {
		return err
	}
	defer func() { _ = update.Close() }()

	entry, err := agentcfg.LoadEntry(inst.storage, gen.AgentID)
	if err != nil {
		return err
	}
	meta, err := agentcfg.LoadMeta(inst.storage, gen.AgentID)
	if err != nil {
		return err
	}
	previous := meta.Reference
	meta = storeInstallMeta(meta, gen, root)
	if err := update.Prepare(gen.AgentID, previous, *meta.Reference); err != nil {
		return err
	}
	entry.Config = installedConfig(entry.Config, agentcfg.Config{
		Command: launcher, Args: append([]string{}, gen.Args...), Kind: "acp", Transport: "stdio",
	})
	if err := agentcfg.SaveInstallation(inst.storage, gen.AgentID, entry, meta); err != nil {
		if errors.Is(err, agentcfg.ErrInstallationCommitUnknown) {
			return err
		}
		return errors.Join(err, update.Set(gen.AgentID, previous))
	}
	return update.Set(gen.AgentID, meta.Reference)
}

func storeInstallMeta(meta agentcfg.Meta, gen agentstore.Generation, root string) agentcfg.Meta {
	meta.ID = gen.AgentID
	if meta.Name == "" {
		meta.Name = gen.AgentID
	}
	meta.Version = gen.Version
	meta.Repository = gen.Repository
	meta.License = gen.License
	meta.ArtifactVerification = &agentcfg.ArtifactVerification{
		Verified: true, Status: agentcfg.ArtifactVerified, Platform: gen.Platform,
		Artifact: gen.Artifact, Expected: gen.Digest, Actual: gen.Digest, VerifiedAt: gen.PublishedAt,
	}
	meta.Reference = &agentcfg.ArtifactReference{
		Store: root, Digest: gen.Digest, TreeManifestSHA256: gen.TreeManifestSHA256,
		Launcher: gen.Launcher, Version: gen.Version, Platform: gen.Platform, InstalledAt: time.Now().UTC(),
	}
	return meta
}

// lockReferences serializes local, store-backed and uninstall mutations to the
// same PAL home. Installers without a PAL home have no reference document.
func (inst *Installer) lockReferences() (*agentstore.ReferenceUpdate, error) {
	if strings.TrimSpace(inst.home) == "" {
		return nil, nil
	}
	return agentstore.LockReferences(inst.home, inst.locker)
}
