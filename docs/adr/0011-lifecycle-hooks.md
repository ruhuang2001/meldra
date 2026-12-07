# Lifecycle command hooks

Hooks run local commands, so opening a checkout must not be enough to install one. A hook may veto an operation, not grant permission or rewrite what the user reviewed. On resume, checking the prompt before starting a new Run keeps rejected text out of history and leaves the previous approval available for retry. `Stop` may ask for one more step before completion; `RunEnd` only observes, after the disposition is durable and the lease is released, so it can read the outcome but cannot change it.

[Hook guarantees](../integrations/hooks.md#runtime-guarantees) · [Committed-outcome observer test](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/internal/app/hooks_test.go#L700) · [Durable execution](./0007-durable-execution.md) · [Private configuration](./0009-private-configuration.md) · [Unabridged record](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/docs/adr/0011-lifecycle-hooks.md)
