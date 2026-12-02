---
title: "Web fetch and search"
description: "Configure approved public-page fetching and optional DeepSeek search."
---

Meldra exposes `web_fetch` in CLI, TUI and `mcp serve`. The
default `builtin` backend needs no service key. `web_search` is registered only
when the DeepSeek search backend and its separate credential are configured.
These are external reads, classified as `external_read` in task records. They
are available in Plan mode, require approval by default, and do not acquire
workspace write or command permissions. `workspace-edit` never auto-approves
them. Explicit `--auto-approve` also approves network disclosure and billing.

**Unreleased:** If a custom Responses endpoint includes a `web_search_call` alongside a local tool call, Meldra passes that provider-side record back to the same endpoint when continuing the turn. It does not invoke the local `web_search` tool or use the DeepSeek key to repeat the search.

## Configuration

Add these non-secret settings to the private `$MELDRA_HOME/config.toml`:

```toml wrap
web.fetch_backend = "builtin" # default; alternatively "deepseek"
web.search_backend = "deepseek" # omit to disable search
```

The equivalent `[web]` section with `fetch_backend` and `search_backend` is
supported at the end of the file. Unknown web settings and unsupported backends
are rejected. Configured DeepSeek tools fail at startup if their key is missing,
before making a model request. `config show` redacts both service keys.

Set `DEEPSEEK_API_KEY` in the process environment or private
`$MELDRA_HOME/credentials.env`; the environment takes precedence. It is separate
from `OPENAI_API_KEY`. Updating the OpenAI key preserves the existing DeepSeek
key. Web tools never borrow the inference provider key, base URL or cookies.

```dotenv wrap
OPENAI_API_KEY="your-inference-key"
DEEPSEEK_API_KEY="your-separate-deepseek-key"
```

Restart the session after changing configuration.

## Approval and network boundaries

Every approval identifies the tool, backend and exact arguments. Hosted fetch
sends the complete URL to DeepSeek; hosted search sends the query and options.
The approval explicitly identifies that third party and warns against private
document URLs, intranet names, credentials and sensitive queries. These calls
can incur service charges. Arguments, source metadata and returned content are
stored in private task history, which is not encrypted storage. Do not put
secrets in a URL or search query.

Builtin fetch accepts only absolute HTTP(S) URLs without userinfo or fragments.
It rejects local hostnames, loopback, private, link-local, unspecified, multicast
and reserved addresses, including mapped IPv6.

Without a proxy, DNS resolution happens after approval, every returned address
must pass the public-address check, and the connection dials a validated numeric
address directly, so no second hostname lookup can substitute a rebound private
address. In that mode the local check is the boundary.

**Unreleased:** Meldra selects `HTTP_PROXY` or `HTTPS_PROXY` from the target URL
scheme, including on each redirect, regardless of port. `ALL_PROXY` is the fallback
for either scheme; lowercase variable names also work. If no supported proxy is
set in the environment, macOS uses the enabled HTTP and HTTPS entries from
`scutil --proxy`. A scheme without a matching proxy uses direct access. With a proxy in effect,
requests tunnel through it with `CONNECT` and the proxy resolves the target
hostname, so fake-IP or transparent DNS that answers public hosts with
placeholder addresses no longer blocks web tools. `NO_PROXY` entries bypass the
tunnel and fall back to the direct path above.

A proxy is trusted to resolve and reach the target, so Meldra only uses one it
finds through your own system settings; `web.proxy = "127.0.0.1:7890"` overrides
detection when a machine needs an explicit value.

Redirects are followed manually, at most five times. Each target is revalidated
and each direct connection repeats DNS/address validation. Cookies, site credentials
and Authorization headers are never sent by builtin fetch. It supports HTML,
other `text/*`, `application/json` and `+json` responses. Missing or binary MIME
types are rejected. HTML scripts/styles/templates and comments are omitted;
fetched text is untrusted data and cannot change Meldra's policy or approvals.

The DeepSeek client connects only to the fixed HTTPS endpoint
`https://api.deepseek.com/v1/tools/`. It validates that connection, rejects
redirects, uses only its independent bearer key, and follows the detected proxy
when one is in effect. DeepSeek
performs target DNS resolution and fetching; Meldra cannot verify the remote
service's redirect or SSRF behavior. Literal private/local target URLs are
rejected locally, but hosted targets are not pre-resolved by Meldra.

## Results and durable evidence

Each response is read through a 1 MiB body limit, plus one byte to detect
truncation. Bounded content is retained as an artifact with its SHA-256 reference;
the model sees at most the standard 256 KiB tool excerpt. Truncation is recorded
in the tool result. An oversized hosted JSON response is retained only as a
bounded incomplete prefix and reported failed, never parsed as complete data.
HTML-to-text output is not a browser rendering and cannot run JavaScript.

Builtin metadata records the requested URL, final URL, target HTTP status and
content type. Non-2xx target responses are recorded as failed with bounded body
evidence. DeepSeek metadata separately records API URL and API HTTP status. The
official fetch response contains only `title` and Markdown `content`, so target
`final_url` and `status_code` are explicitly `null`, with an explanation. They
must not be inferred from API HTTP 200. Search preserves ranked structured
results including their source URLs.

Intent and approval are persisted before the request; outcome and artifacts
afterward. A lost or cancelled response after request dispatch is `unknown`,
requires explicit inspection/reconciliation, and is never automatically replayed
as a harmless local read. Artifact persistence failures stop execution. MCP uses
the same tool handlers, effect, approvals and task records; its approval tokens bind
to the exact arguments and cannot be reused for a changed target or query.

## Backend contract

The DeepSeek backends follow the documented contracts checked on October 29, 2026:

- [Search and Fetch guide](https://api-docs.deepseek.com/guides/search/)
- [Fetch API](https://api-docs.deepseek.com/api/fetch/): `POST /v1/tools/fetch` with `url`.
- [Search API](https://api-docs.deepseek.com/api/search/): `POST /v1/tools/search` with `query`, `count`, and `need_content`. Queries contain 1–128 Unicode characters; count is 1–50, default 10.
