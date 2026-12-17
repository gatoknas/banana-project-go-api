# Agent Tooling Layout — banana-project-go-api

This repository is used with three agent tools: **Antigravity**, **KiloCode**, and **OpenCode**.
The goal is one source of truth with thin, hand-maintained bridges per tool.

## TL;DR

- **Source of truth = `AGENTS.md` + `.agents/`.** All three tools read `AGENTS.md`, and all three discover `.agents/skills/`.
- **Bridges** are `.opencode/` (OpenCode) and `.kilo/` (KiloCode).
- When adding capability, prefer putting it under `.agents/` so it works everywhere; only add a bridge entry when a tool does not read the canonical location.
- **Default to one general agent + skills.** Only add a subagent when it passes Anthropic's isolation criteria (context isolation, parallel execution, or strict permission/tool isolation).

## Discovery matrix

| Capability | Antigravity (canonical) | OpenCode bridge | KiloCode bridge |
|---|---|---|---|
| Instructions / rules | `.agents/rules/*.md` (needs `trigger:` + `description:` frontmatter) + `AGENTS.md` | `opencode.json` → `instructions: [".agents/rules/*.md"]` | `kilo.jsonc` → `instructions: [".agents/rules/*.md"]` |
| Skills | `.agents/skills/<name>/SKILL.md` | same dir (native compat) | same dir (native compat) |
| Subagents | `.agents/agents/<name>.md` | `.opencode/agents/<name>.md` | `.kilo/agents/<name>.md` |
| Hooks / plugins | `.agents/hooks.json` | `.opencode/plugins/*.ts` | `.kilo/plugins/*.ts` |
| MCP servers | `.agents/mcp_config.json` | `opencode.json` → `mcp` | `kilo.jsonc` → `mcp` |
| Slash command | skills auto-convert (`/tdt`) | skill tool / `@` | skill listed under `/` |

## Canonical assets (`.agents/`)

- **Skills (`.agents/skills/`)** — progressive disclosure, non-overlapping triggers:
  - `go-master-api` — `net/http` handlers, Zap trace logging, DI layering, error wrapping (delegates to companion skills).
  - `tdt` — self-contained Table-Driven Test conventions + `cmd/testgate` flow.
  - `go-memory-perf` — allocation, SQL sargability, and goroutine lifecycle review.
  - `go-openapi-docs` — `swaggo` annotations for `net/http` handlers + `docs/` regeneration matching CI.
  - `secret-guard` — credential/secret audit and remediation procedures.
  - `github-project-manager` — GitHub Projects #6 lifecycle (issue → branch → PR).
- **Rules (`.agents/rules/`)** — lean `always_on` guardrails:
  - `github-project-tracking.md` — mandatory issue-first / branch-first / PR-first gates.
  - `secret-prevention.md` — never commit or expose secrets; `.env.example` only.
- **Subagents (`.agents/agents/`)** — scoped by context and permission isolation:
  - `go-test-writer.md` — writes/updates `*_test.go` using only the `tdt` skill.
  - `go-code-reviewer.md` — strictly read-only fresh-eyes reviewer for non-trivial diffs and pre-PR checks.
- **Hooks & MCP**:
  - `hooks.json` — Antigravity `PreToolUse` secret-guard (blocks forbidden secret-file reads, `git commit --no-verify`, force-push to `main`/`master`, and staged secrets via `scripts/secret_scanner.py --hook`) + `codegraph` auto-sync (`PostToolUse` + `Stop`).
  - `mcp_config.json` — CodeGraph + GitHub MCP servers (Antigravity).
- **Evaluations (`.agents/evals/`)**:
  - `evals/README.md` — repeatable repo-specific benchmark tasks and protocol for validating skill/rule/subagent changes without model hobbling.

Rules under `.agents/rules/` **must** start with YAML frontmatter (`trigger:` + `description:`), or Antigravity may ignore them.

## Bridges

### OpenCode (`opencode.json`, `.opencode/`)
- `opencode.json` — `instructions` (bridges `.agents/rules`), `mcp` (CodeGraph + GitHub).
- `.opencode/agents/go-test-writer.md` — subagent (`mode: subagent`, `*_test.go` edits, `go test` / `cmd/testgate`).
- `.opencode/agents/go-code-reviewer.md` — read-only subagent (`edit: deny`, read-only git/go inspection).
- `.opencode/plugins/auto-tests.ts` — on `session.idle`, runs `go test ./...` if Go files changed.
- `.opencode/plugins/secret-guard.ts` — blocks forbidden secret-file reads, `git commit --no-verify`, force-push to `main`/`master`, and commits with detected secrets.

### KiloCode (`kilo.jsonc`, `.kilo/`)
- `kilo.jsonc` — `instructions` (bridges `.agents/rules`), `mcp` (CodeGraph + GitHub).
- `.kilo/agents/go-test-writer.md`, `.kilo/agents/go-code-reviewer.md` — same subagents.
- `.kilo/plugins/auto-tests.ts`, `.kilo/plugins/secret-guard.ts` — same guardrails.

### Antigravity
- Reads `.agents/` natively; no bridge files required.
- Plugins live under `~/.gemini/.../plugins/` (not `.agents/plugins/`).

## The TDT gate (all tools)

1. Any change to non-test `.go` files must add/update the sibling `_test.go` (table-driven).
2. Run `go run ./cmd/testgate -staged` before finishing, or `go test ./...` from this repo.
3. Enforced everywhere: Lefthook pre-commit (`secret-scan` + `tdt-gate`), CI (`tdt-gate.yml`), the `auto-tests` plugins, `PreToolUse` `--no-verify` blocks, and root `AGENTS.md` (delegate to `go-test-writer`).

## Environment

- `GITHUB_PERSONAL_ACCESS_TOKEN` — required by the GitHub MCP server.
  - Antigravity: `${GITHUB_PERSONAL_ACCESS_TOKEN}` in `.agents/mcp_config.json`.
  - OpenCode / Kilo: `{env:GITHUB_PERSONAL_ACCESS_TOKEN}` in their config.

## Maintenance rules

- **Skill:** add once under `.agents/skills/<name>/SKILL.md` (name must match the folder). Keep descriptions crisp and non-overlapping; avoid duplicating content across skills.
- **Rule:** add `.agents/rules/<name>.md` with `trigger:` + `description:` frontmatter. Keep `always_on` rules lean (every line loads into every session and subagent).
- **Subagent:** add the same body in all three locations (`.agents/agents`, `.opencode/agents`, `.kilo/agents`). Prefer markdown over JSON to avoid duplication.
- **MCP server:** add to `.agents/mcp_config.json` (Antigravity), `opencode.json` (OpenCode), and `kilo.jsonc` (Kilo).
- **Hook/plugin:** Antigravity in `.agents/hooks.json`; OpenCode in `.opencode/plugins/`; Kilo in `.kilo/plugins/`.
- **Validation:** after modifying skills, rules, hooks, or subagents, run `python -m unittest scripts/tests/test_secret_scanner.py -v` and check affected tasks in `.agents/evals/README.md`.
