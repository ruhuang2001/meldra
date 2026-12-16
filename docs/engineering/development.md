---
title: "Development"
---

Requires Go 1.26.12. Local CI uses [uv](https://docs.astral.sh/uv/getting-started/installation/)
and the `python3` on your `PATH` (3.10 or
newer); no specific minor version is required. Only the optional live browser
checks need Python 3.11+ to read TOML credentials configuration. Building the
binary itself requires only Go.

```bash
make check           # formatting, vet, modules, race tests, E2E suites, and build
make install-hooks   # enable .githooks for pre-commit and pre-push checks
make check-staged    # quick checks of staged whitespace and Go formatting
make check-local-ci  # full make check in a temporary copy of the index
```

Add regressions that verify observable behavior, including failure paths and
persisted state. Each E2E suite must report at least one scenario and every
scenario must pass. To retain repeatable JSONL test logs, run
`go test -race -json -count=3 -timeout=5m ./...`; real-model quality evaluations
are outside the deterministic suite.

### Report-only RSI nightly

**Unreleased:** Run `python3 -B scripts/rsi-nightly.py` for an offline report. It builds an archive
of the **local `main` commit**, not working files or the remote branch. Warm the
Go toolchain and module cache with `GOTOOLCHAIN=go1.26.12 go build -o /dev/null .`
first. No provider key, customer log, auto-approval, Git write to the checkout,
or release is involved. Scratch sessions and synthetic project copies are removed.
The private report is `.artifacts/rsi/YYYY-MM-DD-offline/report.json`.

On macOS, `python3 -B scripts/install-rsi-nightly.py` installs a **local 03:00**
LaunchAgent for the logged-in user. It runs a private snapshot of these scripts,
not whatever script is on the checked-out branch. The default job is offline.
`launchctl print "gui/$(id -u)/io.meldra.rsi-nightly"` shows its state. To stop it,
run `launchctl bootout "gui/$(id -u)/io.meldra.rsi-nightly"` and remove
`~/Library/LaunchAgents/io.meldra.rsi-nightly.plist` to keep it off after login.
Reinstall to pick up harness changes. On Linux, use the same batch command with
an external timer and absolute paths. A lock prevents overlap. A duplicate trigger
in the same output root/date/mode skips even an interrupted batch: inspect the
existing report rather than silently paying to replay it.

The batch resets each fixture and runs the same baseline twice (A/A) to measure
noise. It checks creating a file, skipping an existing file, preserving CRLF during
an edit, counting search matches and inspecting mixed staged/unstaged changes;
an existing **empty** file is a separate holdout. A nightly negative control must
reject a cheaper false success and a positive control must recognize a real fix.
For an A/A/B comparison, supply `--candidate FILE` or place `candidate.json` in
the report root. Its only fields are `base_commit` (full local main SHA) and
`instruction` (one reviewed line to append to the common agent instructions).
Only a temporary build changes. A stale candidate stops the batch.

For an explicitly budgeted live experiment, set `OPENAI_MODEL`, `OPENAI_BASE_URL`
(HTTPS Responses provider) and `OPENAI_API_KEY` in the maintainer environment, then
run `python3 -B scripts/rsi-nightly.py --live --max-requests 150` (optionally with
`--candidate FILE --target-tool git_review`). Only the synthetic tasks are sent.
The local relay reserves each upstream request before sending it; retries cannot
exceed the allowance. Each request is limited to 128 KiB of JSON input and 1,024
output tokens. This is not a currency limit: set a provider-side spend cap if needed.
The default wall-clock limit is one hour. Provider errors, approval waits, budget
exhaustion or mismatched comparison controls leave the batch `incomplete`.

To opt the **timer** into paid requests, install it with `--live-profile FILE
--max-requests N` instead. Place the owner-only (`0600`) JSON file outside the
checkout, with string fields `base_url`, `model`, and `api_key`. Only its path
and the cap go in the LaunchAgent; the secret is not written to reports or passed
to the agent. No such profile is read by the offline job. The installer accepts
the same optional `--target-tool` as a one-off run.

Read **`decision`**, not the exit code. Exit 0 means the batch completed or had
already completed. Offline results never recommend adoption, and live A/A alone
only calibrates. A live candidate must pass independent file/reply checks in all
three rounds including holdout; a new failure or rework rules it out. For `accept`,
it must consistently fix a reproducible failure or beat the largest paired A/A
difference on a majority of the preselected cases. By default, at least three
of five cases must save a median of at least one tool dispatch and 5%.
`--target-tool` instead requires a median gain of at least **5 percentage points**
in success rate on its designated cases: `git_review` on mixed Git changes,
`search_files` on search, `read_file` on existing files, or `edit_file` on creation
and replacement. Every arm must actually use that tool on those cases. In either
mode, increased dispatches beyond A/A noise on any previously correct case block
acceptance. Unknown, declined and cancelled calls do not count as successes.
This small suite produces a recommendation, not a statistical proof.
The report-only nightly never commits or publishes a candidate.

### Rolling RSI campaign (maintainers only)

**Unreleased:** `scripts/rsi-campaign.py` runs through the local day or until the
current commit passes. It is separate from both the installed nightly and the
Meldra CLI. Try the controller **without publishing or buying model calls**:

```bash
python3 -B scripts/rsi-campaign-e2e.py --output .artifacts/rsi-proof-1
```

Use a new output directory. This builds real Meldra binaries from local `main`,
pushes only to temporary bare Git repositories and substitutes a PR service,
a TLS Responses provider and a local clock. It checks a first-try fix, four
unsuccessful commits before a fifth fixes the failure, and a process restart
after midnight in the middle of a candidate assessment.

For a **live** campaign, use one stable, private state directory on one host,
a trusted target repository, a warmed Go cache, and an authenticated `gh` and
HTTPS Git credential helper. Configure the bot's Git author identity. Grant
only access to push the experimental branch, open PRs and publish commit
statuses; protect `main` and require human review at the forge. This command
opts in to billable requests **and** publishing experimental instructions:

```bash
python3 -B scripts/rsi-campaign.py --start --repository OWNER/REPO \
  --state "$HOME/.local/state/meldra-rsi/campaign" \
  --provider-file "$HOME/.config/meldra-rsi/provider.json" --max-requests 500
```

On each subsequent daily trigger, run the **same command without `--start`**.
Do not date the state directory. No timer is installed by this command. The
daily request cap includes generation, calibration and every candidate run;
the provider file and per-request limits are the same as the nightly's.

The controller pins the remote `main` SHA and checks for reproducible failures
on the synthetic suite. A clean baseline opens no PR. Otherwise each proposal
replaces one experimental instruction in `internal/app/agent.go`, is committed
on top of its predecessor, and is pushed **before it is scored**. The branch
`rsi/YYYY-MM-DD` is named for the campaign's start, not the last trigger. Its
one draft PR retains unsuccessful attempts. Each SHA starts with fresh checks;
three measurement rounds per case do **not** limit the number of repairs.

`meldra/rsi` succeeds only when that SHA fixes the original failures across the
paired runs and passes the other regressions, holdout and gate. An efficiency
win alone cannot close an unresolved failure. `campaign.json` records the
phase, remaining cases, request count and verified SHA; `<SHA>.json` retains
the paired evidence. At local midnight, model work stops. The next trigger
resumes from the first unfinished pair; an interrupted pair can be repeated,
but completed pairs and published commits are not duplicated. A changed
harness, model or build cannot borrow the old evidence. Provider/budget or
inconclusive results are pauses (exit 2), not success. Closing or merging the
PR stops the campaign. A moved branch is never overwritten. The controller
does not merge, release, touch the user's checkout or upload customer logs.
The RSI status is not release CI: take the PR out of draft and review its CI
before deciding whether to merge.

### SWE-Gym: 20 discovery issues per batch

**Unreleased:** Maintainers can add a numbered [SWE-Gym](https://huggingface.co/datasets/SWE-Gym/SWE-Gym)
`train` batch to the rolling campaign. A batch contains **20 distinct issues**, not 20 model requests.
The controller takes the same issues, base checkouts, model and Docker image IDs for every Meldra commit.
The default nightly and ordinary Meldra sessions do not download datasets or run this benchmark.

On a dedicated Docker host with linux/amd64 support, create a separate Python environment and preview the manifest:

```bash
VENV="$HOME/.local/share/meldra-rsi/gym-env"
uv venv --python 3.12 "$VENV"
uv pip install --python "$VENV/bin/python" 'pyarrow==26.0.1' \
  'swebench @ git+https://github.com/SWE-Gym/SWE-Bench-Fork@242429c188fcfd06aad13fce9a54d450470bf0ac'
"$VENV/bin/python" -B scripts/rsi_swe_gym.py --batch 1
```

Preview fetches two revision- and checksum-pinned catalogs; it needs no model, GitHub credentials or Docker images.
It checks all instance IDs for overlap, excludes [37 known missing images](https://github.com/SWE-Gym/SWE-Gym/issues/23#issuecomment-4248738622),
orders issues by an ID hash within each repository, then interleaves repositories before slicing full batches.
The pinned 2,438 issues yield **120 non-overlapping batches**, with one leftover issue not dispatched. A missing image at runtime stops the run; it never substitutes another issue to fill the denominator.

Prepare storage before pulling: batch 1 spans 11 repositories and its image manifests total about **48 GB compressed** before shared layers. Allow additional space for unpacked layers and writable test containers.
With the live-campaign prerequisites above, start with a **billable baseline only** (no remote writes):

```bash
"$VENV/bin/python" -B scripts/rsi_swe_gym.py --batch 1 --pull
"$VENV/bin/python" -B scripts/rsi-campaign.py --start --baseline-only \
  --repository OWNER/REPO --state "$HOME/.local/state/meldra-rsi/gym-1" \
  --provider-file "$HOME/.config/meldra-rsi/provider.json" --max-requests 500 --swe-gym-batch 1
```

`--max-requests` is a daily cap, not an estimate of what 20 issues will cost. Each SHA gets two independent generations per issue (40 attempts) plus the existing synthetic checks. The run may span days. Resume with the same flags and state directory, omitting `--start`. Remove `--baseline-only` only when you want the controller to propose candidates and publish them to its one draft PR. For a **new** batch use `--swe-gym-batch 2` and a new state directory once the previous campaign is closed. Both commands also support an alternate dataset cache (`--cache DIR` for preparation, `--swe-gym-cache DIR` for the campaign).

Generation sees the public issue and its base checkout, not reference fixes, hints, grader test patches or acceptance issues. A worker has no external network, host bind mounts, Docker socket or real provider key. Only Responses requests can cross its stdio relay to the budgeted provider. Grading applies the prediction in a fresh instance container, rebuilding the local package offline for native or packaging changes. A failed rebuild or a prediction conflicting with the independent test patch scores `invalid_patch` rather than scoring prebuilt code or wedging the batch. It then applies the independent test patch, runs the pinned fork's test command against the checkout and checks the expected failing and already-passing tests. Candidate patches that break test collection, exit non-zero without full parsed results, or exceed the per-run test timeout score `unresolved` rather than wedging `pending_grade`, whereas container setup failures, missing test commands, daily deadline cutoffs, or an exit-0 run with unparsed tests pause grading. This is a discovery score using the prebuilt test environment, **not** a hosted SWE-bench score.

Read `<Meldra-SHA>-gym.json` in the private state directory. `resolved_twice` counts issues solved on both attempts; `vs_pinned_base` distinguishes fixes from new regressions. An incomplete agent run, missing test results or a grader error is not a solved issue. A saved prediction can be graded after a restart without paying for another generation. Disagreeing repeats are inconclusive. All 20 must pass twice and the synthetic gates must pass before the campaign reports convergence.

**Unreleased:** During generation, `attempt_trace` points to a fresh private JSONL file for that attempt. It records elapsed milliseconds, worker phases, loopback model request boundaries and observed tool starts and finishes, without prompts, tool arguments or output. The file survives the worker's 600-second timeout. A start without a finish is an observation, not a verdict about what caused the timeout.

**Independent acceptance:** all 500 `test` issues from [SWE-bench Verified](https://huggingface.co/datasets/SWE-bench/SWE-bench_Verified) are reserved. RSI reads only their IDs for the overlap check; it does not serve the cases to the agent, use them in proposals, run them on each commit or report an acceptance score. The discovery report says `acceptance: not_run`, even at 20/20. After freezing a candidate, use a separate [Verified evaluation](./swe-bench.md) in an isolated environment; do not feed its per-issue outcomes back into this campaign.

### Store capacity tests

The store capacity tests use Python 3's `sqlite3` module to prepare files at
the production 256 MiB limit. The Go store performs recovery and migration
under the race detector. To measure the cost on a CI runner, run:

```bash
go test -race -count=1 -v ./internal/store -run 'Test(OpenRecoversWALLargerThanDatabaseLimit|IndexMigrationAtCapacityPreservesReopenability)$'
```

On one macOS arm64 run, the interrupted writer left a 268,957,752-byte WAL
(1.67 s test time); the index migration used a 267,329,536-byte database
(3.10 s). Both timings include fixture preparation.

### Source comments

**Unreleased:** Run `make comment-lint` to check first-party Go, Python, shell
scripts and hooks, Make, Go modules, YAML workflows, TOML, JavaScript, HTML,
CSS and Git ignore rules. The scanner includes tracked and non-ignored
untracked sources. Markdown, Python docstrings and literal fixture data lie
outside the count. Interpreter lines, Go build constraints and module
dependency markers have toolchain meaning and are retained.

The first run creates a virtual environment with pinned parsers under
`.artifacts/comment-lint-venv` using Python 3.10 or newer. Use
`make -s comment-inventory` for JSON with original line numbers and
standalone line counts. Each legacy allowance in
`scripts/source-comments-baseline.json` identifies one occurrence by file and
exact comment text. Remove its entry when you delete the comment. The initial
cleanup reached an empty baseline. PR checks compare it with the base commit
and reject new allowances. Use `make comment-lint COMMENT_BASE=origin/main`
to run that comparison locally.

The original classifications and
decision records are in the [comment audit](https://github.com/ruhuang2001/meldra/blob/main/engineering/history/comment-audit.md).
`make comment-lint-e2e` verifies the rule with disposable repositories and
writes `.artifacts/checks/comment-lint.json`. Both local check targets and CI
run this gate.

### Local Git hooks

The Git hooks run quick staged checks before each commit and full local checks
before pushing. The push check uses the exact committed revisions being pushed;
the manual `make check-local-ci` command uses staged contents, so stage new or
modified files first. Temporary checks exclude untracked projects and do not
rewrite working files. Full local checks time out after 15 minutes and stop
their process group; set `MELDRA_LOCAL_CI_TIMEOUT` to a positive number of
seconds to adjust this limit.

**Unreleased:** snapshot checks retain logs and reports in a
unique `.artifacts/checks/local-ci-*` directory outside the disposable sources,
including on failure or timeout. Set the `CHECK_DIR` environment variable to
choose the parent evidence directory. Verification rejects Python `-O` and
`PYTHONOPTIMIZE`, which would otherwise disable E2E assertions. Script regression
checks run in `make check`, `make check-fast`, and remote CI.

Additional manual E2E suites:

```bash
python3 scripts/skills-e2e.py --output dist/skills-e2e-new-run
python3 scripts/update-e2e.py --output .artifacts/checks/update-e2e-run
CGO_ENABLED=0 go build -o /tmp/meldra-integrated .
python3 scripts/plan-integration-e2e.py --binary /tmp/meldra-integrated --output /tmp/meldra-integration-evidence
```

`skills-e2e` and `update-e2e` cover their own features. The plan integration
suite is an all-features acceptance run over a combined checkout, so it is
deliberately outside `make check`; run it before a minor release and against the
exact revision you intend to tag. Its expectations are in the
[plan integration failure matrix](./verification/integration-failures.md).

Choose a new output directory for each run.

**Unreleased:** optional [real browser checks](./verification/local-e2e-suites.md#browser-checks)
exercise inline screenshot transport and live-model page repair using installed
Chrome DevTools MCP. The repair driver uses a disposable broken app and independent
before/after form, layout, error-recovery, and task-evidence checks. Browser
installation and paid model inference are not part of `make check`; run these
explicitly and retain unsuccessful attempts when reporting reliability.

**Unreleased (CI configuration):** Remote CI splits race tests across three Ubuntu
jobs. Two partition `internal/app` with complementary `-run` / `-skip` filters:
command, hook, process, output and verification tests on one shard, everything
else (including new tests, examples and fuzz seeds) on the other. The first also
runs verification-script regressions. The third runs uncached race tests for all
other packages, checks source comments, builds with CGO disabled and runs the
[offline CLI scenarios](./verification/local-e2e-suites.md#workspace-and-task-recovery)
against that binary. It also runs the pinned vulnerability scan. CI keeps logs
and the scenario report for seven days. Formatting, dependency tidiness,
standalone vet and the full E2E suites run locally and during release checks;
`go test` also runs its default vet checks remotely.

Only the latest run for each PR continues; every eligible `main` push has its
own concurrency group, including pending runs. Draft PRs wait until ready for
review. Documentation-only changes are excluded with `paths-ignore`; scripts
and other non-documentation changes now trigger CI too.

There are currently no enforced required status checks. **Do not require this
path-filtered workflow's jobs directly:** GitHub leaves skipped required checks
pending. Before enabling required checks, add an unfiltered dispatcher with a
stable final gate that accepts documentation-only skips and rejects failures
or cancellations from required jobs. Do not add an independently passing docs
workflow with the same check name; mixed changes could bypass validation.

Go uses setup-go's built-in module/compiler cache. On an exact dependency-key
miss, CI restores a previous cache for the same OS image, architecture, and Go
version; Go validates individual entries and setup-go saves the new exact key.
The build/scan shard is the sole writer; the app shards restore without saving,
so a faster app job cannot freeze a cache missing production build outputs.
Keys include both module files and the workflow, allowing build-flag changes to
refresh the immutable cache. No source-per-commit cache, fixture homes, or
evidence is cached. Race instrumentation remains enabled; `GORACE` removes only
the runtime's default one-second exit sleep, also used by the E2E harness.
PR packaging
uses the prebuilt pinned GoReleaser action and retains its full `make check`
before hook. Upstream publishes no govulncheck release binaries, so its pinned
`go run` build continues to reuse the compiler cache.

To reproduce Actions timing analysis (requires authenticated `gh`):

```bash
python3 scripts/actions-timings.py --limit 50 --output .artifacts/actions-timings
# Regenerate the report without GitHub requests:
python3 scripts/actions-timings.py --runs .artifacts/actions-timings/runs.json \
  --jobs .artifacts/actions-timings/jobs.json --output .artifacts/actions-timings-repeat
```

Reports retain raw API responses, per-step classification, CSV, and workflow/job
medians. Queue estimates include dependency waiting; execution includes builds
and scans. Cleanup and artifact overhead are separate. Compare like-for-like
cache states and source revisions, not only historical averages.

The four native platform checks run manually through **Actions → Platform
smoke → Run workflow** before a release or when investigating platform behavior.
Select one platform for a focused check (the default is `linux-amd64`), or choose
`all` to verify all four release platforms.

### PR test binaries & releases

PR checks do not build downloadable artifacts by default. To request one from a
PR, an owner or collaborator comments `/meldra package`. GitHub Actions
acknowledges the request, builds the PR's merge result, and replies with a link
to a seven-day artifact containing the Darwin/Linux `amd64` and `arm64`
archives and checksums. The **Build PR test artifacts** workflow is also
available under **Actions** as a manual fallback.

Meldra follows Semantic Versioning. Release Please prepares a release PR
against `main`; review its version, manifest, and [CHANGELOG](https://github.com/ruhuang2001/meldra/blob/main/CHANGELOG.md)
before merging.

## License

[MIT](https://github.com/ruhuang2001/meldra/blob/main/LICENSE)

## Faster local feedback

`make check-fast` provides local feedback. It currently
runs ordinary Go tests and selected non-MCP E2E suites, including PTY exit checks.
The [driver](https://github.com/ruhuang2001/meldra/blob/main/scripts/mcp-check.py) and
its report's `suite_order` identify the selected suites. It skips race, MCP,
web, provider compatibility and quality-of-life suites. Run the full `make check`
before submitting changes.

Full checks run up to three independent E2E suites concurrently with separate
HOME, XDG and temporary directories. Use `make check E2E_WORKERS=1`
on constrained machines. Reports, timings, logs, and checksums are retained in
`.artifacts/checks`.

Expensive suites, starting with MCP OAuth, MCP and compaction, are
submitted first; `report.json` records `suite_order` alongside suite timings.
On a 12-core development machine, try `make check E2E_WORKERS=6`; the default
remains three for smaller machines. Shared capability fixtures preserve the
harness's `GORACE` and update-check controls, avoiding the race runtime's
per-process exit sleep while retaining race instrumentation.

`make check` skips deliberately slow E2E scenarios (currently
`serve-approval-budget`, which waits 121s past the old fixed call deadline).
`make check E2E_SLOW=1` and `make release-check` include them.

## Verify updater changes

From the source checkout, run the updater E2E suite with a new output directory:

```bash
python3 scripts/update-e2e.py --output .artifacts/checks/update-e2e-run
```

It builds two version-labeled copies of the current source and uses loopback
release and model fixtures. It checks progress before delayed responses in pipe
and PTY modes, replacement and failure behavior, and saved-session continuity.
The output retains `report.json`, transcripts, binary and source hashes, and a
`replay.sh` command. It does not download published releases or certify
cross-version storage compatibility.
