# Clean Architecture & No Backward Compatibility Cruft

## Core Principle

When improving, refactoring, or updating features, architecture, types, routes, queries, or database tables in **Tunaique Cloud (`tunaique-cloud`)**, **do not introduce or maintain backward-compatibility shims, legacy fallback layers, or defensive heuristic crutches**.

Always prefer a **clean break and complete realignment** of all affected code across the repository.

---

## Rules

### 1. No Compatibility Shims or Legacy Aliases
- Do not maintain deprecated query parameters, dual routing paths (e.g. supporting both `/api/v1/old-endpoint` and `/api/v1/new-endpoint`), or alias exports for old patterns.
- When an interface, DTO, domain struct, or repository signature changes, update all consumers, implementations, and mocks across the codebase directly.
- Do not leave deprecated struct fields marked with `deprecated` tags or keep duplicate handler parameters to support older clients unless `docs/openapi.yaml` documents an active API deprecation window.

### 2. No Loose Heuristic Fallbacks or Silent Coercions
- Do not write defensive regexes, loose string parsers, or silent fallback heuristics to tolerate malformed inputs when an exact typed contract exists.
- Fail early with explicit RFC 7807 `problem+json` errors and accurate HTTP status codes:
  - `400 Bad Request` for malformed requests or invalid syntax.
  - `409 Conflict` (`domain.StateConflictError`) for illegal state transitions or business rule conflicts.
  - `422 Unprocessable Entity` for domain validation failures.
- Never silently coerce unknown currency formats, tax rates, or dates. Money is integer rupiah, tax is basis points, and `business_date` is resolved to the store's calendar day via `ResolveBusinessDate`.

### 3. Dedicated Route & OpenAPI Contract Alignment
- Every HTTP endpoint must have an exact entry in [`docs/openapi.yaml`](../../docs/openapi.yaml) and matching route registration in [`internal/adapter/http/router.go`](../../internal/adapter/http/router.go).
- Maintain route ordering strictly: static and export paths must precede parameterized paths (e.g., `/products/export` before `/products/:id`; `/transactions/checkout` and `/transactions/export` before `/transactions/:id`).
- Idempotency key endpoint templates must use canonical route templates (`"POST /transactions/checkout"`), never paths with concrete IDs.

### 4. Single Source of Truth
- **Stock Mutations**: Only `StockRepo.ApplyStockChange` may write `products.stock`. Never create secondary stock setters or update `products.stock` directly.
- **Pricing & Money**: `internal/pkg/money` is the only site for financial arithmetic and checkout calculations.
- **Composition Root**: New usecases, repositories, and handlers must be wired directly in `internal/app/app.go`. Do not create parallel bootstrapping mechanisms.

### 5. Clean Deprecation and Dead Code Removal
- When a new repository method, usecase, or helper replaces an older one, delete the old implementation and its tests completely.
- Do not keep dead code, commented-out code, or unused environment variables around as speculative "future seams" (see `README.md#known-limits`).
- Keep `.env.example`, `config.go`, and documentation aligned when environment flags or configurations are removed or renamed.
