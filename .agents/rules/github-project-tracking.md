---
trigger: always_on
description: Mandatory issue-first / branch-first / PR-first workflow for all non-trivial work, tracked on GitHub Projects #6.
---

# GitHub Projects, Branching & Issue Tracking Rule (Go API)

All non-trivial features, bug fixes, architectural spikes, and tooling changes must be tracked on [Projects Board #6](https://github.com/users/gatoknas/projects/6) with label `repo:api`. Load the `github-project-manager` skill for full Kanban details and multi-repo workflows.

## Mandatory 3-Gate Lifecycle

1. **Gate 1 — Issue-First Approval:** Create the GitHub issue with label `repo:api`, link it to Project #6 (`Ready`), display the clickable issue URL(s) in chat, and **STOP until the user explicitly approves**. Never modify repo files before approval.
2. **Gate 2 — Branch-First Checkout:** After approval, sync `main` (`git checkout main && git pull origin main`), checkout `<issue-number>-<slugified-purpose>`, move the Project #6 card to `In progress`, and verify `git branch --show-current` before editing files.
3. **Gate 3 — Pull Request & Review:** After tests and `python scripts/secret_scanner.py` pass, push the branch and open a PR containing:
   - Title `<type>(<scope>): #<issue> - <purpose>` and `Closes #<issue>`
   - Scope of changes, table of affected files, unit test output (0 failures), coverage report, and secret-scan confirmation
   - Move the Project #6 card to `In review`, display clickable PR URL(s), and wait for user review/merge.

## Secret Prevention

Never paste tokens, credentials, or keys into issues, PRs, or commits (see [secret-prevention.md](file:///c:/Users/danie/Documents/SourceCode/banana-project/banana-project-go-api/.agents/rules/secret-prevention.md)).
