---
title: "Maintaining the documentation"
description: "Where documentation lives, how to preview and validate it, and how releases are published."
---

## Source layout

Write for the person doing the task. Use `docs/guides/` for workflows,
`docs/integrations/` for external tools, and `docs/reference/` for settings
and upgrades. Link to contributor procedures in `docs/engineering/` or design
records in the repository rather than explaining implementation details to users.

Use the same Markdown on GitHub and on the site. Give a visible page a
one-sentence description that tells readers when to open it. Use relative links
within `docs/`, full GitHub URLs for repository source, and `docs/assets/` for
images. When moving a page, point its old routes and aliases directly at its
successor in `docs/docs.json`; also update source links for GitHub readers.
Mintlify's [reserved MCP endpoints](https://www.mintlify.com/docs/ai/model-context-protocol#access-your-search-mcp-server)
are services, not guide pages. Link to the [MCP guide](../integrations/mcp.md).

## Release notes

For each stable release, add a short entry to the [site timeline](../changelog.mdx)
explaining what users can now do and what they need to do when upgrading. Draft
highlights ahead of time, but wait for the downloads before advertising them.
Ask a maintainer to review the highlights and upgrade instructions. Mark features
on `main` that haven't shipped as **Unreleased**; replace the notice with the
release version once verified. Leave the root `CHANGELOG.md` to Release Please;
don't transcribe its commit list into the site.

Merging the release PR is a separate release decision. If publishing fails,
inspect the release workflow before using its existing-tag repair dispatch.
Do not move the tag to include later fixes.

Preserve Release Please's generated PR header, version heading, and footer when
adding upgrade or security notes; it parses that structure after merge. Append
curated notes within the generated release section instead of replacing the
entire PR body.

## Certificate security release v0.4.0

**Available since v0.4.0.** All four published v0.4.0 binaries were downloaded,
checksum-verified, and inspected as Go 1.26.10 builds on October 22, 2026.
The release includes the Go crypto/x509 fix for
[GO-2026-6809 / CVE-2026-111943](https://pkg.go.dev/vuln/GO-2026-6809).
On October 22, 2026, all four published v0.3.0 archives were downloaded,
verified against `meldra_checksums.txt`, and inspected with `go version -m`.
Every binary reports Go 1.26.9, which predates the fix. Older releases have
not been individually inspected; do not assume they contain the fix.
This toolchain match does not establish exploitability in a particular setup.

The v0.4.0 release notes include the security fix and these upgrade actions:

- Build with stable Go 1.26.10+, or Go 1.27.3+ on the 1.27 branch.
- v0.3.0 and earlier lack `meldra update`; use the installer or a verified
  v0.4.0 release archive.
- Stop old processes and back up the complete private `MELDRA_HOME` before
  first opening the new ledger. Schema 1 migrates to schema 2; rollback needs
  the old binary and pre-upgrade backup, or a separate data directory.
- Restart existing processes to use the new binary.

The GoReleaser post-build hook checks each actual binary's stable toolchain,
target, and disabled CGO before upload. Adjacent build-info JSON reports are
retained as workflow artifacts even if a later build fails.

To repeat the old-release inspection, download all assets with
`gh release download v0.3.0 --dir /tmp/meldra-v030`, verify the archives against
`meldra_checksums.txt` with `sha256sum -c` (or `shasum -a 256 -c` on macOS),
extract each archive to its own directory, and run `go version -m` on each binary.
Run `python3 scripts/verify-release-binary.py --help` from the repository for
the JSON inspection gate; v0.3.0 must fail that gate.

The metadata gate does not execute foreign-platform binaries. Review native
startup and key-flow evidence for all four targets at the exact release revision,
then inspect all published archives and checksums before closing issue #51.
The fixed v0.4.0 release was verified at tag revision
24440ce6f57ec27f289cbc3f40a2e98676f0d451. The
[release workflow](https://github.com/ruhuang2001/meldra/actions/runs/39753954781)
retains full-check and binary metadata evidence; the
[four-platform native verification](https://github.com/ruhuang2001/meldra/actions/runs/39743671685)
covers that same source revision. Future releases still require explicit
publication authorization.

## Verified patch release v0.4.1

v0.4.1 was published on October 23, 2026 at immutable tag revision
`53c46682da032cf5e9a1d7fcd2e618a62abb7781`. All four platform archives and
`meldra_checksums.txt` were downloaded and SHA-256 verified. Each binary reports
Go 1.26.10, the matching target, disabled CGO, and the clean tagged source
revision. The downloaded macOS arm64 binary reports version `0.4.1`.

The [release workflow](https://github.com/ruhuang2001/meldra/actions/runs/39927918397)
passed full source validation and retained its reports and binary metadata.
The [four-platform native checks](https://github.com/ruhuang2001/meldra/actions/runs/39927960940)
also passed at the exact release tag. See the [release highlights](../changelog.mdx)
and [upgrade guide](../reference/upgrading.md).

## Verified patch release v0.4.2

v0.4.2 was published on October 23, 2026 at immutable tag revision
`9f9902d171010490696743d8686ba6526d8e12b4`. All four platform archives and
`meldra_checksums.txt` were downloaded on October 26, 2026; all four archive
SHA-256 checks passed. The
[release workflow](https://github.com/ruhuang2001/meldra/actions/runs/39936904798)
succeeded. See the [release highlights](../changelog.mdx) and
[upgrade guide](../reference/upgrading.md) for the self-update output changes.

## Verified minor release v0.5.0

v0.5.0 was published on November 2, 2026 at immutable tag revision
`9d626a9ebb3f726c0806dc7e7bd2223b1f331c47`. All four platform archives and
`meldra_checksums.txt` were downloaded and SHA-256 verified. Each binary passed
the stable Go toolchain, target, and disabled-CGO metadata gate. The downloaded
macOS arm64 binary reports version `0.5.0`.

The [release workflow](https://github.com/ruhuang2001/meldra/actions/runs/41417634518)
passed full source validation, including slow E2E scenarios. The
[four-platform native checks](https://github.com/ruhuang2001/meldra/actions/runs/41417741447)
also passed at the exact release tag. See the [release highlights](../changelog.mdx)
and [upgrade guide](../reference/upgrading.md).

## Local preview

Documentation tooling is separate from the Go build and test workflow. Install
Node.js 22 LTS or a newer supported LTS version, then run from the repository:

```sh
cd docs
npx mint@4.3.88 dev --no-open
```

Open `http://localhost:3000`. Changes reload as you edit. The CLI can download
preview dependencies on its first run; no Meldra API key is needed. Basic page
preview does not require connecting a Mintlify account.

## Validate changes

**Unreleased (contributor tooling):** Run the [Documentation workflow](https://github.com/ruhuang2001/meldra/blob/main/.github/workflows/docs.yml)
checks locally before publishing. From the repository root:

```sh
uv run --no-project --with PyYAML==6.0.3 --with markdown-it-py==4.0.0 python scripts/docs_gate.py site --base origin/main
(cd docs && npx --yes mint@4.3.88 validate && npx --yes mint@4.3.88 broken-links --check-anchors --check-redirects)
```

To verify the timeline, use the same `uv run` invocation with `timeline`
instead of `site --base origin/main`. It needs `gh` with read access and checks
every advertised entry. CI consults release metadata when the timeline changes;
manual dispatch checks it regardless. This confirms GitHub reports the files as
uploaded; it does not download them or verify their checksums. Preview
representative pages and the sidebar as a reader; neither a passing link check
nor a release tag proves the prose correct.

## Connect hosting

Publishing requires the repository owner's authorization in Mintlify and GitHub:

1. Create a Mintlify project and choose the existing GitHub repository
   `ruhuang2001/meldra`, rather than creating a separate starter repository.
2. Install the Mintlify GitHub App with access to this repository only.
3. Select the publishing branch, normally `main`, and set the documentation
   subdirectory to `docs` (the directory containing `docs.json`).
4. Review the first build in the Mintlify dashboard and use the site address
   assigned to the project. Configure a custom domain separately if desired.

Once connected, pushes to the configured branch deploy documentation changes.
This repository does not assume a site URL or configure a domain for you. Account
features and pricing depend on the Mintlify plan you select.

See Mintlify's [GitHub connection guide](https://www.mintlify.com/docs/deploy/github)
and [CLI reference](https://www.mintlify.com/docs/cli) for current platform details.
