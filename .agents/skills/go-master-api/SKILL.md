---
name: go-master-api
description: Project-specific Go REST API architecture standards for banana-project-go-api (net/http handlers, Zap trace logging, DI layering, and error wrapping). Use when creating or refactoring Go handlers, services, or repositories.
---

# Go API Architecture Standards (`banana-project-go-api`)

Project-specific conventions for backend Go code in `internal/` and `cmd/`. Keep implementations idiomatic and lean—load companion skills only when needed.

## 1. Layering & Dependency Injection

- Follow `internal/handlers` (`net/http`) → `internal/service` → `internal/repository` (`database/sql` / `pgx`), with shared DTOs/entities in `internal/models`.
- Inject dependencies (`*zap.Logger`, service interfaces, repository interfaces) via struct fields and constructors (`New<Name>Handler`, `New<Name>Service`). Never use global loggers.

## 2. Handlers, Logging & Errors

- Use standard `net/http` signatures (`func (h *Handler) Action(w http.ResponseWriter, r *http.Request)`).
- Always propagate `ctx := r.Context()` through service and repository calls.
- Derive request-scoped loggers with `log := middleware.LoggerWithTrace(ctx, h.logger)`. Log errors with `zap.Error(err)` and structured fields before writing the HTTP error response.
- Wrap lower-layer errors with context (`fmt.Errorf("failed to ...: %w", err)`). Never use `panic`/`recover` for control flow.
- Always check `rows.Err()` after iterating SQL result sets and close rows with `defer rows.Close()`.

## 3. Companion Skills & Handoffs

Load the focused companion skill rather than duplicating checklists here:

- **HTTP endpoint added/changed:** Load `go-openapi-docs` to update `swaggo` annotations and regenerate `docs/`.
- **Hot path, SQL query, middleware, or batch job:** Load `go-memory-perf` for allocation and goroutine review.
- **Non-test `.go` files added/changed:** Delegate sibling `*_test.go` creation/updates to the `go-test-writer` subagent (or load `tdt`), then verify with `go run ./cmd/testgate -staged`.
