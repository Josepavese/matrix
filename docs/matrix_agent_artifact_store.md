# Agent artifact store and regenerable software

This page describes the contract Matrix offers so that many PAL homes can run the
same installed agent software without keeping one copy each, and so a consumer can
leave that software out of a data backup without losing recoverability.

It is a contract about *software* Matrix installed from the governed agent
registry. It does not change the Vault, the run surface, the protocol behaviour of
any agent, or any consumer's backup policy: it gives the consumer the facts and
the restore path to make its own policy.

## Why the store exists

An ACP-registry binary install downloads a verified archive and extracts it under
the PAL home (`<home>/agents/<agent_id>`). That makes every home, and therefore
every worker in a Hub, carry its own copy of the same bytes. Measured on one
deployment, that copy dominated the data set: eight worker homes held the same
~185 MB agent tree each, and a Hub backup peak exceeded the free space it had.

The store is the smallest generic change that fixes the duplication without
weakening any integrity evidence:

- the bytes are addressed by the same sha256 Matrix already verifies against the
  registry index, so a store generation is *the* artifact a verified install
  would have extracted;
- each PAL home keeps a small reference to a generation instead of the software;
- the inventory and restore commands make the software reproducible, which is
  what allows a consumer to exclude it from a backup.

## Roles: one publisher, many consumers

The store is written by one publisher role and read by consumers. That split is
the security boundary:

- `matrix agent store publish <agent_id> --store <root> --json` ensures the exact
  archive SHA-256 from the governed registry exists and returns its verified
  `generation.digest`. It reuses a matching verified tree without downloading.
  A missing generation is downloaded, verified, staged and published. Binary
  distributions require a valid registry SHA-256.
- `matrix install <agent_id> --store <root> [--digest <sha256>]` registers the
  agent for this PAL home but points it at the verification store generation. It
  never downloads, never extracts, and never copies the software into the home.
  Without `--digest`, Matrix requires the exact digest published by the current
  registry for this platform. If that generation is absent, the error includes
  the required digest. An explicit digest keeps the offline install path.

Publishing requires write permission on the store. Installing from it requires
that the runtime user **cannot** write the store: a store the runtime user can
modify cannot prove that the bytes it serves are the bytes the publisher verified,
so the consumer role fails closed instead of trusting it. The check covers the
store root and the layout directories that decide what a generation contains
(`blobs`, `blobs/sha256`, `generations`); the remediation is to publish from a
different account or mount the store read-only for the runtime user.
Publishing creates missing layout directories privately and preserves the
mode and access policy of existing directories. On POSIX, the publisher
copies the `generations/` directory's group and other read bits onto both
metadata files for every new generation. Private stores write `0600` files.
Pass `--owner-only-metadata` to `matrix agent store publish` to create those
two records at `0600` regardless of the directory reader bits, so a publisher
can validate a new generation before granting a consumer group access. The
option applies only when the generation is first created: a replay preserves
existing metadata and access policy and reuses the verified tree without a
second download. Previously shared generations keep their own policy.
For group sharing, the publisher provisions the store root, `blobs/`,
`blobs/sha256/` and `generations/` with the consumer group and mode `2750`.
The setgid directory gives new metadata that group and the read policy gives
it mode `0640`. Keep `tmp/` private. Sealed blobs are reachable through the
shared layout. Per-home references keep mode `0600`.

Same-digest publication preserves existing metadata. To share older
generations, the publisher grants the consumer group access to both existing
metadata files once. Windows access is governed by the deployment's ACLs.

Matrix does not, and cannot, enforce that separation in the filesystem. That is a
deployment property: the operating system's ownership, mount options or ACLs
decide it. What Matrix does is refuse to proceed when it can see that the property
does not hold.

### Store layout

```
<root>/
  blobs/sha256/<digest>/...          extracted, read-only generation tree
  generations/<digest>.json          generation metadata (agent, version, platform, launcher, args)
  generations/<digest>.manifest.json tree manifest (path, mode, size, sha256) and its digest
  tmp/                               publish staging, publisher only
```

- `<digest>` is the lowercase sha256 of the published archive, the same value the
  registry index published and Matrix verified before extracting.
- Publication is atomic: the tree is staged, sealed (write bits removed; launchers
  stay executable), manifested and renamed into place, and only then are the
  metadata files written. The publisher and garbage collector share a
  cross-process lock. A busy writer returns a retryable error. Re-publishing
  the same generation is idempotent. A different tree or different immutable
  fields under the same digest is refused.
- `matrix agent store verify <digest> --store <root>` recomputes the tree manifest
  from the store and compares it exactly with the published one. This is an offline
  proof of the software's bytes; it does not need the network or the registry.

### Consumer state

A store-backed install writes two small records, never software:

- the Vault record (`configs` + Vault metadata) now carries the absolute launcher
  path inside the store generation and an `ArtifactReference` naming the store,
  digest, tree-manifest digest, launcher, version and platform;
- `<home>/configs/agent_references.json` maps agent id to that same reference, so
  garbage collection and a consumer backup can see which digests this home still
  needs without opening the Vault.

Install and uninstall mutations share a per-home lock. The launcher and
metadata are committed in one Vault transaction. During a store-backed update,
the reference document protects both generations until the commit is observed.
If the commit cannot be observed, retry the same install to resolve its reference
against the Vault. The collector retains both generations while it is unresolved.
Upgrade the collector before rolling out consumers that write pending references.

Both are deliberately outside the software directory: a backup that keeps
`configs/` and the Vault keeps everything needed to reinstall, and can drop
`<home>/agents/`.

## Commands

Publisher side:

```bash
matrix agent store publish claude --store /srv/matrix/store
matrix agent store publish claude --store /srv/matrix/store --owner-only-metadata
matrix agent store list --store /srv/matrix/store
matrix agent store verify <digest> --store /srv/matrix/store
matrix agent store usage --store /srv/matrix/store --home /home/a/.local/share/matrix --home /home/b/.local/share/matrix
matrix agent store gc --store /srv/matrix/store --home /home/a/.local/share/matrix --home /home/b/.local/share/matrix
```

`--store` defaults to `$MATRIX_AGENT_STORE` on every store subcommand. `gc` is a
dry run by default and deletes only with `--apply`; it refuses to run without at
least one `--home`, because it must know every home whose references to keep. It
never deletes a referenced generation, and it also removes publish staging older
than one hour. As a guard against a wrong home list, `--apply` is also refused
when the given homes carry no store reference at all: `--allow-empty-refs`
confirms that the store really is unused.

`usage` answers the question `gc` only answers one slice of: how large is the
store, and who still needs it. It measures every generation on disk, counts it
exactly once, and classifies its bytes by how many of the named homes reference
it: **exclusive** (exactly one), **shared** (two or more) and **reclaimable**
(none, so the next `gc` pass would delete them). Publish staging is reported
apart because it is work in flight. The three buckets add up to the measured
total by construction, and the per-generation lines are the evidence behind the
totals. Like `gc`, it requires at least one `--home`: a measurement that does not
know every home would report live software as reclaimable.

Consumer side:

```bash
matrix install claude --store /srv/matrix/store           # resolve the current registry digest
matrix install claude --store /srv/matrix/store --digest <sha256>   # exact generation
matrix agent inventory --json
matrix agent verify claude
matrix agent restore --inventory inventory.json --store /srv/matrix/store --dry-run
matrix agent prune claude            # dry run: report reclaimable per-home bytes
matrix agent prune claude --apply    # delete only the superseded per-home copy
```

- `matrix agent inventory` is deterministic and secret-free: agents sorted by id,
  environment reduced to variable names, no install timestamps and no values. It is
  a document a consumer can compare across homes (`matrix agent inventory --json`).
- `matrix agent verify` reports `store_tree` for store-backed agents (full offline
  tree verification) and `recorded_evidence` for per-home installs. The second
  method proves the launcher exists and that the install recorded a verified
  digest; it does **not** re-prove the bytes offline. A store-backed agent whose
  store the runtime user can write is reported as `store_writable`: the tree was
  measured and matched at the time of the check, but those bytes can be swapped
  afterwards, so it is a point-in-time observation and never verifies. Each result
  carries a `remedy` when Matrix knows the command or deployment change that would
  turn it into a re-proven result; `--strict` exits non-zero unless every agent is
  fully verified.
- `matrix agent restore` installs from a verified store generation when the
  inventory says the agent is store-backed, otherwise from the governed registry.
  It refuses to substitute a different registry version unless
  `--allow-version-drift` is passed, and `--dry-run` reports without downloading or
  writing.
- `matrix agent prune` reclaims a per-home copy only after the recorded store
  generation verifies *and* the agent still points at it. It is a dry run by
  default, removes only the software directory, and keeps the Vault record and the
  store reference: the agent stays installed from the store.

## Using the store to shrink a consumer backup

The store changes what a backup has to contain, not the backup policy: the
consumer decides. A deployment that wants the benefit does this once per store and
per home:

1. As the publisher account, publish each binary agent for each platform:
   `matrix agent store publish <agent_id> --store <root>`.
2. As the runtime user of each home, reinstall the agent from the store:
   `matrix install <agent_id> --store <root>`, then reclaim the old per-home copy:
   `matrix agent prune <agent_id> --apply`.
3. Keep `configs/` and the Vault in the data backup; exclude `agents/` from it.
4. Restore with `matrix agent restore --inventory <inventory.json> --store <root>`
   (or, for registry installs, `matrix agent restore --all`), then verify with
   `matrix agent verify --strict`.

No savings are declared here before measurement. After adoption, measure with
`matrix agent store usage --home <every home>`: it reports the store footprint
split into exclusive, shared and reclaimable bytes, the per-generation reference
counts, and publish staging apart. The per-home copies that are still there are
measured with `du -sb <home>/agents`, and `matrix agent prune` reports the bytes
it would free for the agents it can actually reclaim. What a data backup has to
carry afterwards is the store (outside every home) plus `configs/` and the Vault,
so the number to compare against a backup budget is derived from those measured
sizes, not from the size the deployment had before.

## Limits (stated explicitly)

- **Cross-home immutability is a deployment property.** Matrix validates the
  permissions it can see (mode bits and, on Unix, ownership) and refuses a store
  writable by the runtime user. On platforms where ownership cannot be proven
  (Windows), an owner-writable store is treated as writable, so a Windows
  deployment must make the store read-only for the runtime account.
- **A store generation belongs to one platform.** `linux-x86_64`,
  `darwin-aarch64`, … are separate trees because registry artifacts are
  platform-specific. A store can hold many platform generations side by side.
- **The verified unit is the archive, and the tree is what Matrix can prove.**
  Extraction reuses the existing archive provider, which silently drops unsafe
  archive entries (symlinks, hardlinks, absolute paths) instead of extracting them.
  A hostile *launcher* entry therefore fails closed (the launcher is missing), but a
  hostile non-launcher entry is dropped and the reduced tree is what the generation
  publishes and verifies. The tree manifest therefore describes exactly the bytes
  that exist in the store, not the discarded archive entries.
- **No hardlink or symlink conversion.** The store does not link a home's copy to a
  generation: it copies verified bytes once at publish time, and homes only
  reference. Converting an existing per-home install is the explicit sequence
  publish → install from store → prune; Matrix never rewrites or deletes a home's
  software on its own.
- **Garbage collection is deployment-coordinated.** `gc` trusts the `--home`
  paths it is given. A home whose reference file is not passed can have its
  generation reclaimed. Run `gc` dry first, keep the home list in the deployment
  runbook and quiesce reference-changing installs and uninstalls during
  `gc --apply`. The empty-reference guard refuses `--apply` when the list
  yields no reference at all, but it cannot know about a home it was never told
  about.
- **A store-backed home depends on the store being mounted.** If the store is
  unavailable, the agent cannot launch; that is a visible launch failure, not a
  silent fallback to an old copy. The Vault traffic, sessions and agent records
  are unaffected, and `matrix agent verify` reports the store-backed agent as not
  verified until the store is reachable again.
- **No removal of consumer data.** `prune` deletes only the software directory of
  an agent that already runs from a verified store generation, and only with
  `--apply`. The Vault, agent configuration, sessions, artifacts and backups are
  not touched. Matrix does not change the Hub's backup configuration.
- **Matrix verifies declarations, not agent behaviour.** The store strengthens the
  provenance of the installed bytes; it does not and cannot prove what an agent
  does at runtime, which requests it sends, or what a provider does with them.
- **A single account cannot produce a consumer-verified store.** The publisher
  must write the store and the runtime user must not, so an installation where one
  account does both cannot reach `store_tree`. It is not silently trusted: the
  bytes are still measured and reported as `store_writable`, with the deployment
  fix as the remedy. Reaching a durable verdict needs a second account or a
  read-only mount for the runtime user.
- **The measurement is not the backup peak.** `usage` measures this store and the
  references of the homes it is given. Another product's backup peak also depends
  on its compression, its exclude rules and what it does with the store path, none
  of which Matrix reads or controls.

## Related

- [Using Agents](wiki/Using-Agents.md) — agent installation and configuration.
- [CLI Reference](wiki/CLI-Reference.md) — command syntax.
- [Deployment policy](matrix_deployment_policy.md) — PAL homes and service layout.
