# Skill packages and discovery

Meldra adopts the Agent Skills package format, not another agent's precedence or permissions. Naming a skill asks the model to use its guidance; it does not authorize a script. Discovery gives the same name a predictable winner rather than letting filesystem order choose. Standalone packages reject symlinks; a skill from an enabled plugin may link to a shared file inside that plugin's root, but not outside it or into protected state.

[Skill sources and precedence](../integrations/skills.md#where-meldra-looks) · [Plugin containment test](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/internal/app/plugins_test.go#L276) · [Agent Skills specification](https://agentskills.io/specification) · [Unabridged record and loader comparison](https://github.com/ruhuang2001/meldra/blob/34bc9fd98fe68d0a7e0c9bd87f5e0ecaeadcff55/docs/adr/0010-skill-packages.md)
