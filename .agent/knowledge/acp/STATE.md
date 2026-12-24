# ACP (Agent Client Protocol) Knowledge Base

Last refreshed: 2026-12-24.

## Current upstream artifacts

- Stable v1 schema: `schema-v1.39.1` (2026-12-22), wire protocol version `1`.
- Preview v2 schema: `schema-v2.0.0-beta.9` (2026-12-22); negotiated by Matrix
  only with conforming peers and always reported as `draft`.
- Rust crate line: `v1.26.1` (artifact version distinct from the schema tag).
- Authoritative docs: https://agentclientprotocol.com/protocol/v1 and
  https://agentclientprotocol.com/protocol/v2
- Reference implementation: https://github.com/agentclientprotocol/agent-client-protocol

Matrix models the wire protocol in `pkg/zedacp` and consumes it through the
adapter in `internal/providers/agents`. Matrix is the ACP client. No external
ACP SDK is linked.

## Transports

Matrix supports configured stdio, websocket, and unix endpoints. The ACP
Streamable HTTP transport is not adopted. stdio carries JSON-RPC over the
child process; websocket and unix are Matrix remote transports.

## Protocol generations

- Version 1 uses `clientCapabilities`/`clientInfo`,
  `agentCapabilities`/`agentInfo`, `authenticate`/`logout` with `id`.
- Version 2 renames the initialize fields to `capabilities`/`info`, uses
  `auth/login`/`auth/logout` with `methodId`, removes `session/load` and
  `session/set_mode`, and deletes the client filesystem and terminal surfaces
  from the supported contract.
- Capability report labels v1 operations `stable` and v2 operations `draft`.
- Optional session capability markers use the object-presence shape
  (`"sessionCapabilities": {"close": {}}` in v1, `"session": {"close": {}}`
  in v2); bare booleans are not accepted for these markers.

## Stable surfaces used by Matrix

- Initialize and authentication: `initialize`, `authenticate`/`auth/login`,
  capability-gated `logout`/`auth/logout`, and capability-gated `auth/status`
  with `auth/status_update`.
- Session lifecycle: `session/new`, `session/prompt`, `session/cancel`,
  `session/list`, `session/load` (v1 only), `session/resume`,
  `session/close`, `session/delete`, and `session/request_permission`.
- Draft-only Matrix opt-in: `session/fork`, gated on advertised
  `sessionCapabilities.fork` (v1) / `session.fork` (v2).
- Configuration: `session/set_config_option` and setup/config response
  `configOptions`; boolean entries require an explicit JSON boolean. Modes use
  `session/set_mode` on v1 only and fall back to config options in v2.
- Stable session options: `session/options` returns the read-only snapshot a
  session would start with (`modes`, `configOptions`) and never creates or
  resumes a session. It is gated on `sessionCapabilities.options` /
  `session.options`.
- Setup `configOptions`: optional array on `session/new`, `session/load`,
  `session/resume` (and v2 fork), each entry shaped
  `{configId, type?, value, _meta?}`. Duplicate or empty ids are rejected
  client-side; boolean entries require a JSON boolean value.
- Stable session titles: `session/set_title` (`{sessionId, title, _meta?}` ->
  `{title, _meta?}`), `sessionCapabilities.title` / `session.title`, titles in
  `session/list`, and `session_info_update` in both generations. Agents may
  normalize the title; Matrix mirrors the returned title. Title reporting must
  not depend on the title capability.
- Session update notifications carry `session/update` (`plan`,
  `agent_thought_chunk`, `available_commands_update`, `current_mode_update`,
  `config_option_update`, `session_info_update`, `usage_update`, tool/message
  updates). v2 adds the foreground `state_update` lifecycle.
- Content: text, resource link, image, audio, embedded resource; optional
  blocks are gated by advertised prompt capabilities.
- Client callbacks: `fs/read_text_file`, `fs/write_text_file`,
  `terminal/create`/`output`/`wait_for_exit`/`kill`/`release`,
  `session/request_permission`, and `elicitation/create`.
- MCP session configuration: stdio, HTTP, and SSE entries, shaped per
  negotiated generation and gated by advertised MCP capabilities.
- Additional directories: stable `additionalDirectories` on session setup and
  session metadata, gated on `sessionCapabilities.additionalDirectories`.
- System prompt: stable `systemPrompt` on session setup, gated on
  `sessionCapabilities.systemPrompt` / `session.systemPrompt`; replacement mode
  requires the separate override capability.

## Explicitly not adopted

These upstream surfaces are still unstable or draft and are not part of the
default Matrix contract:

- Session rewind, quota status/updates (`quota/status`, `quota/status_update`),
  and token usage.
- `session/set_model`, provider configuration, NES/document events, and
  Streamable HTTP transport.
- `session/fork` beyond its explicit capability-gated draft action.
- Elicitation URL mode does not auto-open or prefetch URLs; only validated
  modes advertised by the wired frontend are served.

## Runtime invariants

- Capability gates mirror the initialize response; the live capability report
  is the per-connection source of truth. A method existing in the schema never
  implies provider support.
- Never send a protocol field the peer did not advertise (including
  `configOptions` on setup before the options capability is advertised).
- Keep protocol types inside `pkg/zedacp` and the ACP adapter; session and
  middleware use neutral contracts.
- JSON-RPC request ids are preserved as raw JSON (string or number).
- Unknown agent-to-client requests receive `-32601`, not success.
- Retired credential payloads and legacy capability aliases are rejected by
  construction (ZERO-LEGACY).

## Verification entry points

- Wire tests: `go test ./pkg/zedacp`
- Adapter capability/projection tests: `go test ./internal/providers/agents`
- Session action tests: `go test ./internal/logic/session`
- Mock peer conformance: `go test ./cmd/mock-agent ./tests/integration`

Freshness records: `docs/protocol_coverage.md` and
`docs/matrix_zed_acp_protocol_tracking.md`.
