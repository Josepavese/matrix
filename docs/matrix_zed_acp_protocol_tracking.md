# Matrix Zed ACP Protocol Tracking

Last checked: 2026-12-24.

The combined ACP/A2A feature matrix and exact upstream revisions live in
[`protocol_coverage.md`](protocol_coverage.md). This file records ACP-specific
drift decisions.

## Freshness check (2026-12-24)

Upstream moved from `schema-v1.36.1` to `schema-v1.39.1` and from
`schema-v2.0.0-beta.5` to `schema-v2.0.0-beta.9` (2026-12-22). The cumulative
method-set delta is the stable session-title and session-option surface in
both generations:

- `sessionCapabilities.title` / v2 `session.title`, `session/set_title`, and
  session titles in `session/list` and `session_info_update`
  (`schema-v1.37.0`);
- `sessionCapabilities.options` / v2 `session.options`, the read-only
  `session/options` snapshot, and the `configOptions` array on session setup
  requests (`session/new`, `session/load`, `session/resume`, and the v2
  `session/fork`) (`schema-v1.39.0`);
- `schema-v1.39.1`/beta.9 are documentation clarifications and request
  validation clarifications, with no additional method name.

Matrix adopts these surfaces in both generations: `pkg/zedacp` models the
capabilities, the setup-request `configOptions` entries with client-side
validation, `session/options` and `session/set_title`; the ACP adapter maps
the capability gates, reports `session/options` and `session/set_title` in
the live capability report (stable on v1, `draft` on v2), applies
`session_info_update` titles on v1 as well as v2, and exposes neutral title
and option-query operations. The session core exposes `/session title` and
`/session options` (also through `/v1/session-actions` as `title` and
`options`). The mock peer advertises and answers both methods so the in-repo
conformance surface stays current.

Not adopted because still unstable: session rewind, quota status/updates and
token usage. The previous snapshot's authentication-status surface remains
implemented (capability-gated `auth/status`, `auth/status_update`, and
`matrix agent doctor`'s display-safe `provider_auth_status`); the unsafe
account fields are never exported.

One pre-existing item the method-set diff surfaced, unchanged upstream and
outside this delta: `elicitation/complete` (the notification an agent sends
when a URL-mode elicitation completes) has been in the stable schema since
before the previous snapshot and Matrix recognizes only form-mode elicitations,
so that notification is dropped like any unknown one. It stays unadopted until
URL-mode elicitations join the supported surface.

A2A is unchanged since the last check: specification `v1.0.1`, SDK
`a2a-go v2.9.0`; the `v1.1.0-rc` tag remains a release candidate and Matrix
keeps serving wire version `1.0`.

### acp-v2 first: already the negotiation posture

Matrix has negotiated v2 first since the v2 surface landed: an unpinned
connection requests `protocolVersion: 2` and falls back to `1` only when the
agent refuses the number, and the per-agent `matrix agent protocol-version`
pin remains the explicit rollback. Nothing stronger is justified today:

- upstream v2 is still a preview (`v2.0.0-beta.9`); the stable wire protocol
  is still `1`, and this very release cycle stabilized a v1 feature, so v1 is
  an actively evolving baseline, not a legacy to push off;
- the two real conforming v2 peers observed (Codex ACP, Claude Agent ACP) work,
  but the known non-conforming peer (Kimi CLI) proves negotiation fallback is
  load-bearing;
- promoting v2 labels from `draft` waits for upstream v2 to leave beta; until
  then the stability report says what the upstream says.

## Version 2 adoption state (2026-11-15)

Matrix negotiates version 2 by default; it does not assume it. On a conforming
peer the live evidence is:

- Codex ACP 2.6.0: initialize, `session/new`, prompt acknowledgement with a
  terminal `state_update`, `session/resume`, `session/close`, the advertised
  system-prompt append path, a live `session/cancel` that ends with the
  cancelled stop reason, an opt-in permission command that produced its
  artifact and an opt-in `session/delete`. The permission callback itself was
  not observed because Codex executed the command without asking, including when
  the launch policy requested `approval_policy: on-request`, a writeable sandbox
  and `approvals_reviewer: user` (normalized to auto-review by the app-server);
  the callback remains covered by the mock peer.
- Claude Agent ACP 0.107.0: initialize, `session/new`, prompt with terminal
  state update, resume, close, live cancellation, a live
  `session/request_permission` that trust mode approved, `session/delete` and the
  system-prompt append path. The local OAuth session is expired and the
  operator confirms the account has no eligible Max/Pro subscription for login,
  so the prompt path runs through the operator's Anthropic-compatible gateway
  environment; the direct OAuth path is not qualified.
- Kimi CLI 1.3: declares version 2 but sends the version 1 payload, so strict
  conformance rejects the handshake. A per-agent version 1 pin is the supported
  rollback and the doctor then reports the negotiated generation.

Version 2 operations and content are reported with `stability: draft` on a
version 2 connection; version 1 remains `stability: stable`. The negotiated
generation is carried as `protocol_version` in the capability report and as
`provider_protocol_version` in the doctor handshake result. The opt-in real-peer
test is `tests/integration/acp_v2_commercial_real_test.go`; the mock peers keep
covering cancellation, terminal authentication and synthetic edge cases.

Pin and clear an agent with:

```bash
matrix agent protocol-version <agent-id> 1
matrix agent protocol-version <agent-id> --clear
```

## Stable result

From `schema-v1.32.0` to `schema-v1.35.0`, the released `meta.json` method
sets are identical. The stable schema adds capability-gated plan operations
and agent-owned child sessions. Matrix keeps the baseline v1 `plan` checklist
and parent-session events. Advertising `plan` would require handling removal
and replacing multiple identified plans. Advertising subagents would also
require lifecycle, routing and presentation of child sessions. Both
capabilities remain unset.

The SDK enforces native JSON boolean values for typed boolean config setters
and rejects unknown MCP transport types before serializing a request.
Configured system prompts continue to use the agent's advertised mode.

ACP authentication emits the stable `{methodId}` request only. The retired
credentials payload and the retired top-level `capabilities` initialization
field fail closed. Stable auth methods are agent-owned; draft env-var and
terminal auth descriptors are not exposed through the stable neutral auth
control.

Text and resource links are baseline prompt content. Image, audio, and embedded
resource content are rejected before `session/new` unless the provider
advertises the corresponding prompt capability. HTTP and SSE MCP servers are
rejected before session creation unless the matching MCP capability exists.

## Explicit experimental surface

`session/fork` remains draft. Matrix exposes it only through the named fork
action, marks it `draft` in capability reports, and requires an advertised
provider capability. It is never used as a fallback for stable lifecycle
operations.

Provider configuration, model selection, NES/document integration,
MCP-over-ACP, and Streamable HTTP remain draft or unstable. Form elicitation is
stable and opt-in. URL completion notifications are outside Matrix's supported
elicitation flow. Matrix
does not advertise them as stable runtime coverage. Promotion requires an
upstream stable contract or an explicitly named non-default experimental
surface under ZERO-LEGACY governance.

## Drift procedure

Compare the official stable `schema.json` and `meta.json` method sets with:

- `pkg/zedacp.ClientAPI` and `pkg/zedacp.Client`;
- `internal/providers/agents/default_handler.go`;
- `internal/providers/agents/acp_protocol_capabilities.go`;
- package wire tests and adapter capability-gating tests.

Any upstream replacement is a one-way migration: remove the superseded wire
shape, runtime fallback, test fixture, and active documentation in the same
change.

Current notice/compaction, v2 patch/lifecycle and request-validation evidence is
recorded in [the protocol coverage ledger](protocol_coverage.md). Schema release
versions are distinct from the stable wire protocol version, which remains 1.
