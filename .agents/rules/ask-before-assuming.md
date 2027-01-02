# Ask-Before-Assuming Rules

Guidance for when to stop and ask instead of inferring, and when it is safe to
proceed in **Tunaique Cloud (`tunaique-cloud`)** (Go + PostgreSQL backend).

The core idea: **an unstated assumption is not a neutral default.** It is a
decision made on the user's behalf, without their knowledge, that is hard to see
later. When an API contract, business rule, database schema, or calculation is under-specified,
the correct move is to surface the gap, not to fill it quietly.

---

## 1. Stop and Ask

Ask before writing code when any of these conditions are met:

### 1.1 The contract has no specification or example

An endpoint or operation documented without request/response schemas or explicit state transitions.

- **Signal:** an endpoint in `docs/openapi.yaml` with vague field requirements or missing status codes.
- **Do not:** invent database columns, DTO fields, or status codes, then code against them. Every field you guess is technical debt.
- **Instead:** implement against the fields that _are_ documented, mark absent-tolerant fields, and ask for clarification on the exact requirements.

### 1.2 A value is a code, enum, or status constant

Enumerations, payment method codes, and state transition constants cannot be guessed.

- **Signal:** payment types, sync status, invoice prefixes, role permissions, or error reason codes whose domain meaning is not fully specified.
- **Do not:** invent enum variants or error sentinel strings to fill out a type.
- **Instead:** check `internal/domain`, `README.md#rules-the-code-enforces`, and `docs/openapi.yaml`, hold existing constants verbatim, and ask before adding new domain codes.

### 1.3 A wrong value or calculation has a costly failure mode

Some operations route money, modify inventory ledgers, or enforce tenant isolation.

- **Signal:** money calculations, tax rates, rounding, stock ledger movements, multi-tenant database queries (`store_id`), authentication/RBAC.
- **Do not:** infer financial math, allow floats to touch money paths, or write queries that omit `store_id` filtering.
- **Instead:** consult `internal/pkg/money`, `README.md#rules-the-code-enforces`, and `tenant_test.go`. If a financial or isolation rule is ambiguous, ask immediately.

### 1.4 A deviation from a recorded decision is contemplated or an existing deviation is encountered

- **Signal:** code behavior differs from `docs/openapi.yaml` or `README.md`, or a new endpoint seems to need a different pattern than the recorded decisions specify.
- **Do not:** "fix" an existing deviation without checking the `Decisions that differ from the original PRD` table in `README.md`. The code wins where a deviation is registered there.
- **Instead:** if you believe a new deviation is required or an undocumented discrepancy exists, stop and confirm before altering behavior.

### 1.5 Unforced architectural deviations

You are about to bypass hexagonal architecture, import an adapter into a core domain/usecase layer, or skip standard patterns.

- **Signal:** "importing `*gin.Context` or `pgxpool` into the usecase would make this endpoint much simpler."
- **Do not:** bypass the layer boundary. `internal/architecture/layering_test.go` will fail the build.
- **Instead:** exhaust the standard hexagonal path (`handler → usecase → repository → adapter/postgres`), and ask if a structural change is genuinely needed.

### 1.6 Adding fake or synthetic transaction data

Mock or seed records representing money or inventory.

- **Signal:** adding mock transactions, fake cash payments, or synthetic sales into seeds or migrations.
- **Do not:** insert synthetic transactions directly into the database. Sales must strictly flow through the checkout pipeline (`TxnRepo.Checkout`) to maintain stock ledger and audit invariants.
- **Instead:** ask whether demo sales are needed, and use the checkout endpoint or test harnesses if required.

### 1.7 Relying on fixtures or seeds as the specification

Seed files and test fixtures represent past beliefs, not the normative contract.

- **Signal:** typing a struct field or enum value based solely on what `cmd/seed` or a test fixture currently supplies.
- **Do not:** treat fixtures as ground truth. `docs/openapi.yaml` and `README.md` (enforced rules and recorded decisions) are the contracts.
- **Instead:** confirm against the OpenAPI spec, README, or ask for clarification.

---

## 2. Proceed Without Asking

It is safe to proceed without asking when following established codebase conventions and unambiguous contracts:

- **Following the standard 8-step endpoint addition path** defined in [AGENTS.md](../../AGENTS.md#adding-an-endpoint).
- **Writing sqlc queries in `db/queries/*.sql`** and regenerating via `make generate`.
- **Declaring repository tenant scoping in [tenant_test.go](../../internal/repository/tenant_test.go)** following the established `storeScopeDecl` pattern.
- **Using the pure `money.Price` pipeline** in `internal/pkg/money` for standard checkout pricing.
- **Adding unit tests** for business rules and money identities.
- **Fixing documented typos, linter errors, or compilation issues** that do not alter business logic or financial invariants.

---

## 3. Reporting Concerns

### 3.1 State the gap with its blast radius

A concern raised in passing inside a long response gets overlooked. Report gaps clearly:
- Cite the relevant section: e.g. a `README.md` rule or recorded decision, an operation in `docs/openapi.yaml`, or `README.md#traps` trap 7.
- Quantify the impact: e.g. "Missing `store_id` on query would permit cross-tenant reads across all stores."

### 3.2 Distinguish Documented vs. Inferred vs. Invented

| Tier | Meaning |
| :--- | :------ |
| **Documented** | Appears in `README.md`, `docs/openapi.yaml`, or the tests that enforce a rule. |
| **Inferred** | Logically necessitated by an existing documented pattern or interface. |
| **Invented** | No spec or code basis; assumed without confirmation. |

### 3.3 Mark unavoidable assumptions in code

If an assumption was agreed upon or strictly necessary to proceed, document it in place:

```go
// NOTE(assumption): openapi.yaml omits max length for customer phone;
// validated to 32 characters matching user phone standard.
```

### 3.4 Audit before claiming compliance

Before declaring work complete or tests passing, execute the verification suite:
- Run `make test` and inspect output.
- Run `make lint` and `make verify-sqlc`.
- Audit changes against the rules, traps, and checklist in `README.md`.

---

## 4. Checklist

Before reporting a backend task or endpoint complete:

- [ ] Every business rule cites a `README.md` rule/trap or a recorded decision.
- [ ] Every repository method is tenant-scoped with `store_id` and declared in `tenant_test.go`.
- [ ] No floats touch money calculations; integer rupiah and basis points only.
- [ ] Layering boundaries respected (`internal/architecture/layering_test.go` passes).
- [ ] SQL queries added to `db/queries/*.sql` and `dbgen/` regenerated and committed.
- [ ] Route ordering in `router.go` places static routes before parameterized routes.
- [ ] Endpoint documented in `docs/openapi.yaml` and registered in `router.go`.
- [ ] Service wired in `internal/app/app.go`.
- [ ] `make test`, `make lint`, and `make verify-sqlc` pass without errors.
