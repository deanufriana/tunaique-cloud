# AGENTS.md — working guide for coding agents

Read [`README.md`](README.md) first: it is the single central doc for setup, layout, traps,
invariants, recorded decisions, licensing, web portal rules, and open work. The HTTP contract is
[`docs/openapi.yaml`](docs/openapi.yaml) (verified by `internal/architecture/openapi_test.go`).

Only cross-cutting agent rules live in `.agents/rules/`:
- `code-organization.md`: hexagonal layers, package layout, single composition root (`internal/app/app.go`), testing.
- `go.md`: Go 1.27 idioms, `log/slog`, anti-over-engineering guardrails.
- `no-backward-compatibility.md`: no shims/legacy aliases, clean deprecations.
- `ask-before-assuming.md`: when to stop and ask, financial invariant handling, checklist.
- `web-frontend.md` / `frontend-ui.md`: Vue 3 + Vite+ + shadcn-vue conventions and UI states/a11y.

## Quick commands

```sh
make test               # unit, no DB (<2s)
make test-integration   # real PostgreSQL via testcontainers (~20m)
make lint               # go vet + golangci-lint (fails if missing)
make verify             # verify-sqlc + lint + test-all
make generate           # regenerate sqlc dbgen after editing db/queries/*.sql
make web-check          # web lint/format + vue-tsc + tests
make web-build          # web SSG production build
```

## Adding an endpoint

1. SQL in `db/queries/*.sql` → `make generate` → commit `internal/adapter/postgres/dbgen/`.
2. Repository interface in `internal/repository/` + Postgres impl in `internal/adapter/postgres/`,
   store-scoped; update `internal/repository/tenant_test.go`.
3. Usecase in `internal/usecase/` (domain errors only, no HTTP types).
4. Handler + DTO in `internal/adapter/http/{handler,dto}/` (no `pgx`/`sqlc` imports).
5. Register in `docs/openapi.yaml` and `router.go` (static paths before `:id`).
6. Wire in `internal/app/app.go` (the only composition root; integration harness shares it).
7. Audit row for mutations (`_ = audit(...)`) and `Idempotency-Key` where applicable.
8. Run `make verify` (and `make web-check` if web changed).

All traps, invariants, error-status mapping, and the 22 recorded decisions are in
[`README.md`](README.md#traps).
