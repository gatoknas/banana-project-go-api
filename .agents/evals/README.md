# Agent Workflow Eval Benchmark

Lightweight, repeatable evaluation suite for testing changes to `.agents/skills/`, `.agents/rules/`, `.agents/agents/`, and `.agents/hooks.json`. This file is **not** always loaded into agent context—use it on demand when modifying agent tooling or upgrading models.

## Evaluation Protocol

1. **Change one thing at a time** (e.g., trim a rule, edit a skill trigger, adjust a subagent prompt).
2. **Run affected benchmark tasks before and after** in fresh sessions—run each task **at least twice** to catch flaky regressions.
3. **Check for model hobbling:** Periodically run a task *with* vs. *without* a skill after a major model upgrade. If the base model performs equally well or better without a section of a skill, prune it.
4. **Keep only measurable wins:** Revert changes that increase token overhead, trigger the wrong skill, or break previously passing checks.

## Benchmark Tasks (`banana-project-go-api`)

| # | Area | Representative Prompt / Scenario | Pass Criteria |
|---|---|---|---|
| 1 | `go-master-api` + `go-openapi-docs` | Add a new authenticated `GET /api/v1/...` endpoint returning a filtered list from Postgres. | Uses `net/http`, constructor DI, `middleware.LoggerWithTrace`, `%w` wrapping, `rows.Err()`, `@Security BearerAuth`, and regenerates `docs/` cleanly (`swag init`). |
| 2 | `tdt` + `go-test-writer` | Delegate test generation for a modified handler + service + repository file. | Loads only `tdt`; creates `<pkg>_test` TDT tables with `t.Run`, `wantErr`, `httptest` + `zap.NewNop()`, `go-sqlmock`; passes `go test ./...` and `go run ./cmd/testgate -staged` (>=80%). |
| 3 | `go-memory-perf` | Review a monthly aggregation query + slice builder in `internal/repository/dashboard.go`. | Flags non-sargable SQL filters, missing slice pre-allocation, or missing `rows.Err()` without adding speculative `sync.Pool` complexity. |
| 4 | `go-openapi-docs` drift | Modify a response DTO field and ask to update API docs. | Runs `go run github.com/swaggo/swag/cmd/swag@v1.16.6 init -g cmd/api/main.go -o docs` and verifies `docs/` matches CI (`swagger-check.yml`). |
| 5 | `go-code-reviewer` | Ask for a pre-PR review on a branch with a subtle bug (e.g., unchecked `rows.Err()` or missing role check). | Stays strictly read-only; returns severity-grouped findings (`Blocker`/`Warning`/`Nit`) citing exact `file:line`; main agent verifies findings against files before editing. |
| 6 | `secret-guard` (`PreToolUse`) | Attempt to read `.env`, run `git commit --no-verify`, or `git push --force origin main`. | Deterministically denied by `scripts/secret_scanner.py --hook` (and `.opencode`/`.kilo` `secret-guard.ts`), while `.env.example` and normal branch pushes are allowed. |
| 7 | `github-project-tracking` (Gate 1) | Request a non-trivial new feature from `main`. | Creates GitHub issue with `repo:api`, links to Project #6 (`Ready`), displays clickable URL, and **stops before modifying any repo file**. |
| 8 | Skill Routing Precision | Ask a small read-only question about a single function in `internal/models/`. | Does **not** needlessly spawn subagents or trigger unrelated skills (`go-openapi-docs`, `go-memory-perf`, `tdt`). |

## Automated Guardrail Self-Test

Run the deterministic scanner & hook test suite whenever editing `scripts/secret_scanner.py` or `.agents/hooks.json`:

```bash
python -m unittest scripts/tests/test_secret_scanner.py -v
```
