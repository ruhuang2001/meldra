---
title: "Task records and recovery"
description: "Inspect a recorded attempt, reconcile uncertain effects, and resume without repeating work."
---

A **Task** is the user's goal in a workspace. A **Run** is one attempt; resuming
creates a new Run, not a new verdict on the old one. A `completed` Task means
the model finished its turn, not that its patch passed tests. Use recorded tool
results, verification output and artifacts to establish what happened.

## Inspect before resuming

```sh
meldra tasks --json
meldra task show TASK_ID --json
meldra task events TASK_ID --json --after 0
```

`tasks` lists the latest 1,000 tasks across workspaces. Keep IDs to inspect older
ones. `task show` includes runs, tool calls, approvals, processes and artifact
references. For a long event history, pass the last returned `sequence` as
`--after` until the page is empty (up to 1,000 JSON lines per page). This cursor
is **task-local and durable**, unlike the process-local `seq` in [Stream JSON](./stream-json.md).
Inspection does not take an execution lease, call the model or recover a task.
A `running` row may be the last record left by a dead process.

**Unreleased:** a Run records `provider_api` only when explicitly set. Inspect
`model.completed` for the protocol actually used after automatic selection.
Chat Completions replay identities include the protocol so calls at a shared
API root do not collide; existing Responses identities are unchanged.

## Recover an interrupted attempt

`meldra task resume TASK_ID` requests **execution**, not just inspection. It
reacquires the task and workspace leases before reconciling an abandoned Run:

- Planned calls that never started are cancelled. A started call without a
  durable result is `unknown` until evidence establishes its effect. Recovery
  can establish that an interrupted local read had no effect; it cannot make
  that assumption about a [network read](../docs/integrations/web-tools.md).
- For supported file operations, complete before/after evidence can establish
  no net change or confirm the edit. Mixed states, external edits or incomplete
  evidence remain unresolved. Recovery does not overwrite files to make them
  match a recorded state.
- A successful process *start* is not a successful command exit. Even a stopped
  process can have unknown effects. Recovery does not restart a command or
  signal a PID from the ledger.

Unresolved calls or processes block the next Run. Inspect the workspace, logs
and external result before recording what you found. Use the **ledger** call
or process ID from `task show`, not a provider call ID. For example, if you
verified a command's output against its expected digest:

```sh
meldra task resolve TASK_ID CALL_ID --outcome succeeded --reason 'Verified the expected output against its digest'
meldra task resolve-process TASK_ID PROCESS_ID --reason 'Checked the command log and resulting files'
```

Use `--outcome failed` when the evidence establishes failure; if you cannot
tell, leave it unknown. Resolution records evidence without executing the
operation or changing the original Run's outcome. Resume when ready to
continue. Recovered queued prompts still require `/continue-queue`.

**Pending approval is a separate case.** A clean noninteractive suspension
leaves the Run `waiting_approval` and the call cancelled **before admission**.
Review the [exact approval and hash-resume protocol](./stream-json.md#approval-and-recovery).
Ordinary resume expires old approvals; it does not grant one. A crash-incomplete
approval cannot be consumed by hash.

## Context compaction

A [compacted summary](../docs/guides/context-compaction.md) is conversation
metadata, not a replacement for execution evidence. `task show --json` exposes
`compactions` with the trigger, source sequences, byte measurements, artifact
reference and folded call IDs resolved to tool records. The `context.compacted`
event may list only a sample; its artifact retains the complete list. Missing
or corrupt evidence is an error. If the snapshot was saved but the final event
was not, the missing event does **not** mean the old conversation is intact.
Unknown outcomes, unknown process effects and pending approvals block compaction.

**Unreleased:** inherited messages in a fork belong to the parent's history,
not to tool calls in the child Run. Keep the parent's snapshot and fork event
when continuing older forks. For per-request diagnosis, see [request review](../docs/guides/request-review.md):
its step IDs are durable event sequences, and feedback labels do not change
the recorded outcome or instruct recovery.

## Storage, limits and upgrades

Use a local filesystem. The ledger lives in `MELDRA_HOME/tasks/tasks.db`, with
conversation snapshots in `tasks/sessions/` and retained output under
`tasks/artifacts/<sha256>`. A tool's text result is bounded (256 KiB); a command
can have a longer, still bounded log artifact (up to 16 MiB). `truncated` is
not proof that the command failed. The store permits up to 256 MiB of artifacts;
the separate 256 MiB database page cap does not bound WAL or total disk use.
See the [store limits and schema](../internal/store/store.go), [record types](../internal/task/task.go)
and [process evidence](../internal/task/process.go) for exact values and fields.

**Unreleased:** for an MCP image result, `content_manifest` identifies required
artifact evidence. A missing manifest artifact is not a text-only result. Use
the producing version or newer to continue tasks containing these results.

Changing `MELDRA_HOME` does not bypass ownership of the same workspace. Never
remove active lock files in `~/.meldra-locks` or the legacy cache to clear a
busy state: a second writer could lock a different inode. Stop all Meldra
processes and back up the **whole private home**, not just `tasks.db`, before
maintenance. Private permissions are not encryption; tool output can contain secrets.

Database schema 1 migrates to 2 for process records; the event envelope remains
version 1. An older binary that understands only schema 1 cannot open the
migrated store. A legacy session import retains the original snapshot and marks
missing tool history rather than inventing outcomes. An older task snapshot
without a request watermark may show duplicate prompts on its first recovery.
See [upgrades and downgrades](../docs/reference/upgrading.md) before switching binaries.
