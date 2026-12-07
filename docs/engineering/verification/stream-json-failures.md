---
title: "Stream JSON verification"
description: "Check JSONL framing and recovery of an exactly approved operation."
---

For framing and event order, run the [stream JSON suite](./local-e2e-suites.md#stream-json). For approval across process boundaries, run the [resume scenarios](https://github.com/ruhuang2001/meldra/blob/main/scripts/stream-review-e2e.py) with a fresh evidence directory:

```sh
make build
python3 scripts/stream-review-e2e.py --binary dist/meldra --output /tmp/meldra-stream-review
```
