// Package agentmgr handles agent installation, registration, and lifecycle management.
package agentmgr

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Josepavese/matrix/internal/logic/agentcfg"
	"github.com/Josepavese/matrix/internal/logic/agentidentity"
	"github.com/Josepavese/matrix/internal/logic/agentinstall"
	"github.com/Josepavese/matrix/internal/logic/matrixhome"
	"github.com/Josepavese/matrix/internal/middleware"
)

// Installer orchestrates the process of installing an agent from the ACP Registry.
type Installer struct {
	net      middleware.Network
	archive  middleware.Archive
	storage  middleware.Storage
	fs       middleware.FS
	locker   middleware.FileLocker
	proc     middleware.Process
	registry *RegistryClient
	baseDir  string
	home     string

	// progress receives human-readable progress lines. It is a field rather than
	// direct writes to stdout so that a caller offering machine-readable output
	// (a future `matrix install --json`) can send progress elsewhere and keep
	// stdout parseable.
	progress io.Writer

	// allowUnverified is the operator's explicit acceptance of a binary
	// distribution whose registry entry publishes no sha256. It is off by
	// default: an install with nothing to verify is refused, and only
	// `matrix install --allow-unverified` turns it on, for that install. The
	// override is recorded in the install evidence and logged when it is used.
	allowUnverified bool
}

// SetAllowUnverified turns the explicit opt-in for digest-less binary
// distributions on or off. It exists for the operator who has checked that the
// index publishes no digest and accepts the artifact unverified; leaving it
// alone keeps the fail-closed default.
func (inst *Installer) SetAllowUnverified(allow bool) {
	inst.allowUnverified = allow
}

// SetProgressWriter redirects human-readable install progress. A nil writer
// discards it, which is what a machine-readable caller wants.
func (inst *Installer) SetProgressWriter(w io.Writer) {
	inst.progress = w
}

// progressf writes one progress line, tolerating an installer built without a
// writer (the zero value is a silent installer, never a panicking one).
func (inst *Installer) progressf(format string, args ...any) {
	if inst.progress == nil {
		return
	}
	fmt.Fprintf(inst.progress, format, args...)
}

// InstallerConfig represents the dependencies for an Installer.
type InstallerConfig struct {
	Net      middleware.Network
	Archive  middleware.Archive
	Storage  middleware.Storage
	FS       middleware.FS
	Process  middleware.Process
	Registry *RegistryClient
	BaseDir  string
	// Home is the PAL home the installer belongs to. It is resolved when BaseDir
	// is empty; callers that override BaseDir for a test PAL may set it
	// explicitly. It names where per-home software references are recorded, so
	// an empty Home disables the store-backed paths that need one.
	Home string
}

// NewInstaller creates a new agent Installer from the given config.
func NewInstaller(cfg InstallerConfig) (*Installer, error) {
	locker, _ := cfg.FS.(middleware.FileLocker)
	home := cfg.Home
	if cfg.BaseDir == "" {
		resolved, err := matrixhome.Resolve()
		if err != nil {
			return nil, fmt.Errorf("cannot determine matrix home for agent install path: %w", err)
		}
		cfg.BaseDir = matrixhome.AgentsDir(resolved)
		if home == "" {
			home = resolved
		}
	}
	return &Installer{
		progress: os.Stdout,
		net:      cfg.Net,
		archive:  cfg.Archive,
		storage:  cfg.Storage,
		fs:       cfg.FS,
		locker:   locker,
		proc:     cfg.Process,
		registry: cfg.Registry,
		baseDir:  cfg.BaseDir,
		home:     home,
	}, nil
}

// Home returns the PAL home the installer writes per-home references into. It
// is empty when the installer was built over a bare base directory.
func (inst *Installer) Home() string {
	return inst.home
}

// RegistryClient returns the ACP registry client used by this installer.
func (inst *Installer) RegistryClient() *RegistryClient {
	return inst.registry
}

// Install fetches, downloads, extracts and registers an agent.
// Supports binary, npx, and uvx distribution types.
//
// Running it against an agent that is already installed is also the repair: a
// record whose launch arguments are empty receives the ones the index declares
// today. Package distributions refresh their launcher and arguments together.
// The caller's explicit override (agent args set/append) is preserved.
func (inst *Installer) Install(ctx context.Context, agentID string) error {
	update, err := inst.lockReferences()
	if err != nil {
		return err
	}
	if update != nil {
		defer func() { _ = update.Close() }()
	}
	existing, err := agentcfg.LoadEntry(inst.storage, agentID)
	if err != nil {
		return err
	}
	// 1. Fetch Manifest
	manifest, err := inst.registry.FetchManifest(ctx, agentID)
	if err != nil {
		return err
	}

	// 2. Resolve best distribution
	resolved, err := inst.registry.ResolveAnyDistribution(manifest)
	if err != nil {
		return err
	}

	register := func(cfg agentcfg.Config, verification *agentcfg.ArtifactVerification) error {
		if resolved.Type == "binary" && len(existing.Config.Args) > 0 {
			cfg.Args = append([]string{}, existing.Config.Args...)
		}
		existing.Config = installedConfig(existing.Config, cfg)
		return inst.registerInstall(agentID, existing, manifest, verification)
	}
	if err := inst.installResolved(ctx, registryInstall{agentID, manifest, resolved}, register); err != nil {
		return err
	}
	if update != nil {
		return update.Set(agentID, nil)
	}
	return nil
}

func (inst *Installer) registerInstall(agentID string, entry agentcfg.Entry, manifest *AgentManifest, verification *agentcfg.ArtifactVerification) error {
	meta := agentcfg.Meta{
		ID:                   manifest.ID,
		Name:                 manifest.Name,
		Version:              manifest.Version,
		Description:          manifest.Description,
		Repository:           manifest.Repository,
		Website:              manifest.Website,
		Authors:              manifest.Authors,
		License:              manifest.License,
		Icon:                 manifest.Icon,
		DistTypes:            manifest.DistTypes(),
		ArtifactVerification: verification,
	}
	return agentcfg.SaveInstallation(inst.storage, agentID, entry, meta)
}

// installedConfig applies the distribution's launcher while retaining local
// policy fields that still apply to the installed ACP provider.
func installedConfig(previous, next agentcfg.Config) agentcfg.Config {
	next.Active = previous.Active
	next.EnvIsolation = previous.EnvIsolation
	next.ProtocolVersion = previous.ProtocolVersion
	next.SystemPrompt = previous.SystemPrompt
	next.SystemPromptMode = previous.SystemPromptMode
	return next
}

type installRegistration func(agentcfg.Config, *agentcfg.ArtifactVerification) error

type registryInstall struct {
	agentID  string
	manifest *AgentManifest
	dist     *ResolvedDist
}

func (inst *Installer) installResolved(ctx context.Context, plan registryInstall, register installRegistration) error {
	manifest, resolved := plan.manifest, plan.dist
	if resolved.Type == "binary" {
		return inst.installBinary(ctx, manifest, resolved.Args, register)
	}
	if resolved.Type != "npx" && resolved.Type != "uvx" {
		return fmt.Errorf("unsupported distribution type: %s", resolved.Type)
	}
	// A frozen npm distribution is materialized and verified through the
	// ordinary install path: exact version, inventoried closure, aggregate
	// identity pinned by the operator. Starting the peer resolves nothing.
	if dist := manifest.Distribution.Npx; dist.Frozen() {
		inst.progressf("Installing frozen npm agent '%s' (%s@%s)\n", manifest.ID, dist.Package, dist.Version)
		target, err := agentinstall.AgentDir(inst.baseDir, plan.agentID)
		if err != nil {
			return err
		}
		return agentinstall.InstallPinnedNPM(ctx, agentinstall.Config{
			FS: inst.fs, Process: inst.proc, Target: target, Env: agentinstall.EnvSlice(dist.Env),
		}, agentinstall.PinnedNPM{
			Package: dist.Package, Version: dist.Version, Entry: dist.Entry, ClosureSHA256: dist.ClosureSHA256,
		}, register)
	}
	if manifest.Distribution.Npx == nil || !agentidentity.IsCanonicalCodexPackage(manifest.Distribution.Npx.Package) {
		inst.progressf("Registering %s agent '%s' (v%s) via %s\n", resolved.Type, manifest.ID, manifest.Version, resolved.Type)
		return register(agentcfg.Config{
			Command: resolved.Command, Args: resolved.Args, Env: resolved.Env,
			Kind: "acp", Transport: "stdio",
		}, artifactVerificationNotApplicable())
	}
	target, err := agentinstall.AgentDir(inst.baseDir, plan.agentID)
	if err != nil {
		return err
	}
	return agentinstall.InstallCanonicalCodex(ctx, agentinstall.Config{
		FS: inst.fs, Process: inst.proc, Target: target,
		Package: manifest.Distribution.Npx.Package, Env: agentinstall.EnvSlice(manifest.Distribution.Npx.Env),
	}, func(cfg agentcfg.Config) error { return register(cfg, artifactVerificationNotApplicable()) })
}

// installBinary activates only a verified tree with its own launcher.
func (inst *Installer) installBinary(ctx context.Context, manifest *AgentManifest, args []string, register installRegistration) error {
	dist, err := inst.registry.ResolveDistribution(manifest)
	if err != nil {
		return err
	}
	agentPath, err := agentinstall.AgentDir(inst.baseDir, manifest.ID)
	if err != nil {
		return err
	}
	binaryPath, err := agentinstall.ResolveLauncherPath(agentPath, dist.Cmd)
	if err != nil {
		return fmt.Errorf("refusing %s: %w", manifest.ID, err)
	}

	var verification *agentcfg.ArtifactVerification
	cfg := agentcfg.Config{Command: binaryPath, Args: args, Kind: "acp", Transport: "stdio"}
	return agentinstall.ReplaceDirectory(inst.fs, agentPath, func(staging string) error {
		var extractErr error
		verification, extractErr = inst.fetchVerifiedArchive(ctx, manifest, staging, dist)
		if extractErr != nil {
			return extractErr
		}
		stagedLauncher, err := agentinstall.ResolveLauncherPath(staging, dist.Cmd)
		if err != nil {
			return err
		}
		return inst.requireExtractedLauncher(manifest.ID, dist.Cmd, stagedLauncher)
	}, func() error { return register(cfg, verification) })
}

// requireExtractedLauncher proves the launcher the index names really is inside
// the extracted agent directory. It is the last gate before registration: a cmd
// that resolves inside the directory but matches nothing in the archive would
// otherwise register an agent that cannot start.
func (inst *Installer) requireExtractedLauncher(agentID, cmd, resolved string) error {
	info, err := inst.fs.Stat(resolved)
	if err != nil {
		return fmt.Errorf("agent %q: the registry index publishes cmd %q, but %s does not exist after extraction; refusing to register the agent", agentID, cmd, resolved)
	}
	if info.IsDir() {
		return fmt.Errorf("agent %q: the registry index publishes cmd %q, which resolves to the directory %s; refusing to register the agent", agentID, cmd, resolved)
	}
	return nil
}

// fetchVerifiedArchive downloads the artifact the index publishes, refuses it
// unless its digest matches, and only then extracts it into agentPath. The
// temporary download is always removed, on every outcome.
func (inst *Installer) fetchVerifiedArchive(ctx context.Context, manifest *AgentManifest, agentPath string, dist *BinaryDist) (*agentcfg.ArtifactVerification, error) {
	if err := inst.registry.validateArtifactURL(dist.Archive); err != nil {
		return nil, err
	}
	tmpFile, cleanup, err := inst.downloadArchive(ctx, manifest.ID, manifest.Version, dist.Archive)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	// Refuse a digest mismatch before extracting any bytes into staging.
	verification, err := inst.verifyArtifact(manifest.ID, tmpFile, inst.registry.PlatformKey(), dist)
	if err != nil {
		return nil, err
	}

	inst.progressf("Extracting to %s...\n", agentPath)
	if err := inst.archive.Extract(tmpFile, agentPath); err != nil {
		return nil, fmt.Errorf("extraction failed: %w", err)
	}

	return verification, nil
}

// Each download owns a private directory even when another caller is fetching
// the same agent and version. The original URL is passed to the HTTP provider.
func (inst *Installer) downloadArchive(ctx context.Context, agentID, version, archiveURL string) (string, func(), error) {
	path, err := agentinstall.TempArchive(inst.fs.TempDir(), agentID, version, archiveURL)
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Join(filepath.Dir(path), "matrix-agent-"+rand.Text())
	if err := inst.fs.MkdirAll(dir, 0o700); err != nil {
		return "", nil, fmt.Errorf("create download staging: %w", err)
	}
	cleanup := func() { _ = inst.fs.RemoveAll(dir) }
	target := filepath.Join(dir, filepath.Base(path))
	inst.progressf("Downloading %s %s from %s...\n", agentID, version, archiveURL)
	if err := inst.net.Download(ctx, archiveURL, target); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("download failed: %w", err)
	}
	return target, cleanup, nil
}

// Uninstall removes the agent's files and its registration from the Vault.
func (inst *Installer) Uninstall(_ context.Context, agentID string) error {
	update, err := inst.lockReferences()
	if err != nil {
		return err
	}
	if update != nil {
		defer func() { _ = update.Close() }()
	}
	// 1. Remove files
	agentPath, err := agentinstall.AgentDir(inst.baseDir, agentID)
	if err != nil {
		return err
	}
	if _, err := inst.fs.Stat(agentPath); err == nil {
		inst.progressf("Removing agent directory %s...\n", agentPath)
		if err := inst.fs.RemoveAll(agentPath); err != nil {
			return fmt.Errorf("failed to remove agent directory: %w", err)
		}
	}

	// 2. Remove config + metadata from Vault
	inst.progressf("Removing agent %s from Vault...\n", agentID)
	if err := agentcfg.DeleteEntry(inst.storage, agentID); err != nil {
		return fmt.Errorf("failed to remove agent config: %w", err)
	}
	if err := agentcfg.DeleteMeta(inst.storage, agentID); err != nil {
		return fmt.Errorf("failed to remove agent metadata: %w", err)
	}
	if update != nil {
		return update.Set(agentID, nil)
	}
	return nil
}
