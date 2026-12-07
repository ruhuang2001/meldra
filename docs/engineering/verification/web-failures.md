---
title: "Web tools verification"
description: "Distinguish production network policy from fixture traffic."
---

Run the [web suite](./local-e2e-suites.md#web-tools). Its [scenarios](https://github.com/ruhuang2001/meldra/blob/main/scripts/web-e2e.py) distinguish direct dialing from a configured proxy tunnel. The positive traffic uses test DNS, dialing and TLS trust; the separate production-binary check exercises loopback denial. Neither proves reachability through a customer's proxy.
