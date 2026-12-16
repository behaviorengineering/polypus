---
name: contribute-switchyard
description: >-
  Open or update an NVIDIA Switchyard pull request from the
  behaviorengineering fork: issue first for a larger change, branch from
  current main, DCO conventional commits, push the fork branch, and treat a
  CodeRabbit "Addressed in commit" mark as confirmation only when the fix
  matches. Load for a Switchyard issue, pull request, CodeRabbit thread, or
  DCO sign-off.
---

# Contribute to Switchyard

Load this skill before opening or updating a pull request to
[NVIDIA-NeMo/Switchyard](https://github.com/NVIDIA-NeMo/Switchyard).
Switchyard's [CONTRIBUTING.md](https://github.com/NVIDIA-NeMo/Switchyard/blob/main/CONTRIBUTING.md)
is the contract. This skill is the order we follow from the Polypus checkout.
It does not record one feature's product choices.

The fork remote for this workspace is `https://github.com/behaviorengineering/switchyard.git`.
The pinned submodule checkout is not the tree to edit.

## When to load

- Opening or updating a Switchyard issue or pull request
- Committing on a Switchyard branch that targets NVIDIA `main`
- Answering a CodeRabbit thread on that pull request

## Core constraints

**CONSTRAINT:** A larger change MUST start as an issue on NVIDIA-NeMo/Switchyard, and the pull request MUST target `main` and link that issue.

- Larger means a new feature, a refactor, or a diff of about 100 lines or more, matching CONTRIBUTING.md.
- A small change (a typo, a docs edit, or a focused bug fix under about 100 lines) MAY open a pull request with no issue.
- The issue states the problem and the direction. Once a pull request exists, the issue points at that pull request.
- MUST NOT write that the finished implementation lives only on the fork.
- Enforcement: the issue URL is on NVIDIA-NeMo/Switchyard, and the pull request body contains `Closes #<n>` or `Fixes #<n>` when an issue exists
- Violation: STOP, open or correct the issue, then point the pull request at `main`

CORRECT:
```text
Issue on NVIDIA-NeMo/Switchyard describes the missing proxy.
PR against main says Closes #1514.
```

PROHIBITED:
```text
Issue body: the implementation already lives on our fork.
PR opened against an older release branch.
```

**CONSTRAINT:** The branch MUST start from current NVIDIA `main`, in a sibling worktree of the Switchyard checkout, and MUST contain only commits for this change.

- Branch prefix: `feature/`, `fix/`, `docs/`, `refactor/`, or `test/`, matching CONTRIBUTING.md.
- MUST NOT edit the pinned submodule checkout that Polypus records.
- MUST NOT carry unrelated local commits onto the pull request (a failure-dump patch is one example).
- Enforcement: `git merge-base --is-ancestor` of the branch against the fetched NVIDIA `main` tip, and `git log nvidia/main..HEAD` lists only this change
- Violation: STOP, rebuild the branch from current `main` and cherry-pick only the commits that belong

CORRECT:
```text
git fetch https://github.com/NVIDIA-NeMo/Switchyard.git main
git worktree add ../switchyard--my-change -b feature/my-change FETCH_HEAD
```

PROHIBITED:
```text
Branch from the Polypus pin, then open that history as the NVIDIA pull request.
```

**CONSTRAINT:** Review fixes MUST be new commits on the fork branch that the NVIDIA pull request already uses as its head.

- Push that fork branch. That push updates the NVIDIA pull request.
- MUST stay on that branch while the same capability is still open.
- MUST NOT open a second pull request for the same capability.
- MUST NOT force-push to answer review. CONTRIBUTING.md asks for follow-up commits.
- Enforcement: `gh pr view <n> --repo NVIDIA-NeMo/Switchyard --json headRepositoryOwner,headRefName` matches the branch just pushed
- Violation: STOP, push the existing head branch, do not open another pull request

CORRECT:
```text
origin is behaviorengineering/switchyard
git push origin HEAD
NVIDIA pull request head stays feature/my-change
```

PROHIBITED:
```text
git push https://github.com/NVIDIA-NeMo/Switchyard.git HEAD:main
git checkout -b feature/my-change-review
```

**CONSTRAINT:** Every commit MUST be a conventional commit and MUST be signed off with `git commit -s`.

- One concern per commit. Subject line is the conventional type plus a short reason.
- Switchyard enforces this with its own `commit-msg` hook and the DCO check.
- MUST NOT install fleet Lefthook into the Switchyard checkout.
- MUST NOT add a `Co-Authored-By` trailer.
- Enforcement: `git log -1 --format='%s%n%b'` shows a conventional subject and a `Signed-off-by:` line
- Violation: STOP, make a new commit that is conventional and signed off

CORRECT:
```text
git commit -s -m "fix(server): keep one deployment snapshot for the request"
```

PROHIBITED:
```text
git commit -m "Fixed stuff"
```

**CONSTRAINT:** The Switchyard diff MUST stay portable for any Switchyard consumer.

- MUST NOT add Polypus brand names, private layout paths, or Polypus workflows to Switchyard files.
- Host wiring stays in Polypus.
- Enforcement: search the Switchyard diff for `polypus` and `Polypus`
- Violation: STOP, move that text into Polypus, leave the library portable

CORRECT:
```text
Switchyard README describes POST /v1/systemone for any caller.
```

PROHIBITED:
```text
Switchyard comment: Polypus dials this route from internal/gateway.
```

**CONSTRAINT:** Before the first push of a code change, the CONTRIBUTING.md gates that the diff can affect MUST pass.

- Rust diff: `cargo fmt --all --check`, `cargo clippy --workspace --all-targets -- -D warnings`, and `cargo test --workspace`.
- Python diff: `uv run ruff check .`, `uv run mypy switchyard`, and `uv run pytest tests/ -v`.
- CI runs these on every push. A local hang in one test is not a change to the fixture unless the failure is caused by this diff.
- Enforcement: the commands that apply to the diff exit 0, or the reply names the command that did not run and why
- Violation: STOP, fix the gate failure before pushing

CORRECT:
```text
cargo fmt --all --check
cargo clippy --workspace --all-targets -- -D warnings
cargo test --workspace
```

PROHIBITED:
```text
Push a Rust behavior change without those three commands, and with no note about which one did not run.
```

**CONSTRAINT:** A change that makes a published example fail to load MUST update that example in the same change.

- This includes a commented block a reader would uncomment as a replacement.
- Enforcement: copy the changed example into a load check, or read it against the new validation
- Violation: STOP, add the missing field to the example before pushing

CORRECT:
```text
A passthrough route now requires timeout_ms.
The minimal TOML example sets timeout_ms.
```

PROHIBITED:
```text
The schema example still omits timeout_ms, so a copied config fails at load.
```

**CONSTRAINT:** A CodeRabbit thread MUST be judged with the gate below before any edit. `coderabbit review --agent` prints local JSON and MUST NOT be treated as an update to the GitHub thread.

Complete this gate in working memory for the thread:

```text
Candidate: [comment title]
Current code already does the behavior the comment describes: YES: [quote] / NO
Comment names a check or function the current code does not call: YES: [quote] / NO
Human already chose to keep the current behavior: YES: [quote] / NO
Decision: skip | change | leave
```

- `skip` when the first line is YES and the second line is NO. Say that the thread is already done.
- `change` when the second line is YES and the third line is NO. Edit so the named check runs.
- `leave` when the third line is YES. Do not reverse that choice to close the thread.
- A push can make CodeRabbit append `Addressed in commit` when it confirms the fix. A thread with no such line is still open.
- MUST NOT invent a review question that the current code already answers.
- Enforcement: the reply quotes the gate decision and the evidence line that selected it
- Violation: STOP, fill the gate, then edit only on `change`

CORRECT:
```text
Comment: call admit before posting.
Code returns the same error by reading a flag, and does not call admit.
Human has not chosen to leave that.
Decision: change
```

PROHIBITED:
```text
The comment is still open, so rewrite the feature the human already accepted.
coderabbit review --agent will close the GitHub thread.
```

## Pre-completion checklist

- [ ] **Issue and base:** larger changes have an NVIDIA issue, and the pull request targets `main`
      Method: `gh pr view <n> --repo NVIDIA-NeMo/Switchyard --json baseRefName,body`
      Pass: base is `main`, and the body links the issue when one was required
      Fail: STOP, fix the base or the link
- [ ] **Head branch:** the push updated the fork branch the pull request already uses
      Method: `gh pr view <n> --repo NVIDIA-NeMo/Switchyard --json headRepositoryOwner,headRefName,headRefOid`
      Pass: owner, ref, and tip match the branch just pushed
      Fail: STOP, push that head branch
- [ ] **Sign-off:** the new commit is conventional and has `Signed-off-by:`
      Method: `git log -1 --format='%s%n%b'`
      Pass: subject matches `type(scope): summary` or `type: summary`, and the body contains `Signed-off-by:`
      Fail: STOP, replace it with a signed-off conventional commit
- [ ] **Portable diff:** the Switchyard diff does not name Polypus
      Method: `git diff nvidia/main...HEAD` searched for `polypus` and `Polypus`
      Pass: no matches
      Fail: STOP, move that text to Polypus
