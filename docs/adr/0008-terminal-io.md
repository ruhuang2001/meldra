# Terminal ownership and bounded output

End-of-file after a piped prompt means there are no more lines, not that the user hung up a terminal. Output has a different lifetime: a descendant can keep a pipe open after the child exits, so draining it must not wait for the display. Meldra bounds writes to supported descriptors without changing flags shared with the caller. For an arbitrary writer it accepts synchronous output instead of starting a worker it might never be able to stop.

[Terminal controls](../guides/controls.md) · [JSON stream](https://github.com/ruhuang2001/meldra/blob/main/engineering/stream-json.md) · [Inherited descriptor test](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/internal/app/command_presentation_test.go#L383) · [Unabridged record](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/docs/adr/0008-terminal-io.md)
