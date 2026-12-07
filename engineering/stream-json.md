---
title: "Stream JSON output"
description: "Consume Meldra's one-prompt JSONL protocol and resume an exactly approved operation."
---

The CLI accepts `--output-format text|stream-json`.
The default is `text`. Stream JSON runs exactly one `--prompt`, never reads stdin,
and never enters the TUI, input picker or interactive approval flow.

```sh wrap
meldra --workspace /path/to/project --prompt 'Inspect this project.' --output-format stream-json
meldra task resume TASK_ID --approve-detail-hash HASH
```

Stdout contains only JSON objects, one per line. Human tool previews and error
summaries go to stderr. Stream consumers must read promptly: an output failure
or stalled pipe stops execution. A broken transport may leave an incomplete
last line; [inspect the task record](./task-records.md#inspect-before-resuming)
before retrying. A missing final line does not tell you whether a tool ran.

## Version 1 envelope

Use the [v1 protocol fixture](../scripts/fixtures/stream-json-v1.json) for the
envelope keys and the payload keys and types for each `kind`. `required_envelope`
and `required_data` distinguish required fields from optional ones. The
[stream transcript check](../scripts/capability-e2e.py) compares real CLI output
against this fixture.

Read `schema_version` before interpreting `data`. In v1, `seq` starts at 1 in
each process and increases with every line; `time` is UTC RFC3339. `seq` is
not a durable cursor. To find a tool call after the process exits, use the
event's task and Run IDs and match `tool_call_id` to `provider_call_id` in
`meldra task show TASK_ID --json`. An explicitly approved replay has a new
`approved_<original-ledger-call-id>` identity in its new Run.

Consume either deltas or complete `assistant_message` text for each response;
concatenating both duplicates the answer. Complete messages are emitted even
when deltas were delivered. Several model responses can occur in one turn.
Usage metrics are cumulative for that turn. A tool status describes the tool,
while successful turn completion describes completion of the model interaction;
it does not assert that every proposed tool succeeded. Reasoning and provider
request bodies are excluded from this presentation protocol.

Consumers must ignore unknown kinds. Internal UI and ledger events are separate
contracts. Startup failures may emit `error` and `session_end` before a session
exists. Usage errors write only a human diagnostic to stderr.

## Approval and recovery

An operation requiring human approval records its pending approval durably, emits
`approval_required`, and stops the tool batch. The call is recorded as cancelled
before side-effect admission, and the Task/Run remain `waiting_approval`. The
process releases its leases and exits **3**. No later calls in that response run.

After reviewing the operation, use the emitted task ID and `detail_hash`:

```sh wrap
meldra task resume TASK_ID --approve-detail-hash HASH
```

This defaults to `stream-json` and resumes in the saved workspace. The hash is
an opaque SHA-256 binding to that pending approval, its original parameter
hash, full preview digest, file/command fingerprints, policy and inspected
project instructions. The new process acquires the same leases,
validates the pending record, recovers the old Run, and re-prepares exactly the
stored operation before any new model request. Its new approval records the
consumed hash and source `detail-hash`. It grants one operation only; further
operations require their own approval. It cannot expand Plan permissions.

A wrong, expired, already used, cross-task or crash-incomplete hash grants
nothing. Changed files, command specification, project instructions or policy
require fresh review. Generic resume without a hash uses existing explicit
recovery, expires old approvals and asks the model to continue; it does not
authorize the old operation. Command approval binds the exact executable,
arguments and execution configuration, not every file arbitrary code might read.
Command execution still uses your OS user privileges.

Undo approvals persist bounded before/after contents and created-directory
evidence in a private, digest-checked artifact. Exact resume restores that
prepared undo only after checking the artifact, paths, current file preimages
and project instruction scopes. Missing or corrupt evidence fails closed.

MCP approvals also bind the selected server's configuration, resolved executable
path and content digest, effective environment, URL, authentication configuration
and OAuth login generation. Only their combined digest is retained in approval
metadata; literal environment values and credentials are not copied there.
Changed evidence is rejected before connecting any transport and checked again
before dispatch. Normal OAuth token refresh keeps the login generation; logout
or another login invalidates the approval. The digest describes the connection
configuration, not an assertion about a remote server's current account data.
Executable inspection is cancellable and limited to regular files up to 1 GiB.
MCP argument previews use the same compact JSON representation before and after
persistence, so whitespace and JSON escaping do not invalidate unchanged calls.

`--auto-approve` should be used **only in an isolated environment**, such as a
disposable CI container or VM. It is the noninteractive equivalent of approving
eligible operations; it is not an OS sandbox and never expands Plan mode. It
cannot be combined with `--approve-detail-hash`.

Exit codes are **0** for completed execution, **1** for execution/configuration/IO
errors, **2** for invalid stream options, and **3** for required approval. Normal
completion ends with `session_end` status `succeeded`, reason `completed`;
approval uses `waiting_approval`/`approval_required`, errors use `failed`/`error`,
and cancellation uses `cancelled`/`cancelled`.
