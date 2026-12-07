---
title: "Context compaction verification"
description: "Reproduce compaction and recovery failures with an isolated session store."
---

The [compaction scenarios](https://github.com/ruhuang2001/meldra/blob/main/scripts/compaction-e2e.py) distinguish a failed snapshot write from a failed event write **after** a snapshot commits. In the second case the new snapshot is already durable; a missing event does not justify rolling it back.

```sh
make build
python3 scripts/compaction-e2e.py --binary dist/meldra --output /tmp/meldra-compaction
```

Use a new output directory. Compare its before/after snapshots, provider requests and ledger, not just the terminal notice.
