# Provider streaming and continuation

Some gateways accept a continuation ID without remembering the turn, so Meldra sends bounded history rather than trusting the acknowledgment. Trimming old tool output preserves the provider's replay fields; re-encoding the entire history for each replacement would make trimming quadratic. A rejected stream can be retried before output reaches the user, but not as if already displayed text had never happened. When streamed and final tool identities conflict at the same output slot, stopping is safer than executing a call twice or guessing which call was intended.

## Chat Completions (unreleased)

Without a pinned protocol, an explicit Responses endpoint rejection before any event can justify one Chat Completions attempt; a model error or partial output cannot. Keep the successful choice per API root and model, not per conversation. Chat request IDs are evidence, not continuation tokens: replay the local messages and tool results, keeping each image with the result that accounts for its bytes.

[Continuation and streaming](../reference/providers.md#continuation-and-streaming) · [Negotiation tests](https://github.com/ruhuang2001/meldra/blob/51dfce220f1b934939d3d9b770d54af971f3c419/internal/provider/automatic_test.go) · [Conflicting call identities: regression test](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/internal/provider/stream_merge_test.go#L93) · [Unabridged record](https://github.com/ruhuang2001/meldra/blob/51dfce220f1b934939d3d9b770d54af971f3c419/docs/adr/0003-provider-streams.md)
