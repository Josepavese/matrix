package agentmgr

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/Josepavese/matrix/internal/logic/agentidentity"
	"github.com/Josepavese/matrix/internal/logic/agentinstall"
	"github.com/Josepavese/matrix/internal/middleware"
)

// RegistryIndex represents the top-level structure of the ACP Registry CDN.
type RegistryIndex struct {
	Version string          `json:"version"`
	Agents  []AgentManifest `json:"agents"`
}

// AgentManifest holds all metadata and distribution info for a registry agent.
type AgentManifest struct {
	ID           string               `json:"id"`
	Name         string               `json:"name"`
	Version      string               `json:"version"`
	Description  string               `json:"description"`
	Repository   string               `json:"repository,omitempty"`
	Website      string               `json:"website,omitempty"`
	Authors      []string             `json:"authors,omitempty"`
	License      string               `json:"license,omitempty"`
	Icon         string               `json:"icon,omitempty"`
	Distribution RegistryDistribution `json:"distribution"`
}

// DistTypes returns the available distribution types for this agent.
func (m *AgentManifest) DistTypes() []string {
	var types []string
	if len(m.Distribution.Binary) > 0 {
		types = append(types, "binary")
	}
	if m.Distribution.Npx != nil {
		types = append(types, "npx")
	}
	if m.Distribution.Uvx != nil {
		types = append(types, "uvx")
	}
	return types
}

// RegistryDistribution holds all distribution types for a given agent.
type RegistryDistribution struct {
	Binary map[string]BinaryDist `json:"binary,omitempty"`
	Npx    *NpxDist              `json:"npx,omitempty"`
	Uvx    *UvxDist              `json:"uvx,omitempty"`
}

// BinaryDist represents a platform-specific binary distribution.
type BinaryDist struct {
	Archive string   `json:"archive"`
	Cmd     string   `json:"cmd"`
	Args    []string `json:"args,omitempty"`
	// SHA256 is the digest that the registry index publishes for Archive.
	// Empty means the index publishes the distribution without a digest for
	// this platform: that is not an integrity failure, but it is not a
	// verification either, and the two outcomes stay distinguishable.
	SHA256 string `json:"sha256,omitempty"`
}

// NpxDist represents an NPX-based distribution. With Version, Entry and
// ClosureSHA256 it is a frozen distribution: the exact package version is
// materialized through the ordinary install path, the installed closure is
// inventoried, and the aggregate identity is the pin the operator approved -
// no package resolution or download ever happens when starting the peer.
type NpxDist struct {
	Package string            `json:"package"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// Version is the exact package version. Present with Entry makes the
	// distribution frozen.
	Version string `json:"version,omitempty"`
	// Entry is the executable path inside the installed closure, relative to
	// the agent directory (for example node_modules/<pkg>/dist/index.js).
	Entry string `json:"entry,omitempty"`
	// ClosureSHA256 is the operator-pinned aggregate identity of the whole
	// installed closure. Empty records the computed identity without pinning
	// it; a mismatch refuses the install.
	ClosureSHA256 string `json:"closure_sha256,omitempty"`
}

// Frozen reports whether this distribution pins an exact, materialized
// closure instead of resolving at launch.
func (d *NpxDist) Frozen() bool {
	return d != nil && strings.TrimSpace(d.Version) != "" && strings.TrimSpace(d.Entry) != ""
}

// UvxDist represents a UVX-based distribution.
type UvxDist struct {
	Package string            `json:"package"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// ResolvedDist represents a resolved distribution ready for installation.
type ResolvedDist struct {
	Type    string // "binary", "npx", "uvx"
	Command string // "" for binary (resolved later), "npx"/"uvx" otherwise
	// Args are the launcher arguments the index declares for this platform and
	// distribution. They are never empty-by-omission: a distribution that
	// declares none resolves to an empty list, so "the index said nothing" and
	// "resolution dropped what the index said" stay distinguishable.
	Args []string
	Env  []string // flattened KEY=VALUE pairs
}

// registryCache holds a cached registry index with fetch timestamp.
type registryCache struct {
	FetchedAt time.Time     `json:"fetched_at"`
	Index     RegistryIndex `json:"index"`
}

const defaultRegistryURL = "https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json"
const cacheKey = "registry.cache.index"

// RegistryClient interacts with the remote ACP Agent Registry.
type RegistryClient struct {
	net         middleware.Network
	registryURL string
	storage     middleware.Storage // optional, for caching
	cacheTTL    time.Duration
	goos        string // injected platform, defaults to runtime.GOOS
	arch        string // injected platform, defaults to runtime.GOARCH
}

// NewRegistryClient creates a client without caching.
func NewRegistryClient(net middleware.Network, registryURL string) *RegistryClient {
	if registryURL == "" {
		registryURL = defaultRegistryURL
	}
	return &RegistryClient{
		net:         net,
		registryURL: registryURL,
		cacheTTL:    time.Hour,
		goos:        runtime.GOOS,
		arch:        runtime.GOARCH,
	}
}

// NewCachingRegistryClient creates a client that caches the registry index in the vault.
func NewCachingRegistryClient(net middleware.Network, registryURL string, storage middleware.Storage) *RegistryClient {
	if registryURL == "" {
		registryURL = defaultRegistryURL
	}
	return &RegistryClient{
		net:         net,
		registryURL: registryURL,
		storage:     storage,
		cacheTTL:    time.Hour,
		goos:        runtime.GOOS,
		arch:        runtime.GOARCH,
	}
}

// FetchIndex returns the full registry index from the network.
func (c *RegistryClient) FetchIndex(ctx context.Context) (RegistryIndex, error) {
	var index RegistryIndex
	if err := c.net.FetchJSON(ctx, c.registryURL, &index); err != nil {
		return RegistryIndex{}, fmt.Errorf("failed to fetch registry index: %w", err)
	}
	return index, nil
}

func (c *RegistryClient) validateArtifactURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("registry artifact URL is invalid or contains credentials")
	}
	if strings.HasPrefix(strings.ToLower(c.registryURL), "https://") && parsed.Scheme != "https" {
		return fmt.Errorf("HTTPS registry artifact URL must use HTTPS: %s", raw)
	}
	return nil
}

// FetchIndexCached tries the cache first, falls back to network, then stale cache.
func (c *RegistryClient) FetchIndexCached(ctx context.Context) (RegistryIndex, error) {
	// Try fresh cache
	if c.storage != nil {
		if cached, ok := c.loadCache(); ok {
			if time.Since(cached.FetchedAt) < c.cacheTTL {
				return cached.Index, nil
			}
		}
	}

	// Fetch from network
	index, err := c.FetchIndex(ctx)
	if err != nil {
		// Return stale cache if available
		if c.storage != nil {
			if cached, ok := c.loadCache(); ok {
				return cached.Index, nil
			}
		}
		return RegistryIndex{}, err
	}

	// Store in cache
	if c.storage != nil {
		c.saveCache(index)
	}

	return index, nil
}

// FetchManifest returns the manifest for a specific agent (no cache).
func (c *RegistryClient) FetchManifest(ctx context.Context, agentID string) (*AgentManifest, error) {
	index, err := c.FetchIndex(ctx)
	if err != nil {
		return nil, err
	}
	return findAgent(index.Agents, agentID)
}

// FetchManifestCached returns the manifest for a specific agent using the cache.
func (c *RegistryClient) FetchManifestCached(ctx context.Context, agentID string) (*AgentManifest, error) {
	index, err := c.FetchIndexCached(ctx)
	if err != nil {
		return nil, err
	}
	return findAgent(index.Agents, agentID)
}

// PlatformKey returns the registry platform key for the host Matrix runs on,
// using the same mapping the registry index uses: amd64→x86_64, arm64→aarch64.
func (c *RegistryClient) PlatformKey() string {
	arch := c.arch
	switch arch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	}
	return fmt.Sprintf("%s-%s", c.goos, arch)
}

// ResolveDistribution finds the best binary distribution for the current host.
func (c *RegistryClient) ResolveDistribution(manifest *AgentManifest) (*BinaryDist, error) {
	platform := c.PlatformKey()
	dist, ok := manifest.Distribution.Binary[platform]
	if !ok {
		return nil, fmt.Errorf("no compatible binary distribution found for platform %s", platform)
	}
	return &dist, nil
}

// ResolveAnyDistribution tries binary first, then falls back to npx/uvx.
func (c *RegistryClient) ResolveAnyDistribution(manifest *AgentManifest) (*ResolvedDist, error) {
	if err := validateCanonicalProvider(manifest); err != nil {
		return nil, err
	}
	// Try binary first. The platform entry declares the launcher arguments the
	// agent program needs to speak ACP; they travel with the resolved
	// distribution so the install registers what the index publishes.
	if dist, err := c.ResolveDistribution(manifest); err == nil {
		return &ResolvedDist{Type: "binary", Args: append([]string{}, dist.Args...)}, nil
	}

	// Fallback to npx
	if manifest.Distribution.Npx != nil {
		npx := manifest.Distribution.Npx
		if err := agentinstall.ValidatePackageSpec("npx", npx.Package); err != nil {
			return nil, err
		}
		return &ResolvedDist{
			Type:    "npx",
			Command: "npx",
			Args:    append([]string{"-y", npx.Package}, npx.Args...),
			Env:     agentinstall.EnvSlice(npx.Env),
		}, nil
	}

	// Fallback to uvx
	if manifest.Distribution.Uvx != nil {
		uvx := manifest.Distribution.Uvx
		if err := agentinstall.ValidatePackageSpec("uvx", uvx.Package); err != nil {
			return nil, err
		}
		return &ResolvedDist{
			Type:    "uvx",
			Command: "uvx",
			Args:    append([]string{uvx.Package}, uvx.Args...),
			Env:     agentinstall.EnvSlice(uvx.Env),
		}, nil
	}

	return nil, fmt.Errorf("no compatible distribution found for agent '%s'", manifest.ID)
}

func findAgent(agents []AgentManifest, agentID string) (*AgentManifest, error) {
	for i := range agents {
		if agents[i].ID == agentID && agentID != agentidentity.CodexRegistryID {
			return &agents[i], nil
		}
	}
	if alias := agentidentity.CanonicalRegistryAlias(agentID); alias != "" {
		for i := range agents {
			if agents[i].ID == alias {
				return &agents[i], nil
			}
		}
	}
	return nil, fmt.Errorf("agent '%s' not found in registry%s", agentID, agentidentity.PublicAgentIDHint(agentID))
}

func validateCanonicalProvider(manifest *AgentManifest) error {
	if manifest == nil || manifest.Distribution.Npx == nil {
		return nil
	}
	return agentidentity.ValidateProviderPackage(manifest.Distribution.Npx.Package)
}

func (c *RegistryClient) loadCache() (registryCache, bool) {
	data, err := c.storage.Get(c.cacheKey())
	if err != nil || len(data) == 0 {
		return registryCache{}, false
	}
	var cache registryCache
	if err := json.Unmarshal(data, &cache); err != nil {
		return registryCache{}, false
	}
	return cache, true
}

func (c *RegistryClient) saveCache(index RegistryIndex) {
	cache := registryCache{FetchedAt: time.Now(), Index: index}
	if data, err := json.Marshal(cache); err == nil {
		_ = c.storage.Set(c.cacheKey(), data)
	}
}

func (c *RegistryClient) cacheKey() string {
	if c.registryURL == defaultRegistryURL {
		return cacheKey
	}
	return fmt.Sprintf("%s.%x", cacheKey, sha256.Sum256([]byte(c.registryURL)))
}
