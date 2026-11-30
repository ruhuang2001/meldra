# Lifecycle command hooks

Keep lifecycle hooks opt-in and local to the private `$MELDRA_HOME/hooks.json` configuration (`0600` regular file inside a `0700` non-symlink directory). Never discover or execute hook definitions from a workspace checkout, so opening an untrusted repository cannot run local scripts.

Expose one shared command-hook lifecycle aligned with Codex and Claude Code across TUI, line mode, and `stream-json`, while `mcp serve` shares only tool, approval, and durable `RunEnd` events without synthetic chat events. Capture hook stdout and stderr in bounded buffers instead of inheriting process descriptors so hook output cannot corrupt JSONL or MCP stdio transport. Strip provider API keys from hook environments by default and always pass `MELDRA_HOME` so observers can inspect the same task ledger.

Enforce Meldra's permission and evidence boundaries at execution owners rather than UI events. `PreToolUse` runs after `PlanTool` and before `StartTool`, transitioning denied calls directly from `planned` to `declined` with zero side effects and no `PostToolUseFailure`. `PermissionRequest` runs only when human approval is actually required. Hooks may deny but can never grant permissions, bypass Plan mode, or rewrite reviewed tool arguments; unsupported handlers, fields, decisions, and rewrites fail explicitly instead of silently bypassing checks.

Allocate the run before `UserPromptSubmit` on a fresh turn. On resume, hold the task and workspace leases and reserve a turn ID while the hook checks the prompt. Acceptance starts recovery and creates the run with that ID. A denial records a task-level event and leaves the previous run and its approval available for retry. Record the request and fill the initial task goal after admission. Record a rejected queued turn as cancelled in the control journal.

Check each live correction at the point where it would enter conversation history. Do not hold the queue lock while a hook runs: stop and newly submitted controls must remain available. Settle only the checked control ID. Session hooks report a run ID only if the run belongs to the session.

For a two-phase MCP approval, plan one call before either hook. Keep the call planned while waiting, release the lease, and bind the single-use challenge to the existing call and its pre-hook context. On redemption, revalidate the fingerprint and resume the same waiting call under a new lease. A hook denial settles the planned call without dispatch; an accepted operation still needs to pass normal workspace admission.

Consume the challenge after the waiting-to-running transition, before dispatch. Invalidation revokes the token immediately. To settle an abandoned review, lock its task and verify the planned call still belongs to its waiting run in the same transaction that records the terminal disposition. This lets a disconnect settle the review while another task owns the workspace. Execution and approval redemption require both leases.

Separate `Stop` (pre-finish validation bounded to one continuation per turn, always subordinate to explicit user cancellation) from `RunEnd` (an observer-only notification emitted only after `FinishRun` or `waiting_approval` persistence succeeds and the task lease closes). Reused idempotent tool replays do not re-trigger tool hooks, and `PostToolUseFailure` fires only for known failures of dispatched tools—never for denials, cancellations, or `unknown` outcomes.

[Lifecycle hooks](../integrations/hooks.md) · [Durable execution](./0007-durable-execution.md) · [Private configuration](./0009-private-configuration.md)
