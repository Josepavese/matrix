# Matrix Zed ACP Compliance Notes

Last reviewed: 2026-12-24 against stable ACP v1 schema `schema-v1.39.1` and ACP v2 Preview `schema-v2.0.0-beta.9`.

Matrix follows the Zed Agent Client Protocol documented at
https://agentclientprotocol.com/protocol/overview. The current
method and feature inventory is
[`protocol_coverage.md`](protocol_coverage.md).

## Matrix position

ACP is a first-class coding-agent protocol behind Matrix's protocol-neutral
boundary. Channels never emit ACP methods directly. The adapter reports live
provider capabilities, rejects unsupported optional content before creating a
session, and never simulates an unavailable lifecycle primitive.

The project-wide
[`ZERO-LEGACY`](governance/zero_legacy_governance.md) policy applies to ACP
wire evolution. Matrix accepts `agentCapabilities`, stable `{methodId}`
authentication, and the current stable session contracts. It does not retry a
retired credential payload or read a retired initialization alias.

## Stable coverage

The ACP package and adapter cover the stable v1 communication and session lifecycle surface:

- initialization, agent-owned authentication, and capability-gated logout;
- session new/load/resume/list/delete/close, prompt/cancel, mode and config
  selection, plus capability-gated `session/options` and `session/set_title`;
- session updates (including `session_info_update` titles in both generations)
  and permission requests;
- filesystem reads/writes;
- terminal create/output/wait/kill/release;
- JSON-RPC request cancellation;
- stable text/resource-link prompt content and capability-gated image, audio,
  and embedded resource content;
- stdio MCP configuration plus capability-gated HTTP and SSE configuration;
- paginated session discovery and stable `additionalDirectories` handling;
- the stable client system prompt on session creation and restoration, delivered
  only when the agent advertises it and with the advertised mode.

V1 plan operations and child sessions are optional capabilities and remain
unadvertised. Matrix projects baseline plan checklists and parent-session events.

`session/set_config_option` is preferred when a session returns config options.
`session/set_mode` remains a separate stable ACP operation and is used when a
session exposes modes instead.

`session/update` remains authoritative for streamed output. Before returning
from prompt/load, Matrix delivers the updates already received, bounded by the
caller context and connection lifetime. A short idle observation also accepts
updates arriving immediately after the response; it never truncates a queued
final just because an observer took more than 250 ms.

The per-session delivery queue is bounded. Overflow fails the connection with
`acp notification delivery overflow`; partial output cannot turn that failure
into success. Existing calls sharing that connection fail, and new calls are
refused. Canceled observer registrations cannot pass queued updates to the next
turn. For ACP v2, connection failure also interrupts the wait after prompt
acknowledgement. Matrix does not recover answers from a harness's private
database/API or substitute reasoning for final output.

Adjacent compatible text chunks may share one observer callback. Their exact
text and whitespace are concatenated in receive order; message IDs, phases,
metadata, content annotations and observer registrations are merge barriers.
Opaque content extensions survive in `RawContent`. Distinct updates remain
limited to 256 queued entries and retained input bytes, including a callback in
flight, to the transport's 32 MiB frame budget. Control/tool updates never merge.

## ACP v2 preview

ACP v2 remains an upstream draft. Matrix negotiates it when the peer does: the
initialize request asks for the highest supported generation and falls back to
version 1 when the peer refuses it. A per-agent pin can force version 1.

The adapter follows the negotiated generation for method names and capability
reporting: version 2 uses `auth/login`/`auth/logout`, removes `session/load` and
`session/set_mode`, and reports its operations and content as `draft`; version 1
keeps the stable names and labels. The negotiated generation is exposed as
`protocol_version` in the capability report and as `provider_protocol_version`
in `matrix agent doctor`.

A peer that declares version 2 while sending the version 1 `info` or
`capabilities` payload fails initialize explicitly; Matrix does not silently
treat it as a conforming version 2 agent. The supported recovery is the
per-agent version 1 pin (`matrix agent protocol-version <agent-id> 1`), which
makes the handshake and the reported generation observable and reversible.

Live qualification against released peers is recorded in
[`protocol_coverage.md`](protocol_coverage.md). It is a preview, not a stable
promotion: version 1 remains served and no version 2-only path is introduced.

## Capability rules

- Text and `resource_link` are baseline prompt types.
- Image, audio, and embedded resource blocks fail before `session/new` unless
  their `promptCapabilities` flags are true.
- HTTP/SSE MCP endpoints fail before `session/new` unless their
  `mcpCapabilities` flags are true.
- `additionalDirectories` is sent only when the stable session capability is
  present, and every supplied path must be absolute.
- Filesystem and terminal client methods are advertised only when Matrix has the
  corresponding host backend.
- Unknown incoming methods return JSON-RPC `-32601` unless an explicit Matrix
  extension handler owns them.

## No `side` primitive

ACP does not define `side`, `session/side`, or a hidden side-session method.
Matrix `sidecar` context is projected through ordinary prompt content and
`_meta`. A provider branch uses the explicitly named draft `session/fork`
action only when advertised. Mid-turn context injection remains provider-bound
and cannot be inferred from baseline ACP.

## Experimental boundary

`session/fork` is draft and is reported as such. It is available only through
the explicit fork workflow, never as a fallback.

Provider configuration, model selection, NES/document events, elicitation,
MCP-over-ACP, and Streamable HTTP are draft or unstable. Matrix does not claim
them as stable coverage. Any experiment must be separately named, non-default,
capability-gated, and removable under ZERO-LEGACY governance.

## Verification

Protocol changes require package wire tests, adapter capability/projection
tests, governance, and a real provider smoke when runtime behavior changes:

```bash
go run ./scripts/governance_check --manifest governance/manifest.toml
go test ./pkg/zedacp ./internal/providers/agents
MATRIX_SMOKE_TEST=1 go test ./tests/integration -run TestSmoke_RealACPProviderLifecycleCompliance -v -count=1 -timeout 20m
```

Current notice/compaction, v2 patch/lifecycle and request-validation evidence is
recorded in [the protocol coverage ledger](protocol_coverage.md). Schema release
versions are distinct from the stable wire protocol version, which remains 1.
