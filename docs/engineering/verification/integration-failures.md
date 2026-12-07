---
title: "Cross-feature integration verification"
description: "Exercise commands, attachments, approvals, and JSON output together."
---

Run the [integration scenarios](https://github.com/ruhuang2001/meldra/blob/main/scripts/plan-integration-e2e.py) against a checkout with all four features. This manual run uses local services; it is not evidence of a published release.

```sh
CGO_ENABLED=0 go build -o /tmp/meldra-integrated .
python3 scripts/plan-integration-e2e.py --binary /tmp/meldra-integrated --output /tmp/meldra-integration-evidence
```
