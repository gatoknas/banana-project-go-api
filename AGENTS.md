# Project Instructions

## Table-Driven Tests (TDT)

Any change to non-test Go source files under `internal/` or `cmd/` must add or update the sibling `_test.go` file using the **table-driven test** pattern (`tests := []struct{...}`, `t.Run(tt.name, ...)`, `wantErr` assertions, and mocked interfaces). Delegate test authoring to the `go-test-writer` subagent when appropriate.

Before reporting a task complete, run the TDT gate:

```bash
go run ./cmd/testgate -staged
```

Do **not** bypass the gate with `git commit --no-verify` (enforced by hooks).

## Pre-PR Review & Tooling

- For non-trivial backend diffs, optionally run the read-only `go-code-reviewer` subagent before opening a PR and verify any findings against the actual files.
- See `.agents/skills/tdt/SKILL.md` for TDT rules, `.agents/skills/go-master-api/SKILL.md` for Go API conventions, and `AGENT-TOOLING.md` for the multi-tool layout (Antigravity, KiloCode, OpenCode).
