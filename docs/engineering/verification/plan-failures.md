---
title: "Search, session, image and compaction verification"
description: "Choose the real-binary suite for the behavior under review."
---

For regex search and session titles, run the [CLI scenarios](https://github.com/ruhuang2001/meldra/blob/main/scripts/quality-of-life-e2e.py):

```sh
make build
python3 scripts/quality-of-life-e2e.py --binary dist/meldra --output /tmp/meldra-search
```

For failures spanning a session, use the [image replay](./image-failures.md) or [compaction recovery](./compaction-failures.md) suite.
