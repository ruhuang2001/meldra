---
title: "Skills verification"
description: "Run the standalone skill discovery, loading and confinement checks."
---

```sh
python3 scripts/skills-e2e.py --output /tmp/meldra-skills
```

Use a new directory. The [standalone suite](https://github.com/ruhuang2001/meldra/blob/main/scripts/skills-e2e.py) checks which content reached the provider before and after `read_skill`. It does not measure whether a live model would select the right skill, or prove safety under arbitrary concurrent filesystem replacement.
