# Agents

This module is the Polypus inference gateway. Humans read [README.md](README.md).

**Load before you operate the gateway:**

1. [ai-copilots/skills/polypus-operator/SKILL.md](ai-copilots/skills/polypus-operator/SKILL.md)
2. [ai-copilots/skills/polypus-operator/openai-compat.md](ai-copilots/skills/polypus-operator/openai-compat.md) (public OpenAI contract and upstream adapters)
3. [ai-copilots/skills/polypus-backend-inventory/SKILL.md](ai-copilots/skills/polypus-backend-inventory/SKILL.md) (when adding backends, inventory, or Allow model)
4. [ai-copilots/skills/polypus-batch/SKILL.md](ai-copilots/skills/polypus-batch/SKILL.md) (batch lifecycle, Bifrost batch APIs, live retrieve)
5. [ai-copilots/skills/release-polypus/SKILL.md](ai-copilots/skills/release-polypus/SKILL.md) (when tagging / releasing)
6. [ai-copilots/skills/contribute-switchyard/SKILL.md](ai-copilots/skills/contribute-switchyard/SKILL.md) (when opening or updating a Switchyard issue or pull request)

**Load when someone sets up their own Polypus:** [ai-copilots/skills/polypus-setup/SKILL.md](ai-copilots/skills/polypus-setup/SKILL.md), which follows [docs/setup.md](docs/setup.md).

Wire discovery with [ai-copilots/BOOTSTRAP.md](ai-copilots/BOOTSTRAP.md).

```bash
go list -m -f '{{.Dir}}' github.com/behaviorengineering/polypus
```

## SonarCloud

All Behavior Engineering GitHub repositories are scanned by SonarCloud. The SonarCloud organization is `behaviorengineering`. Project keys follow `behaviorengineering_<repo>` (this repository is `behaviorengineering_polypus`). The same scan is expected for Xynova repositories if and when that GitHub organization is created.

SonarCloud uses Autoscan (automatic analysis) on `main` and on pull requests. Quality gates require new-code security rating A.

In the Polypus project, the Switchyard submodule under `providers/switchyard` is excluded with `sonar.exclusions` set to `providers/switchyard/**`.
