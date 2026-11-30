package agentstore

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/agentcfg"
	"github.com/Josepavese/matrix/internal/middleware"
)

// References is the per-home reference document. Pending attempts protect their
// candidate generation until the Vault outcome has been resolved.
type References struct {
	SchemaVersion int                                   `json:"schema_version"`
	Agents        map[string]agentcfg.ArtifactReference `json:"agents"`
	Pending       map[string]agentcfg.ArtifactReference `json:"pending,omitempty"`
}

// ReadReferences reads the per-home reference document. A missing file is an
// empty document, not an error; malformed JSON is never silently reset.
func ReadReferences(palHome string) (References, error) {
	home := strings.TrimSpace(palHome)
	if home == "" {
		return References{}, fmt.Errorf("PAL home is required to read agent references")
	}
	path := ReferencePath(home)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return References{SchemaVersion: SchemaVersion, Agents: map[string]agentcfg.ArtifactReference{}}, nil
		}
		return References{}, fmt.Errorf("read agent references %s: %w", path, err)
	}
	var refs References
	if err := json.Unmarshal(data, &refs); err != nil {
		return References{}, fmt.Errorf("decode agent references %s: %w", path, err)
	}
	if refs.Agents == nil {
		refs.Agents = map[string]agentcfg.ArtifactReference{}
	}
	return refs, nil
}

// ReferenceUpdate holds the entire home's reference document under the same
// cross-process lock through the Vault update. The caller must close it.
type ReferenceUpdate struct {
	path  string
	lease io.Closer
	refs  References
}

func LockReferences(palHome string, locker middleware.FileLocker) (*ReferenceUpdate, error) {
	home := strings.TrimSpace(palHome)
	if home == "" {
		return nil, fmt.Errorf("PAL home is required to update agent references")
	}
	path := ReferencePath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create agent reference directory: %w", err)
	}
	lease, err := lockMutation(locker, path+".lock")
	if err != nil {
		return nil, err
	}
	refs, err := ReadReferences(home)
	if err != nil {
		_ = lease.Close()
		return nil, err
	}
	return &ReferenceUpdate{path: path, lease: lease, refs: refs}, nil
}

func (u *ReferenceUpdate) Close() error { return u.lease.Close() }

// Prepare preserves the Vault's current reference and protects the candidate
// from GC before the Vault can commit it. The Vault also resolves any pending
// attempt left by an interrupted call for this agent.
func (u *ReferenceUpdate) Prepare(agentID string, current *agentcfg.ArtifactReference, next agentcfg.ArtifactReference) error {
	if u.refs.Pending == nil {
		u.refs.Pending = make(map[string]agentcfg.ArtifactReference)
	}
	u.refs.Pending[agentID] = next
	u.setActive(agentID, current)
	return u.save()
}

// Set records the Vault's observed result and releases any pending protection.
func (u *ReferenceUpdate) Set(agentID string, ref *agentcfg.ArtifactReference) error {
	if strings.TrimSpace(agentID) == "" {
		return fmt.Errorf("agent id is required to update an agent reference")
	}
	if ref == nil {
		_, active := u.refs.Agents[agentID]
		_, pending := u.refs.Pending[agentID]
		if !active && !pending {
			return nil
		}
	}
	delete(u.refs.Pending, agentID)
	u.setActive(agentID, ref)
	return u.save()
}

func (u *ReferenceUpdate) setActive(agentID string, ref *agentcfg.ArtifactReference) {
	if ref == nil {
		delete(u.refs.Agents, agentID)
	} else {
		u.refs.Agents[agentID] = *ref
	}
}

func (u *ReferenceUpdate) save() error {
	u.refs.SchemaVersion = SchemaVersion
	return writeJSONAtomic(u.path, u.refs, privateMetadataMode)
}

// LoadRefSet unions the digests referenced by every given PAL home.
func LoadRefSet(homes []string) (RefSet, error) {
	fanout, err := LoadRefFanout(homes)
	if err != nil {
		return nil, err
	}
	refs := make(RefSet, len(fanout))
	for digest := range fanout {
		refs[digest] = struct{}{}
	}
	return refs, nil
}

// LoadRefFanout counts, per digest, how many of the given PAL homes reference
// it. A measurement needs the count rather than the union: a generation one
// home needs and a generation two homes share are different amounts of work to
// retire, and only the count tells them apart.
func LoadRefFanout(homes []string) (map[string]int, error) {
	fanout := make(map[string]int, len(homes))
	for _, home := range homes {
		references, err := ReadReferences(home)
		if err != nil {
			return nil, err
		}
		digests := make(RefSet, len(references.Agents)+len(references.Pending))
		for _, entries := range []map[string]agentcfg.ArtifactReference{references.Agents, references.Pending} {
			for _, ref := range entries {
				if ref.Digest != "" {
					digests[ref.Digest] = struct{}{}
				}
			}
		}
		for digest := range digests {
			fanout[digest]++
		}
	}
	return fanout, nil
}
