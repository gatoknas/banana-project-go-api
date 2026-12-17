---
name: tdt
description: Generate or update table-driven Go unit tests (*_test.go) for changed Go files and verify with cmd/testgate. Use when writing or refreshing Go unit tests in banana-project-go-api.
---

# Table-Driven Go Unit Tests (`tdt`)

Self-contained procedure for adding or refreshing unit tests whenever non-test Go files under `internal/` or `cmd/` change.

## Repo Testing Conventions

- **Package:** Match existing sibling tests (prefer external `<pkg>_test` packages where used).
- **Structure:** Define `tests := []struct{ name string; ...; wantErr bool }`, iterate with `for _, tt := range tests`, execute each case in `t.Run(tt.name, func(t *testing.T) { ... })`, and assert `(err != nil) != tt.wantErr`.
- **Mocks & Helpers:**
  - Interfaces: hand-written `XxxFunc` mock structs.
  - Repositories: `github.com/DATA-DOG/go-sqlmock`.
  - Handlers: `net/http/httptest` with `zap.NewNop()`.
- **Minimum cases:** At least one success path and one error/edge path per target function.

## Workflow

1. Identify changed non-test Go files (`git diff --name-only` and `git diff --cached --name-only`).
2. Create or update each sibling `<name>_test.go` file following the conventions above.
3. Run tests and the TDT coverage gate:

```bash
go test -v -cover ./...
go run ./cmd/testgate -staged
```

4. Fix any test failures or coverage gaps before finishing, and report per-file results.

## Coverage Gate Rules

- `cmd/testgate` enforces an **80% statement coverage floor** on every changed `.go` file (excluding `internal/models`, `cmd/`, `db/`, `docs/`, `*.pb.go`, and `vendor/`).
- Pass `-scope package` to evaluate the floor at package scope instead.
- Never bypass the pre-commit gate with `git commit --no-verify`.
