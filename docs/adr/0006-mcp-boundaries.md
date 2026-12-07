# MCP transport and evidence

Starting a stdio server already runs code, so Meldra checks the approved binding before reconnecting, not at the first tool call. A resource path returned by that server is data, not permission to open a local file. A human can take time to review an operation without holding the workspace lease: if the workspace is busy at redemption, the same valid approval can be retried. A changed operation invalidates the challenge; a successful transition back to running consumes it before dispatch.

[Serving Meldra](../integrations/mcp.md#serving-meldra) · [Lease contention, retry and invalidation test](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/internal/app/mcp_permission_review_test.go#L179) · [Unabridged record](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/docs/adr/0006-mcp-boundaries.md)
