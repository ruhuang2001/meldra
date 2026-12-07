---
title: "Slash command verification"
description: "Run the command discovery and expansion suite against a local binary."
---

Run the [command scenarios](https://github.com/ruhuang2001/meldra/blob/main/scripts/commands-e2e.py) with a fresh evidence directory:

```sh
make build
python3 scripts/commands-e2e.py --binary dist/meldra --output /tmp/meldra-commands
```
