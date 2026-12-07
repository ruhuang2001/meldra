# Configuration, credentials and network input

Meldra resolves its private home at startup so changing workspaces cannot redirect a credential read. Private file permissions alone do not keep a key out of shell history, a parser error that quotes its input, or a saved provider URL. The same distinction matters for network input: checking a hostname is not enough if the direct connection resolves it a second time, and extracting a binary is not enough if the rest of the compressed archive is corrupt.

[Configuration](../reference/configuration.md) · [Web tools](../integrations/web-tools.md) · [Upgrading](../reference/upgrading.md) · [Malformed credential test](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/internal/app/config_test.go#L196) · [Unabridged record](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/docs/adr/0009-private-configuration.md)
