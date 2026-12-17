---
name: go-memory-perf
description: Audit and optimize Go memory allocations, SQL/JSON hot paths, and goroutine lifecycles. Use for performance-sensitive code, middleware, batch processing, or explicit performance reviews.
---

# Go Memory & Performance Checklist

Focus on real allocation, query, and concurrency pitfalls in `banana-project-go-api`.

## 1. Allocations & Data Structures

- **Pre-allocate slices/maps** when size is known or bounded (`make([]T, 0, n)`, `make(map[K]V, n)`).
- **Avoid string `+` inside loops:** use `strings.Builder` or `bytes.Buffer`.
- **Pointers vs. values:** pass small immutable structs by value; use pointers for large structs or mutation; never use pointer-to-interface.
- **Reuse buffers (`sync.Pool`)** only in measured high-throughput I/O or JSON hot paths—do not add pooling speculatively.

## 2. Database & Query Paths

- Prefer **sargable** range filters (`col >= $1 AND col < $2`) over wrapping indexed columns in functions (`TO_CHAR(...)`, `DATE(...)` in `WHERE`).
- Stream large result sets cleanly, always `defer rows.Close()`, and check `rows.Err()`.
- Avoid N+1 query loops; batch reads/writes where possible.

## 3. Concurrency & Lifecycles

- Bind every goroutine to a `context.Context` (`ctx.Done()`) or bounded worker group so it cannot leak.
- Never copy `sync.Mutex` or other synchronization primitives by value.

## Verification

When completing a performance-focused change or review, briefly note the allocation/query impact and run relevant benchmarks (`go test -bench=. -benchmem ./...`) if present.
