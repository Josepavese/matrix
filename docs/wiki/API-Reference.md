# API Reference

Complete HTTP API reference for Matrix. The API server listens on `127.0.0.1:9091` by default.

Use [Delegation and Notifications](Delegation-and-Notifications.md) for the
complete async task flow, and [Sessions and Recovery](Sessions-and-Recovery.md)
for exact external provider IDs and interrupted-run handling.

## Authentication

On first daemon startup Matrix generates distinct HTTP and JSON-RPC keys in
the Vault when they are absent. HTTP requests require `X-Matrix-Key` (or Bearer
authentication). Retrieve the HTTP key locally:

```bash
MATRIX_API_KEY="$(matrix config get matrix_api_key)"
curl -H "X-Matrix-Key: $MATRIX_API_KEY" http://127.0.0.1:9091/_matrix/runtime
```

You can replace the generated key with `matrix config set matrix_api_key
your-key`, then restart the daemon. The examples below include the authentication
header; load `MATRIX_API_KEY` locally before running them.
`MATRIX_LOCAL_UNAUTHENTICATED=1` is an explicit development override
and still permits only loopback binds without a key.

## Local Browser CORS

Matrix accepts browser CORS requests only from loopback HTTP origins:

- `http://localhost:*`
- `http://127.0.0.1:*`
- `http://[::1]:*`

Preflight requests from those origins receive `204 No Content` with
`Access-Control-Allow-Origin` set to the exact origin, `Vary: Origin`, methods
`GET, POST, OPTIONS`, and headers `Content-Type, X-Matrix-Key, Authorization`.
Remote origins are rejected with `403 Forbidden`. API key authentication is
unchanged; browser clients must still send `X-Matrix-Key` or `Authorization:
Bearer ...` when `matrix_api_key` is configured.

## Health

### `GET /_matrix/runtime`

Runtime health report.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" http://127.0.0.1:9091/_matrix/runtime
```

Returns a JSON health snapshot of the Matrix daemon.

---

## PAL state and observability

These read-only endpoints require the same runtime authentication:

| Endpoint | Purpose |
|---|---|
| `GET /_matrix/capacity?workspace_id=<id>` | Native capacity for the selected workspace |
| `GET/HEAD /_matrix/fs/<path>` | Selected semantic agent/run/workspace state; no summaries |
| `GET /_matrix/telemetry` | Optional collector delivery/filter/drop statistics |

`POST /v1/runs` accepts optional `capacity` with `min_disk_free_bytes` and
`reserve_disk_bytes`. Runtime configuration can also enforce concurrency and
a minimum free-disk margin. Reservations are bookkeeping across this runtime's
routes, not filesystem quotas or provider credit limits. Missing observations
and admission refusals are explicit, with run trace/outcome evidence.

Sandbox execution is configured on the agent using the declared `MATRIX_SANDBOX`
contract. Container validator settings use `delivery_contract.validator.sandbox`.
See [PAL Execution and Observability](PAL-Execution-and-Observability.md) for
schema, prerequisites, privacy limits and platform qualification.

## Runs

### `POST /v1/runs`

Execute a prompt on an agent. This is the primary endpoint for sending work to agents.

**Request:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/runs \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "input": "List the files in the project root",
    "execution_mode": "sync",
    "agent_id": "opencode",
    "workspace_id": "my-project"
  }'
```

**Parameters:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `channel_id` | string | Yes | Stable caller/channel id, for example `docs.http` |
| `input` | string or object | Yes | The task body to send to the agent. Structured form is `{ "text": "...", "content": [...] }`; text-only compact input remains supported |
| `execution_mode` | string | No | Execution mode: `sync` (default), `async`, `stream` |
| `agent_id` | string | No | Target agent (defaults to the configured default agent) |
| `model_id` | string | No | Request this ACP session model. Matrix uses the provider's ACP model setting (`session/set_config_option` on v1 or `session/set_model` on v2) before the prompt and fails if rejected. The trace records `requested_model`; `model_verification=unverified` means the provider did not attest its effective model |
| `fallback_model_id` | string | No | Explicit alternative to `model_id`. Matrix tries it before the prompt only when the requested model is rejected as unavailable or unsupported. Authentication, network and timeout failures never trigger fallback. The trace records the configured model, whether fallback was used, and provider confirmation when available; otherwise the effective model remains `unverified` |
| `agent_config.model_reasoning_effort` | string | No | Per-run Codex reasoning effort when `agent_id` resolves to `codex`; allowed values are `low`, `medium`, `high`, `xhigh` |
| `codex_config.model_reasoning_effort` | string | No | Codex-specific alias for `agent_config.model_reasoning_effort`; if both are provided they must agree |
| `workspace_id` | string | No | Target workspace |
| `workspace_path` | string | No | Workspace root path |
| `workspace_policy` | string | No | `require_grant` requires an active Matrix Git repository grant for the exact root or linked worktree before any prompt. Omitted preserves the caller's existing workspace policy |
| `session_policy` | string | No | `new_ephemeral_delete_after_run` forces a fresh isolated session for the run |
| `cleanup_policy` | string | No | Cleanup policy for `session_policy=new_ephemeral_delete_after_run`; ignored as a destructive cleanup trigger when `session_policy` is omitted |
| `sidecar_capsules` | array | No | Protocol-neutral sidecar context projected into ACP/A2A and traced as `sidecar.capsule.delivered` |
| `caller_ref` | string | No | Bounded opaque caller reference (256 bytes max, UTF-8, no control characters). Bound to the run and delivered to the governed local commands it invokes outside prompt text and command arguments; the trace records only its digest |
| `trace_policy` | object | No | Export policy for `/trace`; supports `content_mode`, `redaction_profile`, and `include_protocol_meta` |
| `emergency_kill_seconds` | number | No | Explicit wall-clock emergency fuse. Omitted means no hard run timeout |
| `activity_timeout_seconds` | number | No | Explicit idle-progress watchdog. Omitted means no activity timeout; when set, no agent/tool activity for this duration cancels the run with `activity_timeout` |

#### Typed inline input

A run accepts text and typed content through the same governed session path:

```json
{
  "channel_id": "document-review",
  "agent_id": "selected-agent",
  "model_id": "selected-model",
  "input": {
    "text": "Describe the attached image",
    "content": [
      {"type": "image", "mimeType": "image/png", "data": "<canonical-base64>",
       "_meta": {"source_sha256": "<source-digest>", "page": 1, "revision": "r1"}}
    ]
  }
}
```

`input.content` is an ordered array of neutral Matrix content blocks. Supported
blocks are nonempty `text` and inline `image` with PNG or JPEG bytes matching the
MIME. An image-only turn is allowed. `uri`, resource/file references, extra block
fields and other content types are refused; Matrix does not fetch images or read
paths. Image input requires explicit `model_id`, a rich router and an agent that
advertises image support. Missing capability evidence is a refusal, never a
text-only fallback. Live capability checks run inside the governed execution,
under its deadlines and cleanup, before a model prompt. Idempotent replays do
not probe or start clients. Sync requests report capability refusals directly;
async/stream callers must read the failed terminal outcome. Provider/model
errors remain failures of the governed run.

The payload owner (`internal/providers/runpayload/validation.go`) defines the
limits: 16 content blocks, 512 KiB decoded image bytes per image and in total,
8192 pixels per dimension and 4,194,304 pixels per image. The existing total run
HTTP body limit remains 1 MiB, including base64 expansion and all other fields.
Malformed/truncated images, mismatched MIME and noncanonical base64 are rejected
before dispatch. Bounds apply on Linux, macOS and Windows without native drivers.

The entire request is strict JSON: unknown/noncanonical field names, duplicate
keys (including in arrays/maps) and additional documents are rejected. This also
applies inside `input`; arbitrary keys remain valid only in declared metadata
maps. The body is never echoed in validation errors.

`caller_ref` is an opaque correlation reference for the caller's own systems.
Matrix never interprets it: the run binds it to its turn, the trace records one
`run.caller_ref.accepted` event carrying only its digest, and every governed
local command Matrix launches for that turn receives the exact value in the
runtime-owned `MATRIX_RUN_CALLER_REF` environment entry. That entry is always
written — empty when the execution carries no run context — and an agent-supplied
entry of the same name is stripped, so missing, stale and unsupported
executions fail closed instead of inheriting another run's context. The
reference is data, not a grant; authorization stays at the receiving broker.

`InputDigest` and keyed request identity include all typed content, ordering,
bytes and metadata. Caller source SHA/page/revision may be carried in block
`_meta` or the existing `context` references; they remain caller assertions, not
Matrix verification of source provenance. A changed image or source binding
conflicts on a reused idempotency key. Text-only compact/structured spellings
normalize to one identity.

`input.content.accepted` records the input digest and per-block type, MIME,
decoded byte count and SHA256. It does not copy image data or `_meta` into
notifications or the content manifest. Bytes are held only by the in-flight run
and its protocol prompt; there is no persistent Matrix blob upload store and no
automatic prompt replay after restart. Provider session retention follows the
selected session/cleanup policy. Explicit raw protocol logging remains sensitive.

Transport admission and model identity confirmation do **not** prove vision.
The manifest reports `model_content_verification=unverified`; a real visual task
must independently establish interpretation by the selected model. ACP's agent
image capability is not a per-model capability declaration. Channel/session,
model pin, trace, outcome, deadlines, cancellation and cleanup retain the normal
run contract. Qualify any external consumer separately against the release.

`Idempotency-Key` is an optional request header (maximum 128 bytes). Its scope
is `channel_id`. A retry with the same key and normalized request returns the
original run ID with `Idempotency-Replayed: true`; a changed request returns
`409`. A reservation whose run record is missing also returns `409` because
its remote outcome cannot be safely inferred. Reservations remain in the Vault
until explicitly removed as part of controlled data retention; Matrix never
expires a key and silently starts duplicate work.

Recover a reservation with `GET /v1/runs?channel_id=<url-encoded-channel>`,
the original `Idempotency-Key` header, and the same authentication used for
run submission. Preserve the exact submitted channel ID and send no request
body. The lookup returns only the run ID or a machine-readable result:

| Response | Meaning |
| --- | --- |
| `200 {"run_id":"run-…"}` | Durable run exists. Attach to its normal event or trace endpoint and resume the saved event cursor. |
| `409 {"code":"acceptance_uncertain","run_id":"run-…"}` | Reservation exists without a durable run. Inspect provider state before taking action. |
| `404 {"code":"reservation_not_found"}` | No reservation exists for that channel and key. |

Responses carry `Cache-Control: no-store`. Lookup never writes a reservation,
dispatches a prompt, or returns stored input or output.

After a daemon restart, runs that were still active become
`outcome_unknown` with stop reason `daemon_interrupted`. Matrix does not replay
their prompts. Inspect the run and its provider session before deciding what
to do next.

For Codex ACP, clients can select reasoning effort per run without changing the
stored agent definition:

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/runs \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "halfdesk.pm",
    "input": "Draft the release note",
    "execution_mode": "async",
    "agent_id": "codex",
    "agent_config": {
      "model_reasoning_effort": "xhigh"
    }
  }'
```

Matrix validates the value before starting the run and translates it through
Codex provider-policy adapter into `CODEX_CONFIG`. Unsupported values,
conflicting `agent_config`/`codex_config` values, or use with a non-Codex agent
return HTTP `400`; missing/inapplicable installed provider policy contract
returns HTTP `409` before dispatch. `routing.decision` records non-secret
evidence in
`protocol_meta.agent_launch_policy.effective.model_reasoning_effort`.

**Response (sync mode):**

Returns the agent's response when the run completes.

Provider boundary failures are machine-readable. If a provider adapter cannot
use the selected model or auth context, Matrix returns a typed error such as:

```json
{
  "run_id": "run-...",
  "status": "failed",
  "code": "provider_model_unavailable",
  "error": "[provider_model_unavailable] configured provider model is unavailable through the selected adapter ...",
  "details": {
    "agent_id": "codex",
    "protocol": "acp",
    "phase": "session/prompt",
    "requested_model": "gpt-5.5",
    "adapter": "codex-acp",
    "transport": "stdio"
  }
}
```

Use this for lane preflight before large batches: send a minimal prompt with
`session_policy=new_ephemeral_delete_after_run`. Treat `provider_model_unavailable`,
`provider_auth_mismatch`, and `agent_preflight_failed` as provider readiness
failures, not task failures. Provider diagnostics include `provider_error` and
`failure_reason`; for example `provider_client_context_cancelled` means the
cached provider client died before the ACP method completed, while the Matrix
task trace remains explicit about cleanup proof.

When a local stdio ACP prompt is cancelled or reaches a request deadline, Matrix
evicts the exact workspace client before the next request can reuse it. Cleanup
then consumes the matching remote-session tombstone as process proof, and an
immediate judge/follow-up run starts with a fresh client instead of inheriting
`client context cancelled`.

For isolated evaluations, use:

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/runs \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "eval.random-channel",
    "input": "Run the fixture task",
    "execution_mode": "sync",
    "agent_id": "opencode",
    "workspace_path": "/tmp/matrix-eval-fixture",
    "session_policy": "new_ephemeral_delete_after_run",
    "cleanup_policy": "delete_remote_or_cancel_and_forget_local"
  }'
```

The response may include `cleanup`, and the run trace records `session.policy.applied` and `session.cleanup`. If the agent fails after Matrix creates an ephemeral session, sync and stream error responses also include `cleanup` so callers can verify whether Matrix forgot the local mirror, canceled/deleted the provider session when supported, and reaped the workspace-bound agent process. Ephemeral policy routing is bound to the logical session created by `session.policy.applied`; it does not normally follow a later active-session switch caused by fork, judge, or sidecar workflows. If cancellation races with provider startup and Matrix observes a different late-selected remote session, cleanup targets that selected logical/remote session rather than returning a stale prepared-session proof with `remote_session_id=""`.

Cleanup proof includes:

```json
{
  "clean": true,
  "strong_cleanup": true,
  "cleanup_strength": "strong",
  "remote_delete_attempted": true,
  "remote_deleted": false,
  "remote_delete_unsupported": true,
  "remote_cancel_attempted": true,
  "remote_canceled": true,
  "process_reap_attempted": true,
  "process_reaped": true,
  "process_retention_allowed": false,
  "local_forgotten": true
}
```

**Sidecar capsules:**

Use `sidecar_capsules` when an upstream system or supervisory agent needs to attach machine-trackable context without making that context normal chat history.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/runs \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "supervisor.noema",
    "agent_id": "opencode",
    "execution_mode": "sync",
    "input": {
      "text": "Update the config parser to support an optional timeout."
    },
    "sidecar_capsules": [
      {
        "provider": "noema",
        "id": "caps_7f31",
        "schema": "sidecar.intent.v0",
        "version": "0.1",
        "visibility": "llm_visible",
        "format": "noema_xml",
        "content": "<noema id=\"caps_7f31\">intent: evolve_config_parser</noema>",
        "metadata": {
          "intent": "evolve_config_parser"
        }
      }
    ],
    "trace_policy": {
      "content_mode": "refs",
      "redaction_profile": "frontend",
      "include_protocol_meta": false
    }
  }'
```

Sidecar fields:

| Field | Required | Description |
|-------|----------|-------------|
| `provider` | Yes | Producer namespace, for example `noema` |
| `id` | Yes | Stable capsule id for trace correlation |
| `schema` | Recommended | Producer-owned schema id |
| `version` | Recommended | Producer-owned version |
| `visibility` | No | `llm_visible` or `trace_only`; empty defaults to `llm_visible`; unknown future values are accepted but not prompt-visible |
| `format` | No | Carrier format; inferred as `noema_xml` for `<noema...>` content |
| `content` | Required for `llm_visible` | Model-visible carrier text |
| `metadata` | No | Producer-owned structured metadata |

ACP routes append `llm_visible` content to the model prompt and attach `_meta` correlation. A2A routes send structured data parts plus metadata and also include a model-visible fallback for `llm_visible` capsules. Run traces include `sidecar.capsule.delivered`; normal frontend timelines should hide those internals by default.

**Response (async mode):**

Returns immediately with a `run_id`. Poll for results using the trace endpoint.

**Response (stream mode):**

Streams results as they arrive from the agent.

---

### `GET|POST|DELETE /v1/workspace-grants`

Register a canonical, user-owned Git repository and optionally its linked
worktrees for runs that request `workspace_policy=require_grant`. A grant
does not change the agent provider's own trust or filesystem policy.

```bash
curl -X POST http://127.0.0.1:9091/v1/workspace-grants \
  -H "X-Matrix-Key: $MATRIX_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"repository_path":"/absolute/repo/root","include_git_worktrees":true,"ttl_seconds":86400}'
```

`GET /v1/workspace-grants` lists grants. `DELETE /v1/workspace-grants/{id}`
revokes one. The default lifetime is 24 hours;
the accepted range is one minute to 30 days. Matrix checks the real path,
filesystem owner and Git common directory at registration and on each run.
Symlinked paths, nonroots and unrelated repositories are refused. A Matrix
preflight refusal returns `matrix_workspace_not_granted` and leaves a failed
run trace. A provider refusal remains `provider_workspace_rejected` and needs
the provider's trust flow.

---

### `GET /v1/runs/{run_id}/trace`

Get the full trace for a run, including routing decisions, prompt, completion, and any failures.
Coding-agent traces include protocol-neutral tool events such as `tool.call.requested` and `tool.result.received` when the provider reports ACP tool metadata or when Matrix executes ACP client-side `fs/*` / `terminal/*` requests.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" http://127.0.0.1:9091/v1/runs/run-abc123/trace
```

---

#### Model selection and attestation

A model request, a model selection, and a model confirmation are three different
facts, and the trace keeps them apart. Read the JSON field names literally: they
are the only contract.

| Level | Field | What it proves |
|-------|-------|----------------|
| Requested | `requested_model` (run record) / `requested_model` (`model.selection` event) | Only what the caller asked for. It is an input and never evidence of what ran. |
| Selected | `configured_model` (run record) / `selected_model` (`model.selection` event) | What Matrix applied to the provider session. An accepted call is still not a confirmation: a provider can accept a selection and run something else. |
| Confirmed | `effective_model` (run record) / `confirmed_model` (`model.selection` event) | What the provider itself stated about the session. Only this level can produce `model_verification=provider_confirmed`. |

The `model.selection` event keeps `configured_model` and `effective_model` as
aliases of `selected_model` and `confirmed_model` for consumers that already read
them. Neither alias is ever filled from `requested_model`.

`model_verification` has two verdicts:

- `provider_confirmed` — the provider stated the effective model in a response
  Matrix can inspect (for example `currentValue` from the ACP v1
  `session/set_config_option` call).
- `unverified` — no provider statement was available. This is the honest verdict,
  not a failure, and it is never softened into a confirmation.

When the verdict is `unverified`, two fields say why, and they answer different
questions:

- `verification_reason`: `provider_does_not_attest`, `model_not_selectable`,
  `verification_not_repeated`, or `evidence_lost`.
- `evidence_source`: which protocol response was inspected, so a reader can tell
  "I looked and there is nothing to look at" from "I did not look again".

`provider_does_not_attest` is structural, not a Matrix limitation: the ACP v2
`session/set_model` call returns only `_meta`, so a v2 provider cannot attest a
selection at all. A **hot reused session cannot re-attest**: `session/new`
reports the state before selection, and `session/load`/`resume` run only when a
session is materialized, so there is no read-only method that asks a warm session
what model it is using. Matrix therefore keeps `unverified` for a reused session
and reports `verification_not_repeated` rather than inventing confirmation from
the fact that the selection call was accepted. A provider that answers with a
different model than the one Matrix selected fails the run closed instead.

`model_fallback_used` is `omitempty`, so **its absence from a trace does not
prove `false`**. The field that always states the fallback answer is
`fallback_used` in the `model.selection` event metadata; `model_fallback_reason`
explains a fallback that did happen. A consumer that needs "was there a
fallback?" must read the event, not infer it from a missing key.

#### Run stall view (`stall`)

Every exported trace carries `stall`, the derived answer to "is this run still
moving, and if not, what is it stuck on". It is computed from the raw events
before the trace policy strips them, so it still works on redacted traces:

| Field | Meaning |
|-------|---------|
| `waiting` | The longest-outstanding wait: `none` (terminal run), `tool_result`, `permission`, `elicitation`, `provider_turn`, or `unknown` |
| `waiting_since` | When that wait started; the run stopped being able to make progress then |
| `last_activity` | Last observed activity with its `id`, `name`, `session_id`, `since`, `sequence` |
| `pending[]` | Everything still outstanding, each with its own age, so a nested approval is visible without being the current wait; a pending elicitation also carries `question`, and `question_truncated` when that text was cut |
| `sessions[]` | The same picture per session, with `run_session` marking the session the run record names (structural, not inferred from an agent or provider name) |
| `window_truncated` | The event window is a suffix of the run, not the whole run |

`window_truncated` matters in one direction only: a retained request always keeps
its resolution, because a resolution is written after the request it resolves, so
a truncated window can under-report pending requests but can never fabricate one.
A consumer that ignores the flag reads an incomplete picture as a complete one.
`waiting: "elicitation"` comes from the notification stream, because the
elicitation lifecycle is the single fact Matrix records outside the events.

A pending elicitation also carries the question a person is being asked:
`pending[].question`, with `pending[].question_truncated` saying the text was cut
at the bound. That question is **user content**, and one piece of content is
enough to make this view answer to the trace policy like anything else: it
survives only under `content_mode=inline`. Under `refs` and under `redacted` the
exported trace carries the view with the text removed, at both places a request
appears (`pending[]` and `sessions[].pending[]`). The rest of the view — who is
blocked, on what, since when — is derived from the raw records before the policy
and stays visible on every trace, which is why the derivation and the export are
two different things and not one.

---

### `GET /v1/runs/{run_id}/explain`

Return a short operational diagnosis with status, agent, workspace, failure
phase/code, prompt receipt, cause, next action, and a trace link. Use
`?lang=it` for Italian or `?lang=en` for English. A prompt receipt marked
`unverified` means Matrix cannot prove whether the provider executed it.

---

### Local supervisor notifications

On Linux and macOS the daemon serves `GET /v1/run-notifications` on the private
Unix socket at `$MATRIX_HOME/data/run-notifications.sock` (mode `0600`). It
requires the same HTTP API key. The response contains notification type,
sequence, run/session IDs, optional failure code, and time. It does not contain
prompt, transcript, tool output or reasoning. Terminal kinds are `run.completed`,
`run.failed`, `run.cancelled`, and `run.outcome_unknown`. An
`elicitation.opened` event wakes a supervisor when a provider asks for input, and
that wakeup carries the bounded question (see below) — the single exception to
the no-content rule, because a supervisor woken on a question it cannot show has
to read the transcript to find out what the run is blocked on.

```bash
curl --unix-socket "$MATRIX_HOME/data/run-notifications.sock" \
  -H "X-Matrix-Key: $MATRIX_API_KEY" \
  'http://localhost/v1/run-notifications?stream=sse&after=0'
```

Use `Last-Event-ID` or `after` to resume after disconnect. Optional repeated
`run_id` filters select runs. Delivery is at least once; deduplicate by the
numeric sequence. Notifications persist in the Vault until controlled data
retention removes them. On startup Matrix repairs missing terminal wakeups
from terminal run records. The socket is not exposed over the TCP API.

**The delivery contract, stated honestly.** Matrix can prove a wakeup was
written; it cannot prove a supervisor delivered it, because the daemon is not in
the delivery path. There is no server-side per-consumer cursor: the durable
cursor is the consumer's own `after` value. What the channel does guarantee is
stable identity and restart-safe numbering:

- a wakeup is identified by `run_id` plus its kind, and carries a monotonic
  `sequence` that a restart does not renumber or re-announce (startup repair is
  idempotent, so a terminal state yields one wakeup, not one per restart);
- a consumer that reconnects from the cursor it persisted before delivering
  receives the same wakeup again, with the same id and payload;
- a consumer that persisted a cursor past a wakeup is never handed that wakeup
  again.

So **one logical outcome** is `(run_id, kind)` deduplicated by the consumer, not
a property the server can enforce. A truncated payload is deliberate: this
channel carries identity, not content. Transcripts never travel on it — read the
run's events if you need content.

**The one exception, and what it costs.** An `elicitation.opened` wakeup carries
the question of the open elicitation in `question`, and `question_truncated` when
that question had to be cut:

```json
{"sequence":12,"kind":"elicitation.opened","run_id":"run-abc123","session_id":"s1",
 "elicitation_id":"session:s1","question":"Which database should the migration target?",
 "timestamp":"2026-10-02T09:14:31Z"}
```

- The text is **user content** — it is what a person is being asked — so it is
  bounded to 200 runes, cut by rune (a multi-byte character is never split),
  collapsed to a single line, and marked when it was cut. The marker is a fact,
  not a suffix to parse: `question_truncated` appears only when it is true, so a
  consumer that does not see it knows the question is whole.
- It is written only on the opening, never on the resolution: once a question is
  answered there is nothing left to ask, so nothing is carried.
- Wherever a trace projects it, the trace policy decides: the question survives
  under `content_mode=inline` and is removed under `refs` and `redacted`, from
  both `pending[]` and `sessions[].pending[]`. **A redacting policy must be able
  to take user content away, and this is the content the notification channel
  adds.**

Everything else on this channel remains identity: no prompt, no transcript, no
tool output, no reasoning.

### `POST /v1/run-notifications/ack`

Acknowledge one delivered wakeup. This is the supervisor's own claim about its
delivery; the daemon records the claim exactly once.

```bash
curl --unix-socket "$MATRIX_HOME/data/run-notifications.sock" \
  -X POST \
  -H "X-Matrix-Key: $MATRIX_API_KEY" \
  -H "Idempotency-Key: supervisor-1-run-abc123" \
  -H "Content-Type: application/json" \
  -d '{"run_id":"run-abc123","sequence":12}' \
  http://localhost/v1/run-notifications/ack
```

`Idempotency-Key` is required here (unlike run submission, where it is
optional): it is what makes the acknowledgement exactly-once. It is an opaque
value of at most 128 bytes and is hashed before storage, so the string a caller
picks never becomes a stored key.

| Response | Meaning |
|----------|---------|
| `200 {"status":"acked","run_id":…,"sequence":…}` | Recorded now, or already recorded under this key |
| `200` with `Idempotency-Replayed: true` | The key was already recorded; the body is byte-identical to the first answer and nothing was written again |
| `400 idempotency_key_required` | No `Idempotency-Key` header |
| `400` | Key longer than 128 bytes, invalid JSON, unknown fields, missing `run_id`, or `sequence` not positive |
| `409 idempotency_payload_conflict` | The key was already recorded for a different claim; the first record is untouched |
| `405` | Method other than `POST` |

The record is durable, so a retry after a daemon restart replays instead of
recording a second time. An acknowledgement proves only what it says: that the
supervisor claims delivery of that wakeup. It does not prove the wakeup existed,
and exactly-once applies per key - two supervisors acknowledging the same wakeup
are two records, not a replay.

**How long a record lives, and why there is no default.** A distinct key is a
distinct record, so a caller can grow the store; by default nothing expires, and
that is a declared choice rather than an oversight. The window a legitimate
replay needs is set by the supervisor's own persisted cursor, which the daemon
does not hold: a supervisor that comes back a week later is still replaying a
claim it already made. Any number chosen here would be a promise Matrix cannot
keep, and a record that expired too early turns a replay into a new claim.

An operator who wants a bound sets one, in seconds:

```bash
matrix vault set retention.notification_ack_max_age 3600
```

- Unset means no expiry. The value is read either as a JSON number or as the JSON
  string `matrix vault set` writes; both are the same window.
- A value that is present but unusable (`0`, negative, not a number) is **refused**
  rather than ignored: an operator who wrote a bound down is not silently given an
  unbounded store. Every acknowledgement then answers `500`.
- With a window configured, an acknowledgement whose record fell outside it is a
  first claim again, and the answer says so instead of letting it look like a key
  nobody had used.
- Expired records are removed by a housekeeping pass on the acknowledgement path,
  rate-limited to once a minute, so the store holds the window plus at most that
  minute of traffic. A record inside the window is never touched.

When a window is configured, the answer declares it:

| Response | Meaning |
|----------|---------|
| `200 {"status":"acked","run_id":…,"sequence":…,"idempotency_window_seconds":3600}` | Recorded now, or a replay, inside the window in force |
| `200` with `"idempotency_record_expired":true` | The key had a record, it fell outside the window, and this claim is the new first one |
| `500` | The record could not be made durable, or the configured window is unusable |

Without a window the two window fields are absent, because nothing expires and
nothing can.

---

### `GET /v1/runs/{run_id}/events`

Get the events for a run.
Consumers should use `kind`, `tool_call_id`, `tool_kind`, `inputs`, `outputs`, and `artifact_refs` instead of parsing agent prose.
For UI streaming, `agent.message.delta.message` contains the exact incremental
agent chunk, including leading/trailing whitespace and newlines.
`agent.message.progress` carries structured commentary/progress,
`agent.runtime.diagnostic` carries post-final unclassified runtime output, and
`agent.message.final.message` contains only the selected final answer when the
provider supplies final-phase metadata. Message events expose `message_id`,
`message_phase`, and `message_classification` when available. A terminal
`run.completed`, `run.failed`, `run.cancelled`, or `run.outcome_unknown` event closes the run.
Use the returned `next_cursor` as the next `after` value when polling.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" http://127.0.0.1:9091/v1/runs/run-abc123/events
```

---

### `POST /v1/runs/{run_id}/actions`

Perform an operational action on a run.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/runs/run-abc123/actions \
  -H "Content-Type: application/json" \
  -d '{
    "action": "cancel"
  }'
```

Actions:

| Action | Description |
|--------|-------------|
| `cancel` / `stop` | Cancel an active run |
| `attach_context` / `append_context` | Attach live sidecar context to an active run session |

Live context example:

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/runs/run-abc123/actions \
  -H "Content-Type: application/json" \
  -d '{
    "action": "attach_context",
    "reason": "supervisor_suggestion",
    "source_event_id": "evt-source",
    "sidecar_capsules": [
      {
        "provider": "noema",
        "id": "sug_01",
        "schema": "noema.sidecar.suggestion.v0",
        "version": "0.1",
        "visibility": "llm_visible",
        "format": "noema_xml",
        "content": "<noema-suggestion>avoid loop</noema-suggestion>"
      }
    ]
  }'
```

`attach_context` returns `202` with a `delivery_id` when accepted. Delivery happens in the background and is visible in run events. `run.context.attached` first records `accepted`, then records final evidence for the same `delivery_id`: `delivered`, `unverified`, `terminal_boundary`, `late`, `failed`, or `unsupported`. A `late` event recorded when the run ends can be followed by another `late` event for the same `delivery_id` if the provider subsequently returns more precise delivery proof. `delivered` is reserved for useful live attach proof and carries `delivery_class`, `live_consumption_proven=true`, and `provider_activity_events>0` unless the provider supplies an equivalent explicit proof. If the provider returns near run completion without attach-stream/tool activity, Matrix records `terminal_boundary` and does not emit `sidecar.capsule.delivered`. If the provider returns while the run remains active but still emits no attach activity, Matrix records `unverified` and also does not emit `sidecar.capsule.delivered`. If the provider processes it after the run becomes terminal, Matrix records `late`. Matrix returns `unsupported` when the run is not active, the session is not ready, or the runtime cannot attach live context. The run trace's `logical_session_id + remote_session_id` is the live-delivery SSOT; Matrix does not reject delivery just because the channel mirror has not yet persisted the active run remote id.

`attach_context` is not the same as ACP `session/cancel`. ACP-compatible agents
are expected to support cancellation, but mid-turn live context consumption is
provider-specific. Treat `accepted` as queue/delivery acceptance only; treat
`delivered` with `live_consumption_proven=true` as useful live attach proof;
treat `unverified`, `terminal_boundary`, and `late` as "provider did not prove useful
consumption before the run ended." Baseline ACP exposes session-scoped updates,
not prompt-request-scoped updates, so Matrix serializes normal prompts per
remote session and returns `unsupported` for live `attach_context` when an ACP
prompt is already active. Use `cancel`, cancel-and-restart, or next-turn
context for providers without a negotiated live-interrupt extension.

---

### `POST /v1/event-sinks`

Register a webhook to receive run events.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/event-sinks \
  -H "Content-Type: application/json" \
  -d '{
    "url": "https://example.com/webhook",
    "event_kinds": ["run.completed", "run.failed"]
  }'
```

---

## Elicitations

Agent-initiated requests for structured user input (stable ACP elicitation,
projected into Matrix's neutral surface). An agent asks through the run; you
answer through this endpoint. Pending requests expire as `cancel` after
`agent.elicitation_timeout_seconds` (default 120).

This surface is **opt-in**: enable it with
`matrix config set agent.elicitation_enabled true`. While it is disabled,
Matrix advertises no elicitation capability and these endpoints return `503`,
which keeps the existing `session/request_permission` and `agent.trust_mode`
behaviour untouched.

### `GET /v1/elicitations`

List pending requests.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" http://127.0.0.1:9091/v1/elicitations
```

```json
{
  "pending": [
    {
      "id": "session:sess_abc",
      "agent_id": "claude",
      "mode": "form",
      "message": "How should I approach this refactoring?",
      "fields": [
        {"name": "strategy", "type": "enum", "enum": ["conservative", "balanced", "aggressive"], "required": true}
      ],
      "session_id": "sess_abc",
      "expires_at": "2026-09-21T20:52:11Z"
    }
  ]
}
```

`id` is unique per request: concurrent questions sharing a session scope get
suffixed IDs (`session:sess_abc#2`). `agent_id` names the asking agent, and
`expires_at` is when an unanswered request resolves as `cancel`.

### `POST /v1/elicitations`

Answer a pending request. `action` is `accept` (with `values`), `decline`, or
`cancel`. Unknown or already-answered IDs return `409` with the current
pending IDs. Accepted `values` are validated against the schema that was
shown: unknown fields, missing required fields, and type or enum mismatches
return `400` and leave the request pending.

URL-mode requests carry a `url` instead of `fields`. `accept` means the caller
consented to the interaction at that URL; Matrix never opens or prefetches it,
so the consent step belongs to the API caller.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/elicitations   -H "Content-Type: application/json"   -d '{
    "elicit_id": "session:sess_abc",
    "action": "accept",
    "values": {"strategy": "balanced"}
  }'
```

---

## Sessions

### `POST /v1/session-actions`

Manage session lifecycle.

**Import an external ACP session by exact remote ID:**

```bash
curl -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "X-Matrix-Key: $MATRIX_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "import",
    "agent_id": "dsh",
    "target": "remote-session-id",
    "workspace_path": "/absolute/path/to/original/workspace"
  }'
```

Matrix verifies the exact ID with provider `session/resume` or `session/load`
before storing the local mirror. It does not create a replacement session or
send a prompt during import. The `remote_sessions` receipt includes
`verification_method`, provider `cwd` when available, and `list_warning` if
`session/list` failed or is unsupported. `verification_limit` states that
Matrix cannot inspect the provider's conversation history. Future turns keep strict remote identity, including
after daemon restart. The requested workspace must exist; a different provider
`cwd` returns `workspace_mismatch`. Provider support and trust controls still
apply: a provider may refuse the workspace or lack external resume support.
Provider-announced `additional_directories` are canonicalized and retained;
directories outside the workspace require the same path in the import request's
`additional_directories` allowlist. Missing or unauthorized paths fail import.
Failures return typed `error.code` values including `invalid_request`,
`not_found`, `resume_unsupported`, `workspace_mismatch`,
`provider_auth_required`, and `provider_failure`.

**List sessions:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "list"
  }'
```

**Create a new session:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "new",
    "target": "claude",
    "workspace_id": "my-project"
  }'
```

For ephemeral sessions without persistent workspace metadata:

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "eval.random-channel",
    "action": "new",
    "target": "opencode",
    "workspace_path": "/tmp/matrix-eval-fixture",
    "ephemeral": true,
    "cleanup_policy": "delete_remote_or_cancel_and_forget_local"
  }'
```

**Switch to a session:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "switch",
    "target": "sess-123"
  }'
```

**Cancel a session:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "cancel",
    "target": "sess-123"
  }'
```

**Delete a session:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "delete",
    "target": "sess-123"
  }'
```

`delete` and `cleanup` return a `cleanup` proof. If the provider does not support remote delete, Matrix attempts remote close when advertised by the protocol adapter, then remote cancel when policy allows it, then forgets the local mirror when requested by policy. Cleanup is fork-aware: before cleaning the target session, Matrix cleans any mirrored fork children and reports `fork_children_cleaned` plus nested `fork_children` cleanup records. After local deletion, Matrix closes the exact workspace-bound agent client when no other local session still references the same `agent_id + workspace_path`. If the target remote session is already deleted, closed, or canceled but another local session still owns the same workspace client, Matrix reports that owner as a non-retained `related_sessions[]` entry with reason `shared_agent_client_owner` and keeps the target cleanup strong. If no strong remote/process proof exists, non-ephemeral session cleanup reports `process_retained=true`, `process_retention_allowed=true`, `cleanup_strength=retained`, and `weak_cleanup_reason=process_retained`. `/v1/runs` ephemeral cleanup can also include `related_sessions`: Matrix cleans run-created same-agent sessions in the run channel, reconciles unreferenced provider clients in the run agent/workspace scope as `run_unreferenced_agent_client_reaped`, and fails pre-existing/shared in-scope related sessions with `clean=false` and `failure_code=run_related_session_retained` instead of reporting isolated success. Retained clients outside the run workspace are ignored by the run proof rather than being misreported as related. Run-internal session snapshots are local-only, so cleanup accounting does not spawn provider discovery clients. Cleanup proof can include `warnings` and `failure_code`; for example `agent_start_context_cancelled_during_cleanup` means a cleanup operation tried to start a provider while using an already-canceled context.

HTTP cleanup consumers should treat `process_retained=true` as unsafe. A live
shared owner listed with reason `shared_agent_client_owner` is different: the
target remote session has strong provider proof, the owner is explicit, and the
entry is non-retained. Matrix
now enforces that contract for standalone fork-child cleanup: if the child still
depends on the shared parent agent client and no strong provider/process proof is
available, the response is `409` with `clean=false` and
`failure_code=run_related_session_retained`, not `clean=true` retained.
For forced cleanup of run-owned ephemeral fork subtrees, Matrix may clean the
ephemeral parent owner as a fallback subtree only when child provider proof is
missing. The normal active-resume path is more conservative: if the child remote
session is deleted, closed, or canceled and the child mirror is forgotten, Matrix
returns strong child cleanup with a non-retained `fork_parent_agent_client_owner`
related session, then leaves the parent owner available for restore until final
run cleanup closes or reaps the workspace client. For stdio ACP providers,
`remote_lifecycle_skipped_no_reusable_cached_agent_client` is also valid child
lifecycle proof: Matrix does not spawn a fresh provider process just to cancel a
child session whose client is already gone.

Fork child cleanup does not reap the shared parent workspace process. If the
child remote session is deleted, closed, canceled, or has no reusable stdio
provider client left to cancel and the child mirror is forgotten, Matrix reports
`fork.cleanup.strong_cleanup=true` and records the parent as a non-retained
`related_sessions` entry with reason `fork_parent_agent_client_owner`. During
parent subtree cleanup, parent `process_reaped=true` can also prove child
cleanup when the child only retained the shared parent client and its local
mirror was forgotten. If neither child provider/quiescence proof nor parent
process proof exists, Matrix fails closed with
structured retained related-session evidence.

Cleanup failures are typed JSON responses, not generic `500` errors, when Matrix has cleanup state to report. The response includes `error.code` and the full `cleanup` object. Phase-level codes include `remote_delete`, `remote_close`, `remote_cancel`, `local_forget`, `local_status`, `process_reap`, and `process_reap_refs`.

For async `/v1/runs/{run_id}/actions` `cancel`, Matrix uses a cleanup-specific
bounded context detached from the canceled run context. This allows
interrupt/resume clients to wait for `session.cleanup clean=true` before
starting the resume run. For ephemeral interrupt/resume flows, Matrix also
requires `strong_cleanup=true`; local-only forgetting fails with
`failure_code=cleanup_clean_without_remote_or_process_proof`. For local stdio
ACP agents, Matrix does not create a new ACP process just to cancel a session
owned by the old workspace process. If no remote session id was ever
materialized and the exact workspace-bound client is absent, Matrix reports
`process_absent=true` with `process_absence_reason=no matching cached agent
client`; that is strong proof for the not-started/no-provider-process path. If
a remote session id is known, process absence is diagnostic only and Matrix still
requires remote delete/close/cancel or process reap proof. If process reap
already proves cleanup,
including through a session-bound tombstone for a dead or replaced local client,
Matrix may record typed warnings such as
`remote_lifecycle_skipped_no_reusable_cached_agent_client` and
`remote_cancel_session_not_found_after_process_reap`.
For stdio providers, cached provider processes are router-lifetime resources,
not request-lifetime resources, so canceling one run does not implicitly kill the
client used by a concurrent sibling. Matrix sends provider cancellation for the
run-bound remote session when known, removes a cancellable client from new
routing, and defers physical close until all existing client leases finish.
`run.cancel.signal` records whether the provider signal was sent; it is not a
provider acknowledgement that the remote turn already stopped.

**Cleanup a session:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "cleanup",
    "target": "sess-123",
    "cleanup_policy": "delete_remote_or_cancel_and_forget_local",
    "force_forget_local": true
  }'
```

**Name a session:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "name",
    "target": "auth-refactor"
  }'
```

**Provider capabilities:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "capabilities",
    "target": "opencode"
  }'
```

The response contains `capabilities.session`, keyed by lifecycle feature. Each entry includes `supported`, `status`, `stability`, and `source`. ACP reports `list`, `info_update`, `resume`, `close`, and `delete` as stable when the provider advertises them; `fork` remains draft. Fork descriptors also expose `active_parent_safe`, `requires_idle_parent`, `artifact_turn`, `async_supported`, `blocking`, `artifact_streaming`, and `live_intervention_suitable`. `active_parent_safe=true` means the fork does not switch or damage the parent session; it does not mean a blocking child artifact turn will finish early enough for live intervention.

Unknown agent ids return a typed client error such as
`error.code=agent_not_found` instead of a generic server failure. Supervisory
clients should treat that as configuration failure, not as provider capability
absence.

**Fork a session:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "fork",
    "target": "sess-123"
  }'
```

`fork` is a capability-gated experimental operation. Matrix calls a true provider fork only when the active protocol adapter advertises it; otherwise the response is typed with `unsupported=true` and `fork.unsupported=true`.

ACP does not expose a separate `side` or `session/side` method. Matrix's
sidecar feature is a protocol-neutral context abstraction; ACP branch work is
implemented through real `session/fork`, not through a hidden side channel.

For automation, `fork` also accepts `make_active=false`, `restore_parent=true`,
and optional `input`. With `make_active=false`, Matrix mirrors the child without
switching the user's active channel session. If the logical parent has no remote
provider id yet, Matrix first creates a real remote parent session through the
provider session API, then forks that remote session. With `input`, Matrix runs
exactly one turn on the fork child and returns `fork.artifact.content`; when
`ephemeral` or `cleanup_policy` is supplied, Matrix cleans the child and returns
`fork.cleanup` proof. Matrix does not synthesize fork by prompt replay and does
not interpret the artifact content. If remote parent materialization is blocked,
Matrix returns typed evidence such as `error.code=missing_remote_session_id` or
`error.code=remote_session_materialize_failed` instead of HTTP `500`.

For live sidecar workflows, set `async=true` with `input`. Matrix then returns as
soon as the real provider child session has been created and mirrored. The child
artifact turn runs in the background, and the response includes
`fork.async=true`, `fork.job_id`, and an initial `fork.job` record. Poll the job
with `action=fork_status` until `fork.job.status` is `completed` or `failed`.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "fork",
    "target": "sess-123",
    "make_active": false,
    "restore_parent": true,
    "async": true,
    "input": "Produce concise live guidance from the current trace.",
    "ephemeral": true,
    "cleanup_policy": "delete_remote_or_cancel_and_forget_local"
  }'
```

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "fork_status",
    "target": "forkjob-..."
  }'
```

When `capabilities.session.fork.active_parent_safe=true`, Matrix supports
forking while the parent run is still active. Parent cleanup is subtree cleanup:
Matrix cleans mirrored fork children first, then the parent, then reaps the
shared provider process when no Matrix session still references the same
`agent_id + workspace_path`. Child cleanup records identify the parent
client-owner through `related_sessions`, and the final parent proof reconciles
child records after parent process proof. `/v1/runs` does not issue a second
cleanup for fork children already covered by `fork_children`; it records them as
`run_related_session_cleaned`. If an async fork job later finds its child already
cleaned by parent cleanup, it records the warning
`fork_child_cleanup_already_missing` instead of failing cleanup accounting. If a
child artifact turn or child cleanup fails after the provider child exists,
Matrix returns typed evidence such as
`error.code=fork_child_turn_failed` or `error.code=fork_child_cleanup_failed`
and includes any available `fork.cleanup` proof instead of returning a generic
server failure.

**Reconcile cached provider clients:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/session-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "reconcile"
  }'
```

`reconcile` closes cached agent clients that no longer have vault session references. It returns `reconcile.reaped` and `reconcile.retained`; retained entries include logical session id, remote session id, protocol, workspace id, and workspace path when the vault mirror has that ownership proof.

**Parameters:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `channel_id` | string | Yes | Stable caller/channel id |
| `action` | string | Yes | `new`, `list`, `switch`, `cancel`, `delete`, `cleanup`, `name`, `capabilities`, `fork`, `fork_status`, `reconcile` |
| `target` | string | No | Action operand: agent id, session selector, or alias |
| `workspace_id` | string | No | Workspace to bind the session to |
| `workspace_path` | string | No | Workspace root path for sessions that do not need persistent workspace metadata |
| `ephemeral` | boolean | No | Marks a new session as temporary/evaluation-only |
| `cleanup_policy` | string | No | Cleanup behavior for `delete`, `cleanup`, or ephemeral runs |
| `force_forget_local` | boolean | No | Removes the Matrix local mirror even when remote delete is unsupported |
| `make_active` | boolean | No | Fork only: whether the child becomes active. Defaults to `true` unless `input` is supplied |
| `restore_parent` | boolean | No | Fork only: restore/preserve the parent as active after child work |
| `async` | boolean | No | Fork only: background the child artifact turn and return a pollable `fork.job_id` |
| `input` | string | No | Fork only: one child turn to run for artifact-producing workflows |

Cleanup proof fields distinguish provider state from Matrix mirror state: `clean`, `strong_cleanup`, `cleanup_strength`, `weak_cleanup_reason`, `remote_deleted`, `remote_closed`, `remote_canceled`, `remote_*_attempted`, `remote_*_unsupported`, process reaping fields, and `local_forgotten`.

---

## Workspaces

### `POST /v1/workspace-actions`

Manage existing workspace context. Supported actions are `list`, `status`,
`snapshot`, `switch`, and `bind`; workspace creation is a CLI operation.

**List workspaces:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/workspace-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "list"
  }'
```

**Get workspace status:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/workspace-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "status"
  }'
```

**Create a snapshot:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/workspace-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "snapshot",
    "target": "before-refactor"
  }'
```

**Switch workspace:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/workspace-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "switch",
    "target": "my-project"
  }'
```

**Bind session to workspace:**

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/workspace-actions \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "action": "bind",
    "target": "my-project"
  }'
```

---

### `GET /v1/workspace-state`

Get the current workspace state.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" "http://127.0.0.1:9091/v1/workspace-state?workspace_id=my-project"
```

---

### `GET /v1/workspace-timeline`

Get the workspace event timeline.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" "http://127.0.0.1:9091/v1/workspace-timeline?workspace_id=my-project"
```

---

### `GET /v1/workspace-memory`

Get workspace memory (turn summaries).

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" "http://127.0.0.1:9091/v1/workspace-memory?workspace_id=my-project"
```

---

### `GET /v1/workspace-snapshots`

List workspace snapshots.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" "http://127.0.0.1:9091/v1/workspace-snapshots?workspace_id=my-project"
```

---

### `GET /v1/workspace-decisions`

Get the orchestration decision trace.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" "http://127.0.0.1:9091/v1/workspace-decisions?workspace_id=my-project"
```

---

## Intents

### `POST /v1/intents`

Trigger a high-level intent.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/intents \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "intent": "handoff",
    "target": "claude",
    "workspace_id": "my-project"
  }'
```

Available intents:

| Intent | Description |
|--------|-------------|
| `continue` | Continue current work context |
| `resume` | Resume workspace context |
| `review` | Enter review mode |
| `explain` | Enter explain mode |
| `triage` | Enter triage mode |
| `handoff` | Hand off to another agent |

---

## Orchestration

### `GET /v1/orchestration-capabilities`

Get a machine-readable description of Matrix's capabilities. Useful for supervisory AI systems.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" http://127.0.0.1:9091/v1/orchestration-capabilities
```

---

### `POST /v1/modes`

Switch work mode.

```bash
curl -H "X-Matrix-Key: $MATRIX_API_KEY" -X POST http://127.0.0.1:9091/v1/modes \
  -H "Content-Type: application/json" \
  -d '{
    "channel_id": "docs.http",
    "mode": "review"
  }'
```

---

## A2A

### `POST /a2a`

A2A protocol endpoint. Other A2A-compatible agents can call this to interact with Matrix.
The endpoint accepts `application/json` and the A2A-preferred
`application/a2a+json` media type. Send `A2A-Version: 1.0` and current
PascalCase JSON-RPC methods (for example `SendMessage`). A2A 0.3 aliases and
unsupported protocol versions are rejected. The HTTP+JSON binding is available
under `/a2a/rest/`.

Matrix advertises text, JSON data, binary files, image and audio input, and text
output. MIME family matching follows the published card; unsupported media
types and malformed trailing JSON are rejected. See
[protocol coverage](../protocol_coverage.md) for the current upstream pins and
optional capabilities.

The A2A agent card is available at the standard well-known path. If Matrix is
configured with an A2A API key, the card advertises both `X-Matrix-Key` and
Bearer-token security schemes.

---

## Next

- [CLI Reference](CLI-Reference.md) -- the same operations from the terminal
- [Channels](Channels.md) -- set up Telegram and other channels
- [Examples](Examples.md) -- real API usage patterns
