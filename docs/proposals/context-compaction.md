# Model-generated context compaction

**Historical — implemented in v0.5.0 ([#65](https://github.com/ruhuang2001/meldra/issues/65)).**
The design introduced `/compact` and automatic compaction of older conversation
messages while retaining original requests and tool evidence. Its byte-only
trigger was the original scope, not a prohibition on later token-window triggers.

Read the [original draft](https://github.com/ruhuang2001/meldra/blob/f75f1cf8341b118d26aa9f07228a35916f3b033b/docs/proposals/context-compaction.md)
or the [full design at implementation](https://github.com/ruhuang2001/meldra/blob/fb9cc0cb0a7ff5c11fd36af7a5dd2ac9b1b12bd2/docs/proposals/context-compaction.md)
for the decisions and acceptance criteria. For current behavior, see the
[compaction guide](../guides/context-compaction.md), [configuration reference](../reference/configuration.md#context-compaction),
and [task recovery reference](https://github.com/ruhuang2001/meldra/blob/main/engineering/task-records.md#context-compaction).
