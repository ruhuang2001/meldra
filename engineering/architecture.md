---
title: "Architecture"
description: "How Meldra's processes, packages, execution lifetimes, persistence, and recovery fit together."
---


Meldra is a local coding agent that runs one turn at a time. Its runtime provides
versioned execution history, task/workspace ownership, structured tool outcomes,
explicit recovery, scoped project context, MCP integration, Skills, and runtime
controls.

Closing the terminal ends the current execution. There is no daemon, scheduler,
automatic restart, detach/attach protocol, or multi-agent execution. Persistence
lets users inspect and explicitly continue work.

## Dependency direction

```text wrap
main.go                          process entry and link-time version
  -> internal/app                signals, CLI/TUI and Agent
       contains Workspace, SessionTools, SessionSaver and taskExecution
       -> internal/provider      Inference interface; OpenAI protocol adapters and SDK
       -> internal/tool          contracts, observation and validated dispatch
       -> internal/task          record types and transition rules
       -> internal/store         SQLite records, artifacts and execution leases
            -> internal/task
```

`taskExecution` is currently in `internal/app`. It composes the agent, workspace
and store and surrounds real execution with durable records. `internal/task`
contains data contracts and transition rules; it does **not** invoke a Provider,
run tools or schedule work. `internal/store` depends on those contracts, not on
the UI or model SDK. Workspace/SessionTools register handler callbacks with the
tool registry; the tool package does not import the application to invoke them.
A future extraction of orchestration must preserve these
directions rather than pretending a package rename already achieved it.

Production application code does not import the model SDK directly. Boundary
checks and fake-provider tests protect this separation; HTTP/SSE integration
tests exercise the actual provider adapter.

**Unreleased:** `internal/tool` also defines ordered text/image result content
without SDK types. The provider consumes this contract to encode Responses
function outputs. The app validates MCP images and persists their binary
artifacts before inference; the store still depends only on `internal/task`.

## Agent and application

`Agent.Run` reads interactive requests. `Agent.RunTurn(ctx, input)` executes one
request without reading terminal input; a turn can make multiple model requests
and tool calls. The CLI and TUI construct the same task-recording adapter. A bare
Agent constructed by an embedding caller or unit test does not automatically
create a durable task store.

An Agent owns mutable conversation state and rejects concurrent `RunTurn` calls
with `ErrAgentBusy`. Workspace tool dispatch separately rejects overlap on its
mutable edit/undo state. Cross-process execution ownership is provided by the
store lease, not by either of these in-process guards. A future parallel runner
must create separate agents and workspaces.

`SessionSaver` remains a narrow interface. Conversation messages, plan and
summary use the existing bounded JSON format with private permissions, atomic
replacement, directory synchronization and stale-save rejection. The ledger is
the source of evidence about executed tools; a conversation summary is not a
replacement for it.

`RuntimePolicy` owns the execution mode, permission profile, and control
generation. It classifies the actual invocation and is checked at dispatch and
before side-effect admission. Plan permits workspace reads, read-only diff
verification (`verify` with `preset="diff"`), task metadata, and stopping an
owned managed process; it cannot be widened by Skills, `AGENTS.md`, or automatic
approval. User controls invalidate old-generation operations. They journal
received and applied request identities separately, while the Agent remains the
single conversation writer.

Application, Run, inference, approval, and managed-process cancellation have
separate lifetimes. Stopping a turn preserves the application. Steering stops
inference or waits for an admitted operation's boundary, then rebuilds valid
provider context. Recovered queued requests require `/continue-queue`; inspecting
history or resuming an unrelated prompt does not execute them automatically.

## Provider and context

`provider.Inference` uses Meldra request/result types. Its adapters own SDK
conversion, streaming fallback, response-size limits, idle watchdogs and gateway
compatibility. Clients are serial conversation objects and must not be shared
between concurrent agents. **Unreleased:** Chat Completions always rebuilds
local history; only native Responses can continue by response ID. The provider
owns Responses-first negotiation and exposes protocol and continuation capabilities
for the current model. The app uses them for context budgets and tool replay,
including the first tool call after fallback. Explicit protocol choices bypass
negotiation. See [provider streaming and continuation](../docs/adr/0003-provider-streams.md).

Provider-owned continuation items preserve protocol metadata, including opaque
fields required for replay. They are in-memory conversation inputs, not a
versioned durable checkpoint format. The task ledger stores model request and
completion events and available token counts, not raw provider reasoning or API
keys. Configuration records retain the model, sanitized provider identity and
workspace.

Custom-provider replay compaction preserves ordering and protected protocol
fields. Incremental size accounting removes repeated full-input JSON encoding
from the older compaction loop.

`ProjectContext` loads the root `AGENTS.md` and scoped ancestors for accessed
paths. Its digest invalidates edits generated before newly discovered or changed
rules were shown to the model. Explicit file references retain immutable content
in task artifacts, with structured path/range/digest metadata in the request and
session. They remain quoted data. The runtime does not interpret reference
syntax inside a remote MCP prompt as a local file selection.

Plan mode is selected before external MCP startup; switching a session from Plan
to Build connects configured MCP servers before continuing. Managed process tools
remain private to agent Runs because an `mcp serve` invocation finishes its own
Run. External tool capacity is derived from the actual built-in catalog under the
provider's limit.

**Unreleased:** a private per-server `allow_during_process` list permits exact
advertised MCP tools during a managed command. The invocation permit carries
this grant; process exclusion still blocks built-in writes and commands.
Unknown effects, persistence failures, and stale policy generations remain
blocking, including at post-approval dispatch. The list is part of the MCP
connection fingerprint. This grants trusted external code overlapping access
to the running app, not read-only semantics or parallel Agent/Workspace calls.

## Tools, approvals and execution records

`tool.Definition` contains a JSON schema and a context-aware handler. The registry
rejects duplicate names/missing handlers and cancelled calls before dispatch.
Existing handlers can retain text/error implementations while execution-point
observations supply structured status, exit code, elapsed time, truncation and
retry information. The model still receives compatible human-readable output.
The task adapter adds bounded artifact references to the persisted result.

Built-in `web_fetch` and optional DeepSeek `web_search` use the
distinct `external_read` effect. They are policy reads with explicit network
approval, and their lost-response outcomes remain unknown. The shared Workspace
handlers serve CLI, TUI and MCP. See [Web tools](../docs/integrations/web-tools.md) for DNS-at-dial
validation, hosted disclosure, metadata and bounded artifacts.

The real execution sequence is:

1. Acquire task and canonical workspace ownership, then create a Run.
2. Persist each tool's arguments, parameter hash and planned state before
   execution; transition it to running before calling the handler.
3. For an operation requiring approval, save the pending request before asking
   the user and persist its decision before the side effect. File approvals
   include the reviewed before/after fingerprints. Unused pending approvals
   expire when their run ends.
4. Execute using the current request context, then persist the result and
   bounded artifacts before scheduling more work.
5. Record the terminal Run status, preserving prior attempts, and release the
   ownership lease. A persistence failure stops subsequent side effects.

Session tools follow the same rule: a failed plan/summary save stops the current
batch and further model requests. Failure before snapshot replacement records a
known failed call; failure after replacement but before directory synchronization
records an unknown outcome requiring explicit reconciliation. Unconfirmed metadata
is not published to the in-memory session. Invalid tool arguments remain ordinary
recoverable failures.

The workspace still owns path restrictions, command allowlists, diff previews,
atomic single-file replacement, in-process rollback and undo. A persisted
approval is tied to one operation; it is not transferable permission for a later
changed command or patch. This is not an OS sandbox: an approved program can
access the user's filesystem, network and other external systems.

## Record model and ownership

| Record | Meaning |
| --- | --- |
| Task | Goal, canonical workspace, session association and latest overall state |
| Run | One execution attempt, configuration, executor, timestamps and immutable terminal outcome |
| ToolCall | Provider call identity, parameters, effect class, execution state and structured result |
| Approval | Pending/approved/declined/expired decision bound to a call and reviewed operation |
| Process | Run-owned command identity, lifecycle state, effect certainty, exit evidence, and output artifacts |
| Event | Task-local monotonic sequence, schema version, IDs and execution linkage |
| ArtifactRef | Digest, name and size of retained tool/verification output |

Task states are `queued`, `running`, `waiting_approval`, `completed`, `failed`,
`cancelled` and `interrupted`. Runs use `succeeded` as their successful terminal
state. Tool calls move from `planned` to `running`, then to `succeeded`, `failed`,
`declined`, `cancelled` or `unknown`; planned work can be declined/cancelled before
starting. `unknown` means the effect cannot be established from durable records.
It is not interchangeable with cancellation or failure.

Store writes use SQLite transactions. Partial indexes reject multiple active
runs for the same task. Advisory file locks cover the task and canonical writable
workspace for the whole turn, across processes using the same user home. Separate `MELDRA_HOME` directories still contend on workspace ownership.
Primary locks live in `~/.meldra-locks`; legacy cache locks are also held to
exclude older builds. Cache eviction cannot bypass the primary locks.
Lock file identity is rechecked before recording side effects. Locks release
when their process exits; their files are
not deleted, because unlinking a held lock would allow a different inode to be
locked. Editors and unrelated tools do not participate in this protocol.

SQLite cannot atomically commit an external command or several file changes with
its tool record. The implementation provides explicit uncertainty and recovery,
not exactly-once execution of arbitrary side effects.

## Exit and recovery

The process entry handles Ctrl-C, SIGTERM and SIGHUP. Cancellation reaches model
requests and tools; command execution kills its owned process group and bounds
pipe cleanup. The task adapter gives terminal-state persistence a bounded
five-second context independent of the cancelled request. Normal EOF after
`--prompt` finishes the request before ending input. A real terminal hangup ends
the current task.

TUI output remains writable during cancellation until terminal
cleanup finishes, so Ctrl-C and SIGTERM can restore keyboard protocols and
cursor modes before returning to the shell. Each terminal write retains its
one-second deadline.

SIGKILL, power loss and children that escape their process group remain limits:
cleanup and final persistence may not happen. Starting Meldra or listing records
does not resume them. A recorded running state can remain stale until explicit
recovery, and inspection says so.

`task resume ID` reacquires ownership and marks abandoned attempts interrupted.
Previously planned operations are cancelled; operations that had started but
lack a saved result become unknown; active managed processes become unknown
(`state='unknown'`, `effects='unknown'`). Supported file operations are reconciled
against recorded hashes, existence, modes and auxiliary directory states, and
interrupted read-only tools are resolved as failed with no side effects.
Complete postimages confirm a completed change; complete preimages indicate no
net change. Residual write-temporary files, mixed states, external edits and
older evidence without auxiliary metadata remain unresolved. Recovery never
deletes unowned temporary files or overwrites current workspace files.

Unknown external commands require inspection and an explicit
`task resolve ID CALL_ID --outcome succeeded|failed --reason TEXT`; unresolved
managed processes require `task resolve-process ID PROCESS_ID --reason TEXT`.
Resolution records evidence without invoking a tool or changing an old Run's
outcome. Unresolved calls or processes prevent a new run. Re-delivery of the same
provider call ID and parameter hash uses its recorded result; that check is not a
promise to recognize arbitrarily reworded commands with new IDs. Custom-provider
replay additionally includes provider/model and response identity, so a call ID
reused by a new response is a new operation. These providers must supply stable
response IDs; missing or duplicate tool call IDs are rejected before execution.

Recovery context includes the original goal, missing-history markers, a bounded
excerpt of recent tool results, and recent managed-process lifecycle and log
evidence, alongside conversation messages and summary. The full stored ledger
remains inspectable; the entire history is not sent to the model on every resume.

## Storage and limits

Under `MELDRA_HOME` (default `~/.meldra`):

```text wrap
config.toml / credentials.env   settings and credentials
mcp.json / mcp-oauth-*.json     optional MCP server configuration and OAuth caches
update-check.json               cached 24-hour stable release check metadata
sessions/                       preserved legacy 0.1.x snapshots
tasks/tasks.db                  versioned SQLite database, WAL mode, FULL sync
tasks/sessions/                 current bounded conversation snapshots
tasks/artifacts/<sha256>        retained output referenced by task records
```

Execution locks live in `~/.meldra-locks` and the legacy
`os.UserCacheDir()/meldra/locks`, outside the task database. Stop all old builds
before upgrading; the legacy compatibility locks cannot protect an old binary
whose cache locks have already been deleted. Do not delete either lock namespace
while any Meldra process is running. Private storage roots and descendants reject
symlinks; external ancestors such as a system-provided home alias are resolved.
Unknown newer database schemas are rejected instead of downgraded.

| Bound | Current limit |
| --- | --- |
| Tool arguments / approval evidence object | 1 MiB |
| Persisted tool excerpt / model-facing command output | 256 KiB |
| Retained command log before artifact persistence | 16 MiB |
| Event data | 64 KiB |
| One store artifact | 16 MiB |
| Total artifact files per store | 256 MiB |
| SQLite database pages | 256 MiB |
| One JSON session snapshot | 2 MiB, at most 100 messages |
| Built-in command duration | 600 seconds by default, configurable up to 86400 seconds |
| One AGENTS.md / active project instructions | 32 KiB / 128 KiB (at most 1024 inspected directories) |
| One reference source / retained reference | 1 MiB / 64 KiB |
| References per request / total retained content | 32 / 128 KiB |
| Accepted pending control requests | 32 |
| File edits / patch per operation | 4 MiB per file, 8 MiB combined before/after, 1 MiB diff preview, at most 32 files |

Managed process records distinguish a successful start from process completion
and distinguish lifecycle state from effect certainty. The owning Run retains
its workspace lease until owned groups are stopped/reaped and final records are
saved. Commands block other commands and file writes while active. Output drains
independently of bounded retention and live presentation. An interrupted process
may be `stopped` with `unknown` effects; explicit reconciliation clears that gate
without restarting a process or signaling a persisted PID.

Commands combine stdout/stderr into a 256 KiB model-facing excerpt
and a log of up to 16 MiB, which is persisted as an artifact. Log output beyond
that bound is discarded with a trailing truncation marker. Patch/edit and other
tool-result artifacts retain their already bounded text. Database, WAL/SHM, snapshots, locks and temporary
files are separate, so the database page cap is not a hard cap on the whole data
directory. Stale temporary artifacts are removed under the database write
transaction. Failed writes attempt to remove their new, unreferenced artifact;
when capacity is needed, digest files with neither a committed save event nor a
tool-result reference are reclaimed. Committed artifacts are not pruned.
Artifact quota exhaustion retains the bounded tool result with `truncated=true`.
Other artifact failures stop execution after attempting to persist the known
tool outcome; database failures still stop recording/execution. Existing WAL
files may exceed the page cap and are recovered by SQLite. Back up stopped
stores before maintenance; copying only a live `tasks.db` is unsafe.

## CLI inspection and legacy compatibility

`tasks [--json]` returns the latest 1000 task records across workspaces; retain
known IDs to inspect older tasks. `task show ID --json` includes runs, calls,
processes, approvals, and artifact references. `task events ID --json [--after N]`
returns at most 1000 sequenced JSONL events. Advance the cursor to the last
returned `sequence` until the result is empty. Inspection returns the recorded
state at query time; it is not a live subscription and does not acquire an
execution lease or call a model.

Legacy `sessions`, `resume SESSION_ID` and the session picker remain available.
`resume latest` chooses from the current workspace (or explicit `--workspace`).
Lists merge legacy and current snapshots, prefer the current snapshot with the
same ID, and report invalid snapshots as skipped. Empty/corrupt snapshots are not
a complete inventory of task execution: a ledger record can outlive a usable
conversation snapshot. Import validates and retains original bytes, deduplicates
the source ID/content digest, and marks missing historical tool records instead
of inventing successes. New messages are written under `tasks/sessions/`.
Task snapshots include an optional `last_request_sequence` watermark. Explicit
resume pages durable `turn.started` requests after that watermark and saves the
repaired snapshot before creating the next Run. This preserves user changes of
intent across the event/snapshot crash gap without duplicating saved requests.
Older task snapshots without a watermark replay all durable requests once in
sequence, then save a watermark. Previously saved requests may appear twice on
that first upgrade; a flag stored with the snapshot keeps the recovery note
available after another interruption. Wall-clock timestamps and
repeated prompt text are not used to discard requests. Cancelling an idle legacy resume
does not create a task-era snapshot before the legacy source is imported.

See the [upgrade and downgrade guide](../docs/reference/upgrading.md) for
whole-store backups and legacy snapshot limits.

## Context budgets and compaction measurement

Native Responses uses `max_turn_context_bytes` as the compaction denominator.
Custom endpoints use the smaller of that value and `max_custom_turn_input_bytes`
plus omission-marker trimming. Attachment payloads have their own limits.

**Unreleased:** setting `context_window_tokens` adds a token trigger. After the
first successful response, the application pairs the provider-reported
`input_tokens` with the byte count of the request it built and scales later byte
measurements by that ratio; compaction starts at `compact_threshold_percent` of
the configured window. The byte budget remains a hard ceiling, and no token
estimate exists until a response calibrates it.

## Where this stops

The records described here support one writer per task and workspace. Independent
child workspaces, parent/child contracts, inherited budgets, and serial result
integration could be built on them later. No shared-workspace parallel writer,
distributed scheduler, or cloud service is implied by the current architecture.

Build, test, and release commands are in the [development guide](../docs/engineering/development.md).
