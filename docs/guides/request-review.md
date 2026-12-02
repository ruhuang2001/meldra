---
title: "Review a request"
description: "Find repeated failures in local records, attach evidence to one step, and test a change against an accepted outcome."
---

**Unreleased.** `meldra observe` reads the local task ledger. It does not open a session, call a model, run a command, approve an operation, or send anything to a service. It needs no API key. Feedback is for the maintainer reviewing Meldra; it does not become instructions for the next conversation.

## Start with a request, not a session

```sh
meldra observe summary --workspace /path/to/project
meldra observe show RUN
```

The summary groups requests by recorded Meldra version. Copy a run ID from it to see the original request, numbered steps, and final response. Two identical prompts in the same session still have different IDs. A queued follow-up gets its own report when it runs; steering belongs to the request it changed.

Start with a pair such as `#10 → #17`. Look at the arguments, error, and intervening steps. The first read might have established that a file was missing; the second might be useful after a write. Identical failures are a lead, not a waste metric. A tool proposal, dispatch to a handler, approval, and successful side effect are different facts. For example, a suspended approval can show two proposed edits, one dispatch, and no file changed.

## Compare tool outcomes by version

```sh
meldra observe summary --workspace /path/to/project --html > report.html
```

Open the standalone file offline. Each version shows the tool's successes, failures, unknowns, declines and cancellations; expand **Requests** to inspect individual runs. Success rate is successes divided by successes plus failures, pooled by call rather than averaged across requests. No known success or failure means `N/A` (`null` in JSON), not 0%. A pending or interrupted dispatch stays unknown until there is a recorded outcome. Proposals and reused results are not new dispatches. Use `--fixture SHA256` to compare similar workloads; a higher tool success rate alone does not prove better task outcomes.

By default, HTML, summary JSON, `compare` and `export` keep built-in tool names but pool private names into `mcp_tool` and `other_tool`. Add `--local-tool-names` to `summary --html` or `summary --json` only when you need to distinguish individual private tools locally. Do not share that output unreviewed. `show RUN --json` also retains local detail. Nothing is uploaded.

## Record what you actually checked

Use the step numbers from **your** report. The evidence text stays local; avoid secrets in feedback and shell history.

```sh
meldra observe feedback RUN 10 useful 'Established that the requested file was missing.'
meldra observe feedback RUN 17 avoidable 'Same read failed again; no intervening operation changed the file.'
meldra observe feedback RUN 27 first-pass 'Opened result.txt and compared its bytes to the expected OK.'
```

| Question | How to read the report |
| --- | --- |
| Did it solve the request? | `first-pass` means accepted without rework, `rework` means accepted after correction, and `failed` means the expected behavior did not hold. Without an explicit verdict it is `unverified`, even when the run succeeded. |
| When was the result usable? | Anchor acceptance to the `tool.finished`, `process.updated`, or `assistant.completed` step that produced the usable result. Its timestamp, not the time you entered feedback, determines time to acceptance. Other anchors can record a verdict without inventing a time. |
| Where did time go? | The report separates model calls, tool handlers excluding measured approval waits, and waiting at Meldra's approval prompt. They need not sum to elapsed wall time. An unknown split (older records, pending approval, external MCP interaction) is not zero. |
| Which work was avoidable? | Mark a specific step `useful`, `avoidable`, or `correction`. An applied steer is evidence of user input; it is not automatically an agent mistake. |

To revise a judgment, add feedback. The latest outcome for the request and the latest step label for each step count; the previous entries remain visible. `unverified` retracts an outcome. The summary prints the number of verified requests and the sample size for time to acceptance. Compare similar requests rather than treating a change in the mix of tasks as a speedup.

## Turn a failure into a regression case

1. Prepare a disposable starting workspace and record the SHA-256 of its fixture or manifest. Include relevant configuration, tools, and other starting state in the manifest. Use `MELDRA_HOME` **outside** the workspace. The digest is your declaration, not proof that Meldra hashed or reset the workspace.
2. From an interesting source step, supply a **minimal redacted input** and an **independently checkable expectation**. The case does not copy the original conversation or files. The returned filename contains the case ID: the 64 hex characters between `case-` and `.json`.

   ```sh
   meldra observe case SOURCE_RUN STEP --input 'Create result.txt containing OK.' \
     --expect 'result.txt contains exactly the two bytes OK.' --fixture "$FIXTURE_SHA256"
   ```

3. Run the baseline and candidate **separately**, each with the case input in a fresh session, after restoring and checking the same fixture. Use distinct build version labels, the same provider/model, and the same budgets and permissions. Set `MELDRA_EVAL_FIXTURE_SHA256="$FIXTURE_SHA256"` for each invocation. Both builds need to record these controls; a historical request missing them can inspire a case but cannot serve as its measured baseline.
4. Check the expectation for each attempt before resetting the fixture. Attach the appropriate outcome with `--case CASE_ID` and state what you checked. To compare avoidable work, also label a step on each dispatched call `useful` or `avoidable` on both sides.

   ```sh
   meldra observe feedback BASE_RUN BASE_STEP first-pass 'Read result.txt: exact bytes OK.' --case CASE_ID
   meldra observe feedback CANDIDATE_RUN CANDIDATE_STEP failed 'result.txt is absent.' --case CASE_ID
   meldra observe compare CASE_ID BASE_RUN CANDIDATE_RUN
   ```

`compare` reads the two existing reports. It rejects mismatched controls, including differences in the `SessionStart` and `UserPromptSubmit` context sent in model instructions. Meldra records a digest of that context, including when it is empty. Older runs without the digest are still readable but cannot be used for comparison. Extra tool rounds with unchanged hook context do not disqualify a candidate.

A failed, unverified, or newly rework-dependent candidate gets no speed or efficiency delta; incomplete call review gets no avoidable-step delta. Repeat on other cases, including ones the baseline already gets right, before adopting a change. The CLI never updates Meldra for you.

## Keep reports local

`show --json` (after the run ID) includes sensitive local detail. Use `meldra observe export RUN` for a file stripped of prompts, answers, raw arguments, tool output, provider endpoints, and feedback text. It writes `MELDRA_HOME/observations/report-RUN.json`; repeating the export refreshes the same file. IDs, hashes, timestamps, counts, and labels remain and can be identifying. Review it before sharing. Only the explicit `case` command stores your supplied example and expectation.
