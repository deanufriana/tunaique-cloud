---
description: Go 1.27 modernization, error handling, structured logging, and testing conventions for the Tunaique (tunaique-cloud) backend.
---

# Go Backend Standards (Go 1.27)

Hexagonal architecture (`http handler → usecase → repository interface → postgres`), layering rules, and tenant scoping live in [`README.md`](../../README.md#traps) and [`.agents/rules/code-organization.md`](code-organization.md).

## 1. Modernization & Anti-Over-Engineering

Run `go fix -diff ./...` before manual refactoring, apply safe suggestions, and verify with `make lint` and `make test`.

### Preferred Idioms
- **JSON**: Use `encoding/json/v2` (and `encoding/json/jsontext` for streaming) instead of v1 `encoding/json`. Prefer `json.UnmarshalRead(r, &v)` over `json.NewDecoder(r).Decode(&v)`.
- **UUIDs**: Use stdlib `"uuid"` (`uuid.New()`, `uuid.NewV7()`, `uuid.Nil()`) instead of `github.com/google/uuid` or `gofrs/uuid`.
- **Errors**: Use `errors.AsType[T](err)` (Go 1.26+) instead of `var target T; errors.As(err, &target)`.
- **Files**: Use `os.OpenRoot` (Go 1.24+) for directory-scoped file access instead of manual `filepath.Clean` + `strings.HasPrefix` checks.
- **Bounds & defaults**: Use `min(a, b)`, `max(a, b)`, and `cmp.Or(a, b, fallback)` instead of multi-branch `if/else` chains.
- **Strings**: Use `strings.Cut`, `strings.CutPrefix`, `strings.CutSuffix`, `strings.CutLast` (Go 1.27+), and `strings.SplitSeq` / `FieldsSeq` in range loops instead of manual `Index` slicing or allocating `Split`.
- **Slices & maps**: Use `slices.SortFunc`, `slices.Contains`, `slices.Clone`, `slices.Concat`, and `maps.Clone`.
- **Pointer literals**: Use `new(value)` (Go 1.26+) instead of temp-var `&v` boilerplate or custom pointer helpers.
- **WaitGroups**: Use `wg.Go(func() { ... })` (Go 1.25+) instead of `wg.Add(1)` + `defer wg.Done()`.
- **Types**: Use `any` instead of `interface{}` in Go code. Avoid unconstrained `any` in domain logic.

### Guardrails
- **No single-use splits**: Do not extract a helper called in only one place unless it isolates a genuinely distinct, reusable responsibility.
- **No one-line forwarding wrappers**: Do not keep or introduce pass-through functions that only delegate with a hardcoded flag/default. Call the implementation directly unless required by an interface or external contract.
- **No micro-wrappers**: Do not create tiny 2–4 line wrappers (`trimStrings`, `respondSuccess`) that obscure straightforward stdlib or Gin calls. **Exception**: HTTP error responses always go through `internal/platform/httpx` so they emit RFC 7807 `application/problem+json`.
- **No speculative abstractions**: Do not introduce structs, interfaces, or `WaitGroup`s without multiple implementations or an actual caller.
- **No unused sentinel errors**: Inline `errors.New(...)` unless callers branch on the error with `errors.Is`.

---

## 2. Error Handling

- **Wrap with context**: Always use `fmt.Errorf("...: %w", err)` for traceability.
- **Layering**: Use domain errors (`domain.ErrNotFound`, `domain.StateConflictError`, `domain.ErrUnauthorized`, `domain.ErrForbidden`) in usecases — never `*gin.Context`, `net/http`, or `pgx` types (enforced by `internal/architecture/layering_test.go`).
- **Never silently discard errors** — **except** documented non-blocking audit writes (`_ = audit(...)`) after an operation that already took money (see `README.md#traps` Trap 6). Inside the checkout transaction, an audit failure *must* abort the sale.
- **Early returns**: Handle error paths first and return early; keep the happy path at the top level.
- **Return after handler error**: In Gin handlers, always `return` immediately after writing an error response via `httpx`.

---

## 3. Structured Logging (`log/slog`)

- Always use `log/slog` — never `log.Printf` or `fmt.Println`.
- Attach component context with `log := slog.With("handler", "...")` (do not repeat `[Component]` prefixes in every message).
- Include contextual IDs when available: `request_id`, `store_id`, `user_id`, `transaction_id`, and `error` on failures.
- Levels: `ERROR` (failed operation / needs attention), `WARN` (degraded / retry / fallback), `INFO` (business events), `DEBUG` (dev diagnostics).
- **Security**: Never log `JWT_SECRET`, `LICENSE_SIGNING_KEY`, passwords, tokens, authorization codes, or PII. Keep `DEV_RESET_TOKEN_LOGGING` off in production (enforced by `config.Validate()`).

---

## 4. Testing

- **Requirements**: Every new handler or service method needs at least a happy-path unit test; every bug fix needs a regression test. Tests live alongside code (`foo.go` → `foo_test.go`).
- **Style**: Prefer table-driven tests (`t.Run`), `t.Context()` (Go 1.24+) instead of `context.Background()`, `t.TempDir()`, `t.Setenv`, `testify/assert` for soft checks, `testify/require` for preconditions, and descriptive test names. When unsetting an env var in a test, call `t.Setenv(key, "")` before `os.Unsetenv(key)` so it is restored on cleanup.
- **Concurrency tests**: Use `testing/synctest.Test` + `synctest.Wait()` (Go 1.25+) instead of `time.Sleep` coordination.
- **Isolation**: Mock external HTTP calls with `httptest.NewServer` or in-memory `httptest.NewTestServer` (Go 1.27+) (never hit real networks).
- **Test tiers**:
  - **Unit (no DB, <2s):** `make test` (`go test ./cmd/... ./internal/... ./db/... -short`). Includes `internal/architecture` (layering + OpenAPI route parity) and `internal/repository/tenant_test.go` (tenant scoping reflection checks).
  - **Integration (real PostgreSQL 18 via testcontainers or `TEST_DATABASE_URL`):** `make test-integration` (`go test ./cmd/... ./internal/... ./db/... -tags=integration -count=1 -timeout=20m`), using `internal/testsupport/integration`.
  - **Full pre-push check:** `make verify` (`verify-sqlc` + `lint` + `test-all`).
