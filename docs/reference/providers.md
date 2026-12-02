---
title: "Providers"
description: "Choose a model API and connect Meldra to OpenAI, a compatible remote provider, or a local model server."
---

Meldra uses `POST /v1/responses` by default. Existing configurations need no changes.

**Unreleased — Chat Completions:** If your endpoint serves `POST /v1/chat/completions`,
set `provider_api = "chat-completions"` in `config.toml`. To try it for one run,
set `MELDRA_PROVIDER_API=chat-completions` instead. `base_url` is the API root
(usually ending in `/v1`), **not** the full request URL. Meldra doesn't auto-detect
the protocol or switch APIs on error. `meldra config show` prints the selection.

Choose a model and endpoint that support function tools and their results;
a text-only chat endpoint is not enough. Anthropic Messages is not supported.

## Configure a local endpoint

Use a separate private home for the local model. Run `meldra config init`, then
edit that home's `config.toml`. The shared local template is
[`local-responses.toml`](https://github.com/ruhuang2001/meldra/blob/main/config/examples/local-responses.toml):

```toml wrap
model = "your-loaded-model"
base_url = "http://127.0.0.1:8080/v1"
allow_insecure_base_url = true
```

For a Chat Completions server, add `provider_api = "chat-completions"` to the
example above, or start with the [Chat Completions template](https://github.com/ruhuang2001/meldra/blob/main/config/examples/local-chat-completions.toml).

Set `OPENAI_API_KEY` in that home's private `credentials.env`. Meldra requires a
nonempty key; for an unauthenticated loopback server only, use an explicit dummy
value such as `local-only`. For an authenticated server use its actual key.
Never reuse a paid provider credential as the dummy value.

```sh wrap
MELDRA_HOME="$HOME/.meldra-local" meldra config init
# Edit ~/.meldra-local/config.toml and credentials.env first.
MELDRA_HOME="$HOME/.meldra-local" meldra config show
MELDRA_HOME="$HOME/.meldra-local" meldra --mode plan --prompt 'Read README.md and summarize it.'
```

HTTP is restricted to loopback and requires the explicit insecure flag. Remote
endpoints require HTTPS without URL credentials, query strings, or fragments.
The server and model must support the requested tool schemas. Model context and
image support are independent of endpoint reachability.

## OpenAI-compatible remote providers

OpenAI's Responses endpoint is the built-in default, so a normal OpenAI setup
does not need a `base_url`. For another remote provider, start from
[`openai-compatible.toml`](https://github.com/ruhuang2001/meldra/blob/main/config/examples/openai-compatible.toml):

```toml wrap
model = "your-provider-model"
base_url = "https://api.provider.example/v1"
```

Replace the example hostname and model with the provider's values. Its API key
goes in `credentials.env`; Meldra sends that key to the configured provider
host. Use a provider you trust. Remote endpoints must use HTTPS.

## Server examples and compatibility checks

| Server | Typical base URL | Required check |
| --- | --- | --- |
| LM Studio | `http://127.0.0.1:1234/v1` | Load a tool-capable model and enable the matching local API. |
| Ollama | `http://127.0.0.1:11434/v1` | Check the installed version's API and function-tool support. |
| vLLM | `http://127.0.0.1:8000/v1` | Confirm the API and model-specific tool parser/template. |
| llama.cpp | `http://127.0.0.1:8080/v1` | Match the API to the installed server and check the model's tool-call template. |

Ports are examples, not discovery rules or a guarantee about a particular model
or server version. None of the templates are loaded automatically.
Consult the server's own documentation and verify your installed build:
[LM Studio](https://lmstudio.ai/docs/developer/openai-compat/responses),
[Ollama](https://docs.ollama.com/api/openai-compatibility),
[vLLM](https://docs.vllm.ai/en/latest/serving/openai_compatible_server/), and
[llama.cpp](https://github.com/ggml-org/llama.cpp/tree/master/tools/server).

## Continuation and streaming

Custom Responses endpoints and all Chat Completions endpoints receive current-turn
history, including tool calls and results, without `previous_response_id`.
Only the default Responses endpoint continues by response ID. For the others,
follow-up turns reconstruct saved recent conversation, plan, summary, attachment
evidence and task context. Input is
bounded by `max_custom_turn_input_bytes`; older tool outputs may be replaced by
explicit omission markers, and an irreducible over-budget turn pauses for an
explicit continuation. This is not model-generated compaction.

`/compact [focus]` and automatic threshold compaction add a
separate model-generated summary of older conversation. They use the configured
model with no tools and a 1024-output-token limit. A valid summary is saved with
an immutable evidence artifact and recent messages; subsequent requests rebuild
context without the old `previous_response_id`. Provider failure, cancellation,
and invalid or truncated summaries leave the prior snapshot unchanged.

The threshold measures locally rebuilt UTF-8 text bytes. For local-history replay,
its denominator is the smaller of `max_custom_turn_input_bytes` and
`max_turn_context_bytes`; native Responses uses `max_turn_context_bytes`. Native
server history remains invisible locally, so the threshold is a floor on measured
context, not a claim about the model's full context window. Omission-marker
trimming still bounds custom-provider tool replay after compaction. See
[configuration](./configuration.md#context-compaction) for settings and
[context compaction](../guides/context-compaction.md) for preserved evidence.

Before the first compaction, local conversation reconstruction measures its
bounded recent-message window, not all server-retained turns. The default
threshold therefore does not guarantee automatic compaction when only the
native server-side chain grows. Use the idle command to compact deliberately.

Meldra requests streamed replies. If an endpoint explicitly rejects streaming
before sending any events, Meldra can request a nonstreaming reply instead.
Chat Completions also requests token counts; if only that option is rejected,
Meldra keeps streaming without it. It never resends an interrupted partial
stream. Complete JSON replies also work. Malformed replies and missing tool identities
fail closed. Responses replay can carry opaque protocol reasoning transiently,
but credentials and raw reasoning do not enter durable session or task records.
When you change protocols and resume a session, Meldra rebuilds context from local
conversation and task evidence. It does not transfer hidden reasoning or send a
Chat Completions ID to Responses.

Chat Completions uses `tool_calls` on an assistant message and one `tool` message
per result. Tool calls require stable completion and call IDs. Meldra waits for a
complete tool-call batch before dispatch; a length-truncated call does not run.
For vision-capable models, user images stay with their message. Images from a
tool appear in a user message labeled with the call ID after all tool results,
because a Chat Completions `tool` message can carry text but not images.
