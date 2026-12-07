---
title: "Architecture"
description: "Where Meldra executes work, admits side effects, and records what happened."
---

Meldra runs in the foreground. Closing the terminal ends execution; saving a
conversation lets a person continue it later, not a scheduler restart it.

## Dependency direction

The [application's task execution adapter](../internal/app/task_execution.go)
connects three things that should remain independent: [inference](../internal/provider/responses.go),
[tool dispatch](../internal/tool/tool.go), and [durable records](../internal/task/task.go).
The store can inspect a task without a model or terminal. The tool registry can
call a workspace handler without importing the application. Keep orchestration on
the application side of those interfaces when moving code.

[`TestProductionImports`](../architecture_test.go) is the executable package map:
it checks allowed internal imports in production Go files, confines OpenAI SDK
imports to the provider, and keeps terminal UI dependencies in the app.

The provider chooses the protocol unless one is pinned. The app uses the active
model's capabilities when budgeting context and replaying tools: Chat Completions
rebuilds local history; only native Responses can continue by response ID.
See [provider streaming and continuation](../docs/adr/0003-provider-streams.md).

## Who owns execution?

One [Agent](../internal/app/agent.go) writes the conversation; one Run owns the
work. Do not share an Agent or mutable Workspace to get parallel turns. Stopping
a turn should leave chat usable, but a managed command must not outlive its
Run's ownership. The [workspace lease](../internal/store/lease.go) excludes other
Meldra writers, not editors or arbitrary programs. See [foreground controls](../docs/guides/controls.md).

Judge an operation by what will actually run. An instruction, model proposal
or earlier approval is not permission for a changed operation. [Runtime policy](../internal/app/policy.go)
applies at dispatch and again before a side effect; approving a command does not
put it in an OS sandbox. See [modes and permissions](../docs/guides/modes.md)
and [scoped project instructions](../docs/guides/project-context.md).

## What counts as evidence?

A provider continuation or [compacted summary](../docs/guides/context-compaction.md)
helps the model continue; neither proves that a tool ran. SQLite can record
intent before an external effect and its outcome afterward, but cannot commit
both atomically with that effect. If a command ran and its result was lost,
retrying it may do the work twice. Preserve uncertainty for explicit recovery.

Use [task records and recovery](./task-records.md) to inspect or reconcile an
attempt, [Stream JSON](./stream-json.md) to consume a live turn, and the
[provider reference](../docs/reference/providers.md) for wire compatibility.
