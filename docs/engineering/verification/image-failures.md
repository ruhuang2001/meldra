---
title: "Image reference verification"
description: "Check frozen image bytes across tool replay, controls and resume."
---

Run the [image scenarios](https://github.com/ruhuang2001/meldra/blob/main/scripts/images-e2e.py) with a fresh evidence directory:

```sh
make build
python3 scripts/images-e2e.py --binary dist/meldra --output /tmp/meldra-images
```

The loopback provider checks the bytes sent, not whether a vision model understood them.
