# ACP and A2A Protocol Coverage

Matrix implementation rechecked: 2026-12-24. Upstream snapshot: 2026-12-24.

This document is the Matrix source of truth for protocol feature coverage. The
runtime capability report is the live source of truth for a specific configured
provider. ZERO-LEGACY rules in
[`governance/zero_legacy_governance.md`](governance/zero_legacy_governance.md)
apply to every adapter.

## Upstream snapshot

- ACP stable wire protocol `1`, JSON schema `schema-v1.39.1` (2026-12-22).
  Rust crate `v1.26.1` has its own artifact version. The cumulative delta
  against `schema-v1.36.1` stabilizes session titles (`schema-v1.37.0`), the
  session option query (`schema-v1.39.0`), and the `configOptions` array on
  `session/new`, `session/load`, `session/resume` and `session/fork`; it also
  makes `session_info_update` available in version 1. Matrix adopts these
  surfaces behind the advertised `sessionCapabilities.options` and `.title`
  markers. The wire package carries and validates initial `configOptions`
  entries on setup requests; Matrix has no neutral pre-session option input
  yet, so it continues to configure sessions through `session/set_config_option`.
  `schema-v1.39.1` contains documentation clarifications only.
  Unstable rewind, quota and token-usage surfaces remain unadopted.
- ACP v2 Preview schema `schema-v2.0.0-beta.9` (2026-12-22). Matrix negotiates
  its supported v2 surface with conforming peers and reports every v2
  operation as `draft`, including the now-stable session titles/options
  additions. Preview prompt idempotency, tool/terminal cancellation, and full
  replay reconstruction remain outside the supported Matrix contract. The
  unstable rewind, `quota/status`/`quota/status_update` and token-usage
  surfaces are not adopted; the protocol preview is still a beta, so no
  unstable feature joins the supported contract before it stabilizes.
- A2A specification `v1.0.1`, release commit
  `3303592588e388e62e0f69f701af531d2f4e3991` (2026-05-28). The `v1.1.0-rc` tag
  (`78e1d6a1f7f118c8e9bc830b04a8579c1119cb78`) is a release candidate. Matrix
  serves and requires wire version `1.0`.
- Matrix A2A SDK `github.com/a2aproject/a2a-go/v2 v2.9.0` (2026-11-17).
  The upgrade retains Matrix's A2A 1.0 contract and incorporates upstream
  fixes to stream handling and task lifecycle. SDK plugins and OAuth
  discovery are outside the configured Matrix transport scope. The minimum
  Go version is 1.26; qualification uses the toolchain pinned in `go.mod`.

Authoritative sources:

- https://agentclientprotocol.com/protocol/overview
- https://agentclientprotocol.com/protocol/v1/initialization
- https://agentclientprotocol.com/protocol/v1/transports
- https://a2a-protocol.org/latest/specification/
- https://github.com/a2aproject/A2A/releases/tag/v1.0.1
- https://github.com/agentclientprotocol/agent-client-protocol/releases/tag/schema-v1.39.1
- https://github.com/agentclientprotocol/agent-client-protocol/releases/tag/schema-v2.0.0-beta.9
- https://github.com/a2aproject/a2a-go/releases/tag/v2.9.0

## ACP v2 implementation evidence

On 2026-11-28, Codex ACP 2.12.1 and Claude Agent ACP 0.113.0 each
negotiated v2, created a resumable session and closed it through Matrix.
The version-refresh probe used no model calls.

Matrix tests the negotiated v2 initialize/authenticate/logout surface and the
asynchronous turn lifecycle against the repository's stdio mock peer in
`tests/integration/acp_v2_*_real_test.go`. Those tests prove the wire contract;
they are not evidence that a commercial agent accepts it. Terminal
authentication requires the explicit operator capability opt-in. ACP v1 keeps
its own lifecycle.

Because a synthetic peer cannot answer that question, the release also carries
`tests/integration/acp_v2_commercial_real_test.go`, an opt-in qualification
that launches the endpoints the operator names:

```bash
MATRIX_ACP_V2_REAL=1 \
MATRIX_ACP_V2_CODEX_ENTRY=/path/to/codex-acp/dist/index.js \
MATRIX_ACP_V2_CODEX_PROMPT='Reply with exactly: MATRIX-ACP-V2-OK' \
go test ./tests/integration -run TestACPv2CommercialAgentQualification -v
```

The `CLAUDE` variables have the same shape; an empty `*_PROMPT` qualifies
initialize, `session/new`, capability reporting and close without a model call.
`MATRIX_ACP_V2_SYSTEM_PROMPT` additionally exercises the advertised system-prompt
mode. `MATRIX_ACP_V2_ENV_FILE` names an optional JSON document with an `env`
object; its entries are passed to the agent process. This qualifies a peer
against the same gateway the interactive CLI uses without putting secrets on
the command line or in logs. `MATRIX_ACP_V2_CANCEL=1` adds a live cancellation:
a long turn starts on a fresh session and is interrupted with `session/cancel`;
the turn must return with the cancelled stop reason instead of hanging or
reporting success. `MATRIX_ACP_V2_PERMISSION=1` adds a live permission path: the
workspace opts into the agent's default permission mode, the agent asks for a
shell command, and the trust-mode handler approves it so the command's artifact
exists. `MATRIX_ACP_V2_PERMISSION_COMMAND` overrides the shell command, so an
operator can request a network or out-of-workspace action that a peer must gate.
Omitting `MATRIX_ACP_V2_ENV_FILE` for Claude exercises the local OAuth path; on
the recorded host it fails before a model call because `claude auth status`
reports `loggedIn: false` and the agent answers `OAuth session expired and could
not be refreshed`. The operator confirms the host account has no eligible
Max/Pro subscription for an OAuth login, so that path cannot be completed
without a different credential. `MATRIX_ACP_V2_DELETE=1` adds a live `session/delete` on a disposable
session. The test asserts that the live connection negotiated version 2, reports
the draft stability, creates a resumable session, and (when a prompt is supplied)
completes a prompt whose terminal state update ends the turn, resumes that
session and closes it.

Qualification recorded on 2026-11-15:

| Peer | Version | Evidence | Limit |
| --- | --- | --- | --- |
| Codex ACP | 2.6.0 | Live `initialize` negotiated 2; `session/new`; prompt acknowledgement followed by the terminal `state_update`; `session/resume`; `session/close`; advertised system prompt append on `session/new`; opt-in cancellation ended the turn with `acp_stop_reason: cancelled`; the opt-in permission prompt produced its command artifact; opt-in `session/delete` succeeded. Test passed. | Codex executed the command without sending `session/request_permission` in this run, even with `CODEX_CONFIG` requesting `approval_policy: on-request`, `approvals_reviewer: user` and `sandbox_mode: workspace-write` under the signed launch-policy contract; the app-server normalized the turn to `approvalsReviewer: auto_review` and auto-approved the command internally. The callback is covered by the mock-peer and unit tests, not claimed live. |
| Claude Agent ACP | 0.107.0 | Live `initialize` negotiated 2; capability report exposed the v2 surface as draft; `session/new` returned a resumable session; prompt acknowledged and ended on the terminal `state_update`; `session/resume` and `session/close` succeeded; opt-in cancellation ended the turn with `acp_stop_reason: cancelled`; opt-in permission mode sent `session/request_permission`, trust mode selected `allow-once`, the command artifact was created and opt-in `session/delete` succeeded; the system-prompt append path was exercised. Test passed with the operator's Anthropic-compatible gateway environment (`MATRIX_ACP_V2_ENV_FILE`). | The local OAuth session remains expired (`claude auth status`: `loggedIn: false`; no access or refresh token). A run without `MATRIX_ACP_V2_ENV_FILE` failed at `session/prompt` with `OAuth session expired and could not be refreshed`; the direct OAuth path remains unqualified. The gateway env path is an operator configuration, not evidence that an unauthenticated peer works. |
| Kimi CLI | 1.3 | Declares `protocolVersion: 2` but sends the version 1 `agentInfo`/`agentCapabilities` payload. Strict conformance rejects the handshake with an explicit non-conforming-payload error. Pinning the agent to version 1 makes the handshake pass and doctor reports `provider_protocol_version: 1`. | Installed legacy release; the pin is the documented rollback, not a claim that Kimi speaks v2. |

No installed commercial agent is promoted silently. The runtime still serves
version 1 and negotiates version 2 only with a peer that conforms. Each agent's
generation is visible as `protocol_version` in its capability report and as
`provider_protocol_version` in `matrix agent doctor`. Pin an agent that must
remain on version 1 with `matrix agent protocol-version <agent-id> 1`; use
`--clear` to return to negotiation. Configure and inspect the actual provider
before selecting v2.

## ACP v1 stable coverage

Matrix is the ACP client. Optional agent operations are capability-gated; a
method existing in the SDK never causes Matrix to advertise provider support.

| Direction | Stable surface | Matrix coverage |
| --- | --- | --- |
| Client to agent | `initialize`, `authenticate`, `session/new`, `session/load`, `session/set_mode`, `session/set_config_option`, `session/options`, `session/set_title`, `session/prompt`, `session/cancel`, `session/list`, `session/delete`, `session/resume`, `session/close`, `logout` | Complete; optional methods are gated by the initialization response (`sessionCapabilities.options`/`.title` for the new stable surfaces); the v2 report labels these operations `draft` |
| Agent to client | `session/request_permission`, `session/update` (including `session_info_update` in both generations), `elicitation/create`, `fs/read_text_file`, `fs/write_text_file`, `terminal/create`, `terminal/output`, `terminal/release`, `terminal/wait_for_exit`, `terminal/kill` | Complete; filesystem and terminal support are advertised only when the host backend exists; elicitation is advertised only when a frontend port is wired; session title patches from `session_info_update` are mirrored in v1 and v2 |
| Protocol | `$/cancel_request` | Typed and available; prompt cancellation continues to use the semantic `session/cancel` operation |
| Content | text, resource link, image, audio, embedded resource | Complete; baseline text/resource-link always allowed, optional blocks rejected unless advertised |
| MCP session configuration | stdio, HTTP, SSE | Complete; HTTP/SSE are rejected unless the agent advertises the matching MCP capability |
| Session configuration | select groups and boolean options; read-only `session/options` snapshot; initial `configOptions` on setup | Matrix advertises stable boolean support and requires a JSON boolean for typed boolean setters; it queries `session/options` only when advertised, exposes the neutral `options` action, and validates initial config options (required/unique ids, boolean JSON types) before the wire. Initial setup entries are typed in the SDK but not yet emitted by the neutral runtime |
| Session titles | `session/set_title`, titles in `session/list`, `session_info_update` | Complete when `sessionCapabilities.title` is advertised; Matrix stores the provider-normalized title in the local mirror and exposes `/session title` / HTTP `action=title`; title notifications are applied in both generations regardless of list support |
| Plans | `plan`, capability-gated `plan_update` and `plan_removed` | Matrix projects v1 checklists. Identified and Markdown plans require the upstream `plan` capability, which Matrix does not advertise on v1. |
| Subagents | Agent-owned child sessions and delegated tool calls | Matrix receives the parent session. Child session exposure remains disabled until ownership, routing and presentation cover descendants. |
| Client system prompt | `systemPrompt` on `session/new`, `session/load`, `session/resume` | Complete; configured per agent, sent only when the agent advertises `sessionCapabilities.systemPrompt`; append is the default and `override` requires the separately advertised mode. A configured prompt the agent cannot accept fails closed before the session request instead of silently using the agent's defaults; no configured prompt means no field on the wire |
| Transport | stdio plus Matrix remote websocket/unix adapters | Complete for configured Matrix ACP endpoints; upstream Streamable HTTP remains draft and is not advertised |
| Authentication | agent-owned method ID and capability-gated logout | Complete through the neutral authentication control; retired credential payloads are rejected by construction |

ACP message updates preserve optional stable `messageId` and exact chunk text.
Tool-call updates preserve the optional stable programmatic `name`
(stabilized upstream 2026-09-17) alongside `title`; it is projected into
neutral tool metadata as `tool_name`.
Matrix projects structured message-phase metadata into neutral
`progress`/`final` classifications without text heuristics. Providers that do
not expose final-phase evidence retain append-only ACP fallback semantics and
remain explicitly `unclassified`.

`session/fork` remains a named draft operation. It is available only through
the explicit fork action and only when the provider advertises it; it is not a
stable ACP baseline or an implicit fallback.

Elicitation (`elicitation/create`) stabilized upstream on 2026-07-24.
Matrix implements it as a layered surface: neutral SSOT types and the
`ElicitationFrontend` port live in `internal/middleware`, the in-memory
pending registry in `internal/logic/elicitation`, the ACP wire projection in
the agents adapter, and the HTTP API (`GET`/`POST /v1/elicitations`) as the
v1 channel frontend. `clientCapabilities.elicitation` is advertised exactly
when a frontend port is wired, with the modes the frontend reports; inbound
requests for unadvertised modes get JSON-RPC `-32602` per spec, and a missing
frontend still answers with an explicit decline. Form schemas are restricted
to flat string/number/boolean/enum properties; richer schemas are rejected.
URL mode validates absolute URLs and never prefetches or auto-opens them.
The registry owns request identity (concurrent questions in one session get
unique IDs), every pending entry names the asking agent as the spec requires,
and accepted values are validated against the displayed schema through the
single `middleware.ValidateElicitationValues` implementation. Unanswered
requests are bounded by `agent.elicitation_timeout_seconds`, and cancelling a
run revokes its pending question immediately: the ACP adapter binds each
in-flight turn context per remote session, so the blocked request resolves as
`cancel` and the registry entry disappears instead of lingering until the
timeout. Turn bindings are per session because concurrent sessions share one
client and `beginPrompt` serialises turns only within a session. Two channel frontends consume the same registry through its lifecycle events
(`opened`/`resolved`), so neither owns state: the HTTP surface stays
programmatic (`GET`/`POST /v1/elicitations`), and Telegram renders the question
in the chat that owns the remote session. Chat correlation reuses
`ThoughtNotifier.SetHeader`, which already receives the remote session id at
every turn start, so no new correlation channel was introduced.
The Telegram frontend renders constrained fields (enum, oneOf options,
boolean) as inline buttons with labels, requires an explicit `Invia` step so
the user reviews before sending, always offers decline and cancel, shows the
target host and full URL for URL mode without ever opening it, and consumes the
next chat message as the answer for a single free-text field. Forms that mix
free text with other fields are not answerable from Telegram: the chat offers
decline/cancel and the full surface remains the HTTP API. Requests for sessions
the bot does not own are skipped and logged rather than sent to a wrong chat.

Elicitation interop evidence (2026-09-21):

- The full round trip is exercised against a real ACP peer over a real stdio
  process boundary in `tests/integration/elicitation_interop_test.go`
  (`accept`, `decline`, and the frontend-less decline control), using the real
  transport, request handler, and pending registry.
- A real provider binary is used to prove the rollout itself is safe:
  `tests/integration/elicitation_real_provider_test.go` negotiates a live
  session with stable elicitation capabilities advertised. OpenCode 1.18.31
  completed `initialize` (protocol 1), `session/new`, `session/cancel`, and
  `session/close` unchanged, so advertising the new client capability breaks no
  existing conversation. Run it with
  `MATRIX_SMOKE_TEST=1 go test ./tests/integration -run RealACPAgentToleratesElicitation`.
- Ecosystem status, measured rather than assumed: the installed OpenCode build
  contains `elicitation/create` only inside its MCP client code and never in an
  ACP session context (no `sessionId`/`session/update` neighbours), and the
  `claude` ACP entry in the local vault pointed at a subcommand that Claude Code
  2.1.220 no longer ships (`claude acp` is unknown), so OpenCode cannot serve
  as an elicitation peer today.
- Claude Code is integrated through the official
  `@agentclientprotocol/claude-agent-acp` adapter (binary `claude-agent-acp`),
  which the repository seed already declared. The adapter implements the stable
  surface as well: it calls `methods.client.elicitation.create` and
  `elicitation/complete`, and it only starts its MCP OAuth flow when the client
  advertises `elicitation.url`. A stale vault endpoint that pointed at
  `claude acp` was corrected to the adapter path; the real adapter then
  negotiated protocol 1 with elicitation advertised.
- Real consumer found: `@agentclientprotocol/codex-acp` **does** implement the
  stable surface. Its `handleElicitation` path calls
  `methods.client.elicitation.create` for MCP-server input requests, and
  `shouldUseAcpElicitation` selects between elicitation and
  `session/request_permission` purely from the capabilities the client
  advertised (`clientSupportsFormElicitation` / `clientSupportsUrlElicitation`).
- Because of that routing, advertising elicitation **changes real agent
  behaviour**: an MCP input request that previously arrived as
  `session/request_permission` (answered immediately by Matrix policy, including
  `agent.trust_mode` auto-approval) would instead wait on a human and expire as
  `cancel`, silently denying a governed approval. Matrix therefore ships
  elicitation as an **opt-in, default-off** surface
  (`matrix config set agent.elicitation_enabled true`). With the flag off, no
  capability is advertised, the HTTP surface answers `503`, and behaviour is
  byte-for-byte the pre-existing permission path.
- Live emission proven against a real agent. With the capability advertised,
  codex-acp routed an MCP tool approval to Matrix as a stable elicitation
  (`Allow the mocksrv MCP server to run tool "choose_database"?`), and after
  Matrix answered it, codex forwarded the MCP server's own follow-up
  elicitation (`Which database should the mock tool use?`) through the same
  path. Both were projected into the neutral SSOT, validated, and answered
  through the registry.
- That live run exposed a projection defect no unit test had caught: codex-acp
  expresses an approval scope as `oneOf` of `{const, title}` options with a
  `title` and a `default`, not as a plain `enum`. The original projection
  dropped all three, degrading a three-way approval choice into a free-text
  field. `ElicitationField` now carries `Title`, `Default` and
  `Options[]ElicitationOption{Value, Label}`, and `wireOptions` folds `enum`
  and `oneOf`/`anyOf` into that one representation, so no frontend needs to
  know which spelling an agent chose.
- `TestSmoke_RealCodexACPEmitsElicitation` remains as the observable probe for
  the user-input path (that prompt made the model answer in prose instead of
  invoking its tool, so it skips with evidence rather than failing).

ACP draft/unstable provider selection, model selection, NES/document,
MCP-over-ACP, and Streamable HTTP
are not advertised as stable Matrix capabilities. Adding one requires a
separately named non-default experimental surface or promotion in the upstream
stable schema.

## ACP current presentation and lifecycle contracts

- V1 advertises `clientCapabilities.session.notices` and `.compaction` only
  when the connection-wide observer is wired; v2 includes them in its baseline
  and never emits the retired v1 `session`, filesystem or terminal capability
  fields during v2 initialize.
- Notices are live `agent.notice` events, never stored as session history or
  counted as answer/work evidence. Compaction updates and summary chunks retain
  first-seen position, replacement/append semantics, omitted values and explicit
  clears. Detached snapshots are exposed as neutral `context_compactions` in
  turn metadata and remote session information. They survive between turns on
  one connection and rebuild only from explicit peer replay after reconnect.
- V1 compaction `_meta` replaces the object; v2 patches top-level keys, with
  null key removal and whole-object null clearing. Message/tool/terminal
  entity metadata is materialized within the observed turn; Matrix does not
  maintain a private transcript. Nested objects replace without recursive merge.
- V2 session-info patches propagate explicit title/timestamp clearing and
  top-level metadata removal through the neutral contract into Matrix session
  mirrors. Omission preserves state; this is independent of aggregate turn data.
- V2 insertion acknowledgements require `messageId`. An idle/replay snapshot
  cannot complete work that never entered running/requires_action. Missing idle
  completion fails at the turn budget, retaining partial diagnostic output;
  post-insertion `error` stop reason fails rather than completing partial text.
  Received updates are drained before resume/close or final turn materialization.
- Actionable fs/terminal/permission values are validated before side effects.
  Missing/null file content cannot truncate a file; invalid args/env/ranges or
  paths are rejected. Permission decisions select only actual offered options.
  Malformed optional display metadata is absent. Provider `_meta` cannot replace
  Matrix's protocol identity or evidence classification.
- Native unit/race tests and real stdio mock peers cover these contracts. A real
  OpenCode/DeepSeek probe qualifies current v1 delivery. The 2026-11-15 live
  qualification above covers Codex ACP 2.6.0 end to end and Claude Agent ACP
  0.107.0 through session creation; Kimi 1.3 is rejected unless pinned to v1.
  Synthetic v2 peers never substitute for that evidence.

## A2A v1.0.1 coverage

Matrix implements both an outbound A2A client and an inbound A2A agent server.

| Stable RPC | Client | Server |
| --- | --- | --- |
| `SendMessage` | Complete | Complete |
| `SendStreamingMessage` | Complete; used only when the agent card advertises streaming, otherwise Matrix uses `SendMessage` without probing | Complete, including submitted/working/progress/artifact/completed events |
| `GetTask` | Complete | Complete |
| `ListTasks` | Complete, including all-page traversal | Complete, authenticated task ownership and pagination |
| `CancelTask` | Complete | Complete |
| `SubscribeToTask` | Complete through neutral task subscription | Complete through the SDK streaming handler |
| `CreateTaskPushConfig` | Complete through neutral push control | Opt-in; requires a governed callback store and sender |
| `GetTaskPushConfig` | Complete | Opt-in with push configuration |
| `ListTaskPushConfigs` | Complete | Opt-in with push configuration |
| `DeleteTaskPushConfig` | Complete | Opt-in with push configuration |
| `GetExtendedAgentCard` | Complete and preserved losslessly | Opt-in with an authenticated extended card |

Additional stable A2A surface:

- JSON-RPC and HTTP+JSON bindings are implemented by both discovery and server
  advertisement. gRPC is a valid optional A2A binding but Matrix does not
  advertise it because there is no governed gRPC ingress listener.
- Agent-card discovery negotiates the selected interface, protocol version,
  tenant, transport, headers, skills, security requirements, and extended card.
- Direct endpoints preserve the optional A2A tenant in the Vault and CLI.
- Text, raw file, URL file, and structured data parts are projected losslessly
  into neutral Matrix content, including artifact metadata.
- Message extension URIs and referenced task IDs survive neutral routing.
- Task states, status messages, artifacts, history identity, context IDs, task
  IDs, final markers, and progressive events remain distinct; intermediate
  working/thought updates never contaminate final output.
- Push callbacks are disabled by default. Enabling them requires an outbound
  URL-validation and delivery policy so protocol coverage cannot silently
  create an SSRF surface.

### Known A2A differences

One difference between Matrix's served A2A surface and the specification's letter is
accepted, tested, and recorded here rather than left implicit:

- **`ListTasks` with `includeArtifacts: true` and a task that has no artifacts.**
  §3.1.4 (A2A v1.0.1) says "the artifacts field should be included with its actual
  content (which may be an empty array if the task has no artifacts)". Matrix omits
  the field for an artifact-less task. The omission is the SDK wire type's, not the
  store's: both bindings marshal with `encoding/json` (SDK JSON-RPC and REST handlers) and `a2a.Task.Artifacts` carries
  `json:"artifacts,omitempty"` (in `a2a-go/v2 v2.9.0`), so an empty
  slice is dropped whether or not it is nil. Only a transport-level body rewrite or a
  fork of the SDK's core type could emit `[]`, and the sentence is a lowercase
  "should". The MUST in the same paragraph - omit the field when `includeArtifacts` is
  false - is met. Pinned by
  `TestListTasksOmitsTheArtifactsFieldForATaskWithoutArtifacts`
  (`internal/providers/a2a/methods_test.go`), which fails if the SDK's shape changes.

Terminal-task message/subscription errors now come directly from the SDK:
`UnsupportedOperationError` (-32004 on JSON-RPC). The old correction interceptor
was removed; `TestProtocolSDKTerminalTaskCodesMatchCurrentSpecification` pins
native behavior. Matrix retains only its own one-running-turn policy; running
subscriptions and input-required task continuation remain valid.

Both served bindings now require the negotiated `A2A-Version: 1.0`; unsupported
versions are rejected, not silently interpreted as 1.0. JSON-RPC uses current
PascalCase method names. The retired 0.3 method translator is removed.
The SDK handles `application/a2a+json` negotiation, trailing JSON rejection,
UTC timestamps, canonical ProtoJSON security scopes, timestamp filters and
stream failure propagation. SDK 2.7's exact-only input matcher cannot match
Matrix's advertised MIME families: the adapter validates against the same card,
accepting `image/*` and `audio/*` while rejecting unadvertised media types.
Optional SDK JWS helpers do not make Matrix a card-signing or signature-trust
service; no cryptographic verification or signed-card capability is advertised.

## Runtime verification

`AgentCapabilities` reports separate `session`, `operations`, `content`, and
`transports` maps. Callers must use the report and explicit optional interfaces;
they must not probe support by sending speculative protocol traffic.

Required checks for a protocol change:

```bash
go run ./scripts/governance_check --manifest governance/manifest.toml
go test ./pkg/zedacp ./internal/providers/agents ./internal/providers/a2aclient ./internal/providers/a2a ./internal/providers/sidecarprojection
go test -race ./...
```

### Residual qualification notes

The direct Claude OAuth path is blocked by the local account/credential state,
not by the ACP adapter: an initialize/session/new handshake still negotiates v2,
while `session/prompt` fails closed with `provider_auth_mismatch` before a model
call. The operator confirms there is no eligible Max/Pro subscription for a
`claude auth login` session; the unblock condition is an eligible login (or an
equivalent credential available to the agent process). The
`MATRIX_ACP_V2_ENV_FILE` gateway route is a separate, qualified path.

Model selection: **one surface for every generation**. Upstream defines model
selection only as the session configuration option (`session/set_config_option`
with the `model` option id); neither schema generation defines a
`session/set_model` method. The generations differ in the value spelling alone:
version 2 discriminates the value (`type: "id"` beside the value id), version 1
sends the value id bare. Matrix speaks both spellings and confirms the
selection from the provider's own reported `configOptions` state - the response
always carries the full option set - so a confirmed selection is the provider's
statement, never the request echoed. A peer that does not accept the model
answers `-32602` and the run is refused with the requested model named. (The
earlier generation-based routing sent `session/set_model` on version 2, which
no schema defines and peers answer with `Method not found`; that surface is
removed.)

Run-bound credentials on durable sessions: **supported**. A run credential
reference is bound to one run and its one-shot process on every session
policy: an ephemeral run deletes its session with it, and a durable run - the
opt-in lifecycle - resumes the caller's exact persisted session while still
tearing the process down and retiring the reference after the run. The
guarantees, all fail-closed:
- the reference is delivered per process under the owner's pinned name and
  never retained: the process dies with the run, the value appears in nothing
  Matrix records, and a later run gets a fresh process and a fresh exposure,
  even for the same reference;
- a credential-bound turn never follows a replacement session: when the
  session it was authorized for cannot be resumed, the run fails explicitly
  instead of silently starting a different one (a run with no session yet
  creates one, which starts the association);
- a stale or foreign session association is refused by the peer's own resume
  answer, and that refusal is the run's failure - never a quiet re-creation
  under the requested name.

Sandboxed runtime file projection: **supported**. Matrix-owned runtime files -
the per-run association a mounted tool server reads and the per-run credential
the peer consumes - are projected read-only into a containerized worker at
their own absolute path, file-scoped: the worker and its tool servers read
exactly where their environment points, no directory is exposed, and the
run's end removes both the container and the file. A launch whose approved
file is absent refuses. The local operator-approved transport is unchanged.

Qualified rootless engine profile: **supported**. One rootless engine shape is
qualified for sandboxed runs: rootless Podman behind its own CLI - the only
CLI that can express the namespace mode that maps the launch UID to itself
(`userns=keep-id`), so the host listener observes the connecting worker's own
UID on an approved Unix socket, exactly as on the host. A compatibility CLI
cannot express that mode; a run that declares an approved socket on a rootless
mapping that cannot preserve the launch UID is refused rather than handed a
socket with the wrong peer identity. The guest executable is bound to the
selected generation on every strict path: the frozen inventory for pinned
installs, the published store manifest for `matrix install --store` installs -
absent evidence, including a missing launcher, refuses before ACP startup.
Engine phases carry their own deadlines: container creation is where a
rootless engine prepares the image's per-UID storage, so it is bounded at five
minutes, while every other phase stays a cheap read at fifteen seconds. A call
that outlives its own deadline reports that phase's deadline and the work it
waited for; the engine's own refusal still reports an operation failure, and the
caller's cancellation still ends the call and retires the container.
The guest side of that binding reads the engine's copy stream for what it is -
a tar archive - and hashes the content of the single regular file it carries,
as it streams: an absent path, a symlink, a directory, a link or a second file
refuses with its own named reason, and no response bound truncates a launcher.
An ACP MCP server is serialized in the shape its negotiated generation
defines: generation 2 names the stdio transport in the `type` field, where the
session setup is a tagged enum, and generation 1 leaves the field out, where
stdio is the absence of an http or sse type. A peer that rejects the session
setup parameters - a session/new, load or resume call answered with an
invalid-parameters error - is reported as an ACP setup failure
(`agent_setup_rejected`), decided before every authentication heuristic, so a
rejected shape is never presented as a provider authentication problem.

The image behind a run is one full content digest in either engine form -
the docker-style `sha256:<hex>` or the bare 64-hex native podman ID - and a
short or ambiguous identifier is refused. Bind mounts are non-recursive with
each engine's own spelling of that policy, and the actual mount tree is read
from the kernel inside the running container: any mount strictly under the
workspace or the session state refuses the launch, so a leaked host nested
mount cannot survive the boundary. The privilege boundary is attested the
same way - the kernel's own record of the running container's effective and
bounding capabilities and its no-new-privileges - and any capability or a
missing no-new-privileges refuses the launch regardless of what the engine
says it was asked for. Engine subprocesses carry a qualified
`XDG_RUNTIME_DIR`: a private directory of the user, so a rootless engine
finds its own service socket under a service, and anything else is withheld. The enforced boundary
is proved from the kernel's own record - the cgroup v2 controller files of the
container's init process - and never from a compatibility API response: when
the four limits, the identity, the mounts or the engine provenance cannot be
verified, the launch is refused. A run without the binding still gets no
socket. Other engines keep their own namespace policy and the same kernel
evidence gate.

Approved Unix socket for sandboxed MCP bindings: **supported**. A named,
operator-approved MCP binding may declare one specific host Unix stream
socket; a sandboxed run of that binding projects it at its own path for the
run. The kernel bind preserves peer credentials: the listener verifies the
connecting worker with SO_PEERCRED exactly as on the host. A run without that
binding gets no socket, and a missing or non-socket path refuses the launch.
Regular runtime files and workspace permissions keep their existing rules,
and the broker continues to authorize each call.

Guest store-generation binding: **supported**. A frozen install's read-only
inventory is the approved evidence; a sandboxed worker is bound to it before
the run by hashing the guest executable and comparing it to the recorded
entry identity. Absent or mismatched evidence refuses the container: a
prepared image either carries the selected store generation or does not run.

Post-terminal separate rounds on ACP v1: **supported**. The prompt response is
the turn's terminal: every update enqueued after it on the wire belongs to a
separate round. A separate message (a message id the turn never carried) is
surfaced with its own message attribution and never joins the completed run's
answer or its final event; a late chunk of a message the turn already carried
is the documented same-message tail and keeps appending. The boundary is per
turn, stamped in wire order.

Frozen npm distributions: **supported**. An operator-approved registry entry
may pin an exact package version and entry (`version`, `entry`) plus the
closure aggregate identity (`closure_sha256`). The ordinary install path then
materializes the exact closure, inventories it one file at a time into a
read-only `matrix-artifact-inventory.json` bound to the executable the worker
runs, and registers the inventoried entry as the launcher - no npx, and
nothing is resolved or downloaded when starting the peer. A pinned identity
that does not match refuses the install; without a pin, the computed identity
is recorded for the owner to approve. At start, the read-only inventory is
re-measured: absent or mismatched evidence refuses the launch.

Byte-bounded event projection: **supported**. `GET /v1/runs/<id>/events`
takes an explicit `projection=bounded`, which keeps each event's identity,
cursor and typed attribution while replacing large diagnostic payloads with
their byte accounting (`omitted_bytes`), capping retained texts at 4 KiB and
retaining the content digest and any content reference. One projected event
is bounded by the documented ceiling (16 KiB), so a reader with a response
budget can always advance past a large observation and still receive the
public final answer and the terminal state in order. The full payload stays
reachable through the default feed by event identity: the continuation is
the opaque event ID of the preceding event (`after=<previous event ID>`) or
the `next_cursor` the page returns, never a numeric sequence. A numeric
`after` value is not an event ID and falls back to the retained window.

Daemon shutdown retires owned resources before exit: the shutdown phase is
joined, so an ordinary signal completes the retirement of owned sandbox
containers - including stopped ones - before the process exits, and bounded
cleanup failures are surfaced with non-secret detail. Containers owned by
other runs remain in custody.

Run credentials inside a sandbox: **supported** when the sandbox boundary
declares the capability (`run_credentials`). Under it, a sandboxed worker
carries worker-owned, process-bound references with the same restrictions as
outside the sandbox - approved variable names, immutable owner-managed file
paths, per-process delivery and retirement with the run. Without the declared
capability a sandboxed worker never receives one.

The protected run association also carries the submitter's validated opaque
`caller_ref`, so a mounted server can correlate the first call of a run from
the association alone. The reference lives only there: its raw value reaches
neither model input, tool arguments, normal output nor the public trace, and
it is replaced and withdrawn exactly like run identity.

Exact routing: a governed caller may pin the expected logical session on a run
(`expected_logical_session_id`). At the point that owns dispatch, the
channel's own active session, the dispatched session, the agent and the
canonical workspace must all match the caller's expectation; a mismatch fails
the run before any prompt, provider credential or MCP mount. Without the pin,
ordinary workspace affinity applies unchanged.

Operator-approved MCP tool bindings under a sandbox: **supported** when the
sandbox boundary explicitly admits the named binding (`mcp_bindings` in the
boundary configuration). The run request still selects only a name, the
sandbox, the native permission policy and the governed terminal path stay in
force, and a boundary that does not admit the binding fails the run at the
mount, naming the boundary condition. A credential reference is separate: it
still requires a non-sandboxed local launch until its own sandboxed delivery
is qualified.

The selected binding is carried through strict resume and load: a resumed
session mounts exactly what the run authorized - a binding run resumes with
its mount and its own run association, a run without the binding resumes with
none - while the session itself is verified byte for byte.

Operator-approved MCP tool bindings: **supported on both generations** (both
schema generations define `mcpServers` in session setup). An operator pins a
named tool server under `mcp_binding.<name>.<field>` (`command`/`args`/`env` or
`url`/`type`), and an authorized run selects that name with `mcp_binding` on
`POST /v1/runs`. The request is a selection only: no command, URL or
environment crosses it, so a caller can mount nothing the operator did not
approve, and a name the operator never defined fails explicitly without
mounting anything.
- The mount requires a local ACP stdio agent (the same local-launch capability
  a `credential_ref` needs) and fails closed - 409 - for any other transport,
  protocol or sandboxed target.
- The run association reaches the mounted server outside model input and tool
  arguments: a runtime-owned context file (owner-only permissions, outside
  every workspace) delivered under the runtime's own `MATRIX_RUN_CONTEXT_FILE`
  name, which no operator knob and no request may define. Its content names
  the single currently authorized run and its authority key.
- The association is bound before any tool call and withdrawn the moment the
  run ends: a server retained or resumed across turns is rebound to the
  current run and never carries a previous run's authority, a call after
  cancel or with stale context finds no authority and is denied, and one
  mounted binding serves one run at a time - an overlapping run is refused
  with the owning run named, which keeps every invocation attributable.
- The governed terminal path and every existing permission surface are
  unchanged: observation of a binding grants nothing beyond mounting the
  approved server.

Agent-owned subagents: **supported on both generations, within the RFD
contract**. An agent that delegates work to subagents exposes them as child
sessions with `subagent_update` on the parent (the outer `sessionId` is the
parent, `update.sessionId` the child), streams the children's ordinary updates
under the children's own `sessionId`, and attributes session-directed messages
(`session_message`/`session_message_chunk`) with sender and recipient. Matrix
advertises the version 1 `subagents` client capability so a version 1 agent may
use the surface; version 2 makes understanding it mandatory and defines no
capability, so none is sent there. Negotiated support is visible in the run
feed: every `agent.subagent.update` event carries the generation's surface.
Projection rules, all fail-closed to the root:
- the first `subagent_update` for a child is its announcement, later ones are
  patches and can never move the child to another parent;
- every event carries `session_id` (whose transcript it is) and
  `parent_session_id` (the parent that owns it), so root and child activity
  stay distinguishable;
- a child's activity is never assembled into the root session's answer, and a
  child's idle, failure or final state never settles the root prompt - only the
  root session's own terminal signals do;
- reported child states and stop reasons are kept verbatim, including values
  the schema does not define; an unrecognized value never reads as an ending;
- observation grants no permission and no dispatch into a child, and traffic
  that no announcement can attribute to a parent is never guessed into one.

OpenCode message phases: **not supplied by the provider**. Qualified on
OpenCode v2.4.4 (2026-12-08, Linux) with a real tool-using ACP turn - one
read-only file listing between two short answers - captured twice: at the raw
stdio wire and in the projected run events. The provider's `agent_message_chunk`
updates carry `text` and `messageId` only: **no `_meta` key of any kind**, and
therefore no `messagePhase`, `message_phase` or other phase marker. Every
projected `agent.message.delta` is correctly `unclassified`, no
`agent.message.progress` exists, and `agent.message.final` is the byte-exact
accumulation of the raw chunk texts (the provider chunks complete sentences
with no trailing separators, so a narration chunk and the answer chunk
concatenate without a space - that junction is provider chunking, not Matrix
trimming). The chunks remain individually recoverable from the delta stream
with their message ids.

The limit is the provider's, not the projection's: the `_meta` evidence path is
lossless (`acp._meta` is preserved verbatim on every event), so when OpenCode
supplies a phase marker the existing channels separate it - `commentary` to
`agent.message.progress`, `final_answer` to the final message - exactly as for
providers that do. Until then the contract holds unchanged: classification
comes only from explicit phases, nothing is guessed from wording, and no
content is dropped. The qualification smoke
(`TestSmoke_OpenCodeMessagePhaseQualification`) records the wire inventory and
fails if either property breaks - including if OpenCode starts sending phase
markers that Matrix does not yet classify.

Codex ACP 2.6.0 was also probed with an explicit approval policy and writeable
sandbox through `MATRIX_CODEX_LAUNCH_POLICY_CONTRACT=codex-acp-env-v1` and
`CODEX_CONFIG={"approval_policy":"on-request","approvals_reviewer":"user","sandbox_mode":"workspace-write"}`.
The app-server normalized the turn to `approvalsReviewer: auto_review`, ran its
own `item/autoApprovalReview` (approved, low risk) and completed the command
without a `session/request_permission` callback. That is recorded as peer
behaviour not observed, not as a Matrix permission failure; the adapter callback
remains covered by the mock peer.
