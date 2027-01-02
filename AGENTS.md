# Agents

This module is the Polypus inference gateway. Humans read [README.md](README.md).

**Load before you operate the gateway:**

1. [.agents/skills/polypus-operator/SKILL.md](.agents/skills/polypus-operator/SKILL.md)
2. [.agents/skills/polypus-operator/openai-compat.md](.agents/skills/polypus-operator/openai-compat.md) (public OpenAI contract and upstream adapters)
3. [.agents/skills/polypus-backend-inventory/SKILL.md](.agents/skills/polypus-backend-inventory/SKILL.md) (when adding backends, inventory, or Allow model)
4. [.agents/skills/polypus-batch/SKILL.md](.agents/skills/polypus-batch/SKILL.md) (batch lifecycle, Bifrost batch APIs, live retrieve)
5. [.agents/skills/release-polypus/SKILL.md](.agents/skills/release-polypus/SKILL.md) (when tagging / releasing)

**Load when someone sets up their own Polypus:** [.agents/skills/polypus-setup/SKILL.md](.agents/skills/polypus-setup/SKILL.md), which follows [docs/setup.md](docs/setup.md).

Skills live in `.agents/skills/`. Cursor and Codex read that folder themselves, and Claude Code finds each skill through a link in `.claude/skills/` that each computer makes for itself. Git doesn't track those links. A project that uses this module links them once with [.agents/BOOTSTRAP.md](.agents/BOOTSTRAP.md).

```bash
go list -m -f '{{.Dir}}' github.com/behaviorengineering/polypus
```

## SonarCloud

All Behavior Engineering GitHub repositories are scanned by SonarCloud. The SonarCloud organization is `behaviorengineering`. Project keys follow `behaviorengineering_<repo>` (this repository is `behaviorengineering_polypus`). The same scan is expected for Xynova repositories if and when that GitHub organization is created.

SonarCloud uses Autoscan (automatic analysis) on `main` and on pull requests. Quality gates require new-code security rating A.

In the Polypus project, the Switchyard submodule under `providers/switchyard` is excluded with `sonar.exclusions` set to `providers/switchyard/**`.
