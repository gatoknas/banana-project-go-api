---
name: go-openapi-docs
description: Add or update swaggo OpenAPI annotations on net/http handlers and regenerate docs/ without CI drift. Use when adding or modifying HTTP endpoints, request/response models, or auth requirements.
---

# Go OpenAPI / Swagger Standards (`banana-project-go-api`)

This API uses standard `net/http` handlers documented with `github.com/swaggo/swag` (`v1.16.6`), with root API metadata and `BearerAuth` security defined in `cmd/api/main.go`.

## Required Handler Annotations

Add declarative `swaggo` comments directly above each `net/http` handler method:

- `@Summary` and `@Description` (mention required roles if auth-gated)
- `@Tags` (logical resource group)
- `@Accept json` (when reading a JSON body) and `@Produce json`
- `@Security BearerAuth` (for authenticated routes)
- `@Param` for path, query, and body inputs referencing exact `models.*` structs
- `@Success` and `@Failure` status codes with accurate response types
- `@Router /api/v1/<path> [<method>]`

### Repo Pattern (`net/http`)

```go
// List handles GET /api/v1/categories
// @Summary      List product categories
// @Description  Retrieves all product categories ordered by ID. Requires ayurami-admin or ayurami-salesperson.
// @Tags         categories
// @Produce      json
// @Security     BearerAuth
// @Success      200  {array}   models.Category
// @Failure      500  {string}  string "Internal server error"
// @Router       /api/v1/categories [get]
func (h *CategoryHandler) List(w http.ResponseWriter, r *http.Request) { ... }
```

## Regenerate & Verify (Matches CI `swagger-check.yml`)

After any handler or model annotation change, regenerate `docs/` and confirm it builds cleanly:

```bash
go run github.com/swaggo/swag/cmd/swag@v1.16.6 init -g cmd/api/main.go -o docs
```

Verify `git status` includes the updated `docs/` files so `.github/workflows/swagger-check.yml` (`git diff --exit-code docs/`) passes in CI.
