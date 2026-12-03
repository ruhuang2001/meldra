---
title: "Task records and recovery"
description: "What Meldra records for each run, how ownership works, and how to inspect an interrupted task."
---


From v0.5.0, [Stream JSON](./stream-json.md) can leave a clean Run
in `waiting_approval` after releasing its leases. Its operation is recorded as
cancelled before admission; `task resume --approve-detail-hash` revalidates the
exact recorded operation under a new lease. Crash-incomplete approvals remain
subject to ordinary explicit recovery and never grant hash-based approval.

Status: database schema 2; the event envelope remains schema 1. Schema 1 databases
are migrated transactionally to add process records, preserving existing history.
Older binaries reject the newer database rather than rewriting it. The database
stores execution evidence; opening it never resumes a model, a tool, a command,
or a pending approval.

## Driver and layout

The task ledger uses `modernc.org/sqlite`, a pure Go SQLite driver. The
[module file](https://github.com/ruhuang2001/meldra/blob/main/go.mod) records its version
and the project's Go toolchain. It compiles with
`CGO_ENABLED=0` for Darwin/Linux on both amd64 and arm64. SQLite runs locally
in WAL mode with `synchronous=FULL`, foreign keys, a five-second busy timeout,
and a single connection per Store. Mutation transactions use `BEGIN IMMEDIATE`
to serialize competing processes before they read mutable state. This is a local-filesystem design; network
filesystems that do not implement SQLite/advisory-lock semantics are unsupported.

The application places the ledger below `MELDRA_HOME/tasks/`:

```text wrap
tasks/
  tasks.db              # schema and immutable execution history
  tasks.db-wal          # SQLite recovery journal while open
  tasks.db-shm          # SQLite WAL coordination
  artifacts/<sha256>    # deduplicated complete tool outputs
```

Directories are mode 0700 and files are mode 0600. Storage paths reject symlink
components, except macOS's system `/var`, `/tmp`, and `/etc` aliases. Existing
database/WAL/SHM files must be regular files. These files can contain source,
command output, and approved operations: private permissions are not encryption.
The application persists provider identifiers without URL credentials or query
strings, never the API key or raw provider reasoning. Tool output can itself
contain secrets, so users must protect ledger backups as project data.

## Records and transitions

Web tools use the distinct `external_read` effect and approval
operation. They retain source metadata and bounded artifacts, and require
approval before network access. An interrupted external read after dispatch is
unknown, unlike a local read; recovery never silently retries or resolves it as
having no effects. See [Web tools](../docs/integrations/web-tools.md) for backend disclosure and limits.

| Record | Meaning |
| --- | --- |
| Task | User goal, canonical workspace, session identity, current status |
| Run | One execution attempt, configuration, owner label, timestamps and reason |
| ToolCall | Raw bounded arguments and digest, effect, execution phase and result |
| Approval | Exact call/parameters, operation, workspace evidence and decision |
| Event | Stable event ID, task-local sequence, schema, status/reason and associations |
| Process | Run-owned command identity, lifecycle, effects, exit evidence and output artifacts |
| ArtifactRef | Content digest, name and length of an immutable output blob |

**Unreleased:** image-valued MCP results add an optional `content_manifest` field
to the tool result JSON (no SQL schema change). It names the required image/text
manifest artifact even if saving artifacts failed, so replay cannot silently
mistake incomplete image evidence for a text-only result. Existing records with
no manifest retain their text behavior. Older binaries do not support replaying
these image results; use the producing version or newer when continuing them.

Task status is `queued`, `running`, `waiting_approval`, `completed`, `failed`,
`cancelled`, or `interrupted`. `completed` means the model finished its turn;
it does not prove that a patch passes tests. Verification remains separate
tool results and artifact evidence.

Run transitions are `running <-> waiting_approval`, then one terminal result:
`succeeded`, `failed`, `cancelled`, or `interrupted`. A terminal Run cannot be
changed. Explicit resume creates another Run, preserving all earlier attempts.

Tool transitions are:

```text wrap
planned -> running | declined | cancelled
running -> succeeded | failed | declined | cancelled | unknown
unknown -> succeeded | failed | declined | cancelled  (explicit reconciliation only)
```

Ordinary execution cannot transition out of `unknown`. The separate
`ResolveTool` API requires an evidence reason and a finished original Run,
records `tool.reconciled`, and never executes the operation. It never rewrites
the original Run's terminal state. New Runs are rejected while any outcome
remains unknown. A missing result is not evidence of failure or success.

Managed process start calls complete independently of the command itself. Process
records keep lifecycle state and effect certainty separate: a stopped process can
have unknown effects. Run completion waits for owned-process cleanup and evidence
persistence before releasing the workspace lease. Recovery never signals a stored
PID or automatically restarts a process. `task resolve-process` records the user's
evidence without inventing an exit code or changing an earlier Run.

User controls are journaled as received and applied events with stable request
identities. Busy prompt hooks run before the receipt or reference snapshots are
written. A rejected submission leaves a `hook.prompt_blocked` event without its
text or attachments. Accepted snapshots are captured before acknowledgment. A
selected queue request binds its identity and references to `turn.started` so a
crash before the conversation snapshot cannot duplicate it. Pending requests are
shown on recovery and require `/continue-queue` before they are applied.

Run configuration records the mode, permission profile, policy generation and
available approved-plan digest; these describe that attempt, not a reusable grant.

Approvals are scoped to one ToolCall and its exact raw argument digest. They
cannot be reused by a new call or Run. A pending decision can be consumed once
as approved/declined; unresolved decisions expire when a Run ends. File hashes
and patch evidence are supplied by the application, which must revalidate
them immediately before performing a side effect. The ledger does not
authorize an operation by itself.

## Ownership and transaction boundaries

`Acquire` locks two identities in each namespace: task identity within this
store, and workspace identity across stores. Directory device/inode identities
prevent case aliases on default macOS filesystems from bypassing ownership.
Primary locks live in `~/.meldra-locks`, with additional legacy OS-cache
`meldra/locks/` locks for older builds. Changing `MELDRA_HOME` does not allow a
second writer, and cache eviction does not remove the primary ownership.
Stop older builds before upgrading and never remove active lock files.
Canonicalization resolves workspace symlinks
before reading filesystem identity. Mutations revalidate the store and workspace
directory and lock file identities; replacement fails closed.
This serializes Meldra executions in the same workspace; it does not prevent
an editor, Git, another program, or a process ignoring advisory locks from
changing files. The application compares before/after evidence on recovery.

The lock descriptors are close-on-exec and held for the Lease lifetime.
They are released by normal close or process death, including SIGKILL. Lock
files are intentionally never removed: removing a locked inode would allow
another process to acquire a different inode for the same path. A PID or stale
lock file is never considered proof that an execution is alive. Unsupported
platforms reject execution ownership instead of falling back to a process-local
mutex. Inspection does not acquire a workspace or task Lease.

All execution mutations require the matching live Lease. Each state change and
its event append share one SQLite transaction. Events are task-local monotonic
sequences, queried by `after` cursor in pages of at most 1,000. The protocol
includes schema version 1, event ID, Run/ToolCall association, status and reason.
Provider-call replay lookup uses a task-scoped expression index and loads at
most one bounded record; it does not decode the whole history for every tool.
The index is rebuildable and added idempotently to existing schema 1 stores;
older binaries can still read those stores. Empty provider IDs are not replay
identities. Custom-provider calls additionally carry a response-based replay
scope. Recovery pages unknown calls and reads only their approvals; the context
query decodes at most the most recent 30 tool calls and 10 managed processes.
Inspection can open an existing store without resolving execution lock paths.

**Unreleased:** New Runs record an explicit `provider_api` alongside the sanitized
provider URL; an unset protocol stays absent. `model.completed` records the actual
protocol, including when it was selected automatically. Chat Completions replay scopes include the protocol so the two APIs can
share a base URL without treating unrelated tool calls as the same call.
Existing Responses replay identities do not change.

The application commits tool intent before starting the handler and commits
the outcome after completion. SQLite cannot atomically commit an external
command or filesystem edit. Explicit recovery marks formerly planned calls
cancelled, formerly running calls unknown, and active managed processes
unknown (`state='unknown'`, `effects='unknown'`), then marks their Run
interrupted. It runs no tools and expires pending approvals. Normal
cancellation also keeps unrecorded started outcomes unknown rather than
asserting that no effect occurred.

## Context compaction

**Unreleased:** forked snapshots label copied messages as `inherited`. These
messages retain their text and attachment references but have no child request
sequence or control ID. Model changes and compaction do not try to match them to
the child's execution ledger. Listing and loading both reject inconsistent
inherited identities; unresolved tool, approval, and process records still block
session controls and compaction.

For pre-marker forks, a leading history segment is recognized only when its
contents and references match the parent's available snapshot and the parent's
ledger records the matching fork event. A successful model change or compaction
persists the verified markers through the ordinary atomic snapshot save. Listing
never migrates or writes files. Missing or changed parent evidence is an error,
not permission to ignore unmatched child requests. Older binaries reject snapshots
with the new field; back up the complete private state before downgrading.

Compaction preserves execution records and stores the summary as
conversation metadata. It never changes an admitted operation, tool outcome,
approval, or process result. Unknown tool outcomes, unknown process effects, and
pending approvals prevent compaction until explicitly resolved.

The application first saves an immutable `context-compaction.json` artifact,
then atomically saves the session with the summary, recent message tail, and
cleared provider response ID, and finally appends `context.compacted`. The
snapshot retains the artifact reference and source-sequence watermark so resume
can verify the evidence even if the final event append failed. Artifact and
snapshot failures stop execution; a missing final event is an audit gap, not
evidence that the session was unchanged. Recovery never repeats inference.
After snapshot replacement begins, its event commit uses a separate bounded
cancellation lifetime; a late cancellation cannot advertise a rollback.

Artifact schema 1 includes trigger and focus, before/after byte measurements,
source turn sequences, retained message indexes, verbatim original user requests,
the summary, and every folded call ID. Call evidence includes the tool name,
status, argument digest, and original outcome artifact references. Repeated
compaction carries the earlier request and call evidence forward without
duplicating requests. Raw provider reasoning and credentials are excluded.
Requests exceeding the display limit are first saved as `user-request.txt`
artifacts referenced by `turn.started`, so compaction reads full text rather
than a truncated snapshot. Recent nonfolded calls retain bounded arguments,
parameter digests, statuses, output excerpts, and outcome artifact references
when rebuilding context.

Each `context.compacted` event records `trigger` (`manual` or `threshold`),
`focus`, `from_bytes`, `to_bytes`, `kept_messages`, `source_turns`, `artifact`,
`compacted_calls`, and `compacted_call_count`. The event's call list may be
bounded to fit the 64 KiB event limit; its artifact retains the complete list.
No database migration or new event-envelope schema is required.

`meldra task show TASK_ID` lists every compaction with its trigger, source
sequence range, byte measurements, artifact ID, and each folded call ID resolved
to its original tool name and current recorded status. `--json` adds a
`compactions` array with the same metadata, full `compacted_calls`, and resolved
`tool_calls`. Inspection pages all events and validates artifact length, digest,
schema, call count, and referenced call identities. Missing or corrupt evidence
is an error rather than a silently incomplete call list. These commands remain
read-only and never call the model or recover a task.

## Request review (unreleased)

`observe` identifies one request by a Run with one `turn.started`. Its step IDs are durable task-local event sequences, not indices into a filtered list. Inspection uses SQLite `mode=ro` and `query_only`, without migrations, execution leases, or recovery. Request history and its diagnostics are read from one transactional snapshot, while the Run row and the summary's task listing are read separately. SQLite may create WAL/shared-memory coordination files in an existing ledger directory; it never authorizes execution. A summary without an existing store does not create one. Legacy sessions without imported records are not inspected or imported; missing request history in imported tasks is flagged.

New Runs snapshot the Meldra version, model/provider, context and command budgets, and approval policy. A declared fixture digest is attached only to the first request in a fresh session. `model.completed` means that Meldra accepted the response, not just that the provider returned a completed status. Invalid responses produce `model.failed` with measured duration and available usage but no tool proposals or dispatch. Each accepted completion stores a count and the first 32 proposed tool names, parameter and provider-call digests. User-visible text accompanying a tool proposal has a bounded preview; reasoning and compaction prompts are not sampled. `tool.started` counts a dispatch, not an admitted external effect. Reuse, rejection, approval, result, and process state are separate evidence. Model timings wrap inference, including threshold compaction and failed calls. The tool split uses time spent at a synchronous approval prompt inside the handler; missing observations, external elicitation, and suspension do not acquire a synthetic duration.

Explicit `request.feedback` events reference an earlier non-feedback step of the same Run and contain a label, bounded evidence, and an optional case digest. An append validates ownership of the target in the same transaction. It does not modify the Run status, the task snapshot, or any original result. Labels are projected at read time and never become recovery instructions. Opt-in reports and content-addressed cases are written atomically under `MELDRA_HOME/observations/` with private permissions. See [the review workflow](../docs/guides/request-review.md).

## Limits, retention and corruption

- Tool arguments and approval evidence: 1 MiB each.
- Tool result text: 256 KiB; error/reason text: 64 KiB.
- Event data: 64 KiB; results may reference at most 128 artifacts.
- Artifact: 16 MiB each, at most 256 MiB in the artifact directory.
- SQLite: 256 MiB, translated to a page-count limit using the database page size.
- WAL: checkpoint every 256 pages, target retained journal size 4 MiB.

The WAL retention target is not a peak disk-usage guarantee: an in-flight write
or reader can delay checkpointing. Existing WAL files are permitted to exceed
the page cap so SQLite can recover them. Artifact quota exhaustion preserves the
known bounded result and marks it truncated; other persistence errors stop
execution. Stale `.pending-*` artifacts are reclaimed while holding the database
write transaction, excluding active writers. Artifact writes use a private
temporary file, file sync, rename and directory sync. References verify both
length and SHA-256 when read. A crash can leave an unreferenced artifact;
it does not turn an incomplete tool into success. Failed writes attempt to
remove newly promoted files under another write transaction, after checking
committed save events and tool references. Capacity-driven cleanup reclaims
unreferenced digest files left by process death. No retention job deletes
committed execution history. Back up and archive the entire closed store
when necessary; deleting only the WAL while a database is live is unsafe.

`PRAGMA user_version` is checked before migration or enabling WAL. Schema 0
(an empty pre-ledger database) migrates transactionally to schema 1, and schema 1
migrates transactionally to schema 2 (adding the `processes` table and indexes);
repeated opens leave the schema unchanged. Versions newer than this binary are
rejected. The database page limit is applied before schema or index writes. Each
rebuildable index is attempted in its own transaction; an index that cannot fit is
deferred on SQLITE_FULL so existing records remain readable and the store can
reopen. Corrupt JSON records and digest mismatches are reported, not silently
repaired.

Legacy JSON sessions are validated by the app and imported transactionally by
source session ID plus SHA-256. Repeated import of an identical source is a
no-op; a changed snapshot is associated with the same task identity rather than
creating duplicate tasks. Original files are retained. The imported record
explicitly marks missing historical tool evidence; no outcomes are fabricated.
