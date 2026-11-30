package agentmgr

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Josepavese/matrix/internal/logic/agentcfg"
	"github.com/Josepavese/matrix/internal/logic/agentstore"
	"github.com/Josepavese/matrix/internal/middleware"
)

var errTestStoreCommit = errors.New("injected vault commit failure")

type storeCommitFault struct {
	middleware.Storage
	loseReply bool
	failed    bool
}

func (s *storeCommitFault) Get(key string) ([]byte, error) {
	if s.failed && s.loseReply {
		return nil, errors.New("broker disconnected")
	}
	return s.Storage.Get(key)
}

func (s *storeCommitFault) SetBatch(values map[string][]byte) error {
	if s.loseReply {
		atomic, ok := s.Storage.(middleware.AtomicStorage)
		if !ok {
			return errors.New("fixture vault is not transactional")
		}
		if err := atomic.SetBatch(values); err != nil {
			return err
		}
	}
	s.failed = true
	return errTestStoreCommit
}

func TestStoreInstallCommitFailurePreservesTheCurrentInstallation(t *testing.T) {
	const id = "opencode"
	first := publishStoreFixture(t, id, "1.0.0")
	second := publishStoreFixture(t, id, "2.0.0")
	inst, vault, home, _ := newStoreInstaller(t, "https://example.invalid")
	ctx := t.Context()
	if err := inst.InstallFromStore(ctx, id, first.root, first.digest); err != nil {
		t.Fatal(err)
	}
	inst.storage = &storeCommitFault{Storage: vault}
	if err := inst.InstallFromStore(ctx, id, second.root, second.digest); !errors.Is(err, errTestStoreCommit) {
		t.Fatalf("install error = %v", err)
	}
	assertStoreInstall(t, vault, home, first)
}

func TestStoreInstallLostCommitReplyProtectsBothGenerationsUntilRetry(t *testing.T) {
	const id = "opencode"
	first := publishStoreFixture(t, id, "1.0.0")
	second := publishStoreFixture(t, id, "2.0.0")
	inst, vault, home, _ := newStoreInstaller(t, "https://example.invalid")
	ctx := t.Context()
	if err := inst.InstallFromStore(ctx, id, first.root, first.digest); err != nil {
		t.Fatal(err)
	}
	inst.storage = &storeCommitFault{Storage: vault, loseReply: true}
	if err := inst.InstallFromStore(ctx, id, second.root, second.digest); !errors.Is(err, errTestStoreCommit) {
		t.Fatalf("install error = %v", err)
	}
	retained, err := agentstore.LoadRefSet([]string{home})
	if _, ok := retained[first.digest]; err != nil || !ok {
		t.Fatalf("old generation lost protection: %+v, %v", retained, err)
	}
	if _, ok := retained[second.digest]; !ok {
		t.Fatalf("committed generation lost protection: %+v", retained)
	}

	inst.storage = vault
	if err := inst.InstallFromStore(ctx, id, second.root, second.digest); err != nil {
		t.Fatal(err)
	}
	assertStoreInstall(t, vault, home, second)
}

func assertStoreInstall(t *testing.T, vault middleware.Storage, home string, fixture storeFixture) {
	t.Helper()
	id := fixture.generation.AgentID
	entry, err := agentcfg.LoadEntry(vault, id)
	if err != nil || entry.Config.Command != fixture.launcherPath() {
		t.Fatalf("launcher = %q, %v", entry.Config.Command, err)
	}
	meta, err := agentcfg.LoadMeta(vault, id)
	if err != nil || meta.Reference == nil || meta.Reference.Digest != fixture.digest || meta.Version != fixture.generation.Version {
		t.Fatalf("metadata = %+v, %v", meta, err)
	}
	refs, err := agentstore.ReadReferences(home)
	if err != nil || refs.Agents[id].Digest != fixture.digest || len(refs.Pending) != 0 {
		t.Fatalf("references = %+v, %v", refs, err)
	}
}

func TestLocalInstallVaultFailureRestoresThePreviousLauncher(t *testing.T) {
	const id = "opencode"
	const cmd = "./opencode"
	active := startFakeRegistryEntry(t, publishRealDigest, cmd, map[string]string{"opencode": "previous launcher"})
	inst, vault, baseDir, tempDir := newTestInstaller(t, active.registryURL())
	if err := inst.Install(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	candidate := startFakeRegistryEntry(t, publishRealDigest, cmd, map[string]string{"opencode": "candidate launcher"})
	inst.registry = NewRegistryClient(inst.net, candidate.registryURL())
	inst.registry.goos, inst.registry.arch = "linux", "amd64"
	inst.storage = &storeCommitFault{Storage: vault}
	if err := inst.Install(t.Context(), id); !errors.Is(err, errTestStoreCommit) {
		t.Fatalf("install error = %v", err)
	}

	body, err := os.ReadFile(filepath.Join(baseDir, id, id))
	if err != nil || string(body) != "previous launcher" {
		t.Fatalf("previous launcher = %q, %v", body, err)
	}
	meta, err := agentcfg.LoadMeta(vault, id)
	if err != nil || meta.ArtifactVerification == nil || meta.ArtifactVerification.Actual != active.digest {
		t.Fatalf("previous verification = %+v, %v", meta, err)
	}
	if entries, err := os.ReadDir(baseDir); err != nil || len(entries) != 1 || entries[0].Name() != id {
		t.Fatalf("rollback left staging: %v, %v", entries, err)
	}
	assertTemporaryDownloadRemoved(t, tempDir)
}
