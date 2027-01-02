# Tunaique Cloud

Go 1.27 + PostgreSQL backend (`cmd/`, `internal/`, `db/`) and Vue 3 web portal/landing page (`web/`).
The HTTP contract lives in [`docs/openapi.yaml`](docs/openapi.yaml) and is served at
`GET /openapi.yaml`; it is the only machine-read contract file. This README is the single central
document for architecture, operations, rules, decisions, and open work.

The desktop cashier is a separate repo: [`../tunaique-app`](../tunaique-app) (Vue 3 + Tauri v2 +
Pinia; formerly a React plan — the code is Vue 3).

## Status

Implemented: schema/migrations/sqlc, auth (register, login, refresh rotation, logout, me,
password reset), stores and memberships/RBAC, health/readiness/metrics/signed media, desktop
updater manifest, categories/units, products/stock ledger/idempotent stock adjust, XLSX export and
import with per-row report, product images, checkout (single transaction, locked products),
settings, business-date resolution, offline invoice blocks, void/refund, transaction list/export,
receipt JSON/HTML (PDF deferred), reports (dashboard, trend, profit, payments, expenses, top
products, cashier/device, inventory, multi-store), licensing (trial, offline perpetual, online
subscription, seats, Ed25519 claims, activation keys), sync device registration/listing and delta
feed, Super Admin tenant/licence console API, trial onboarding, and the Vue web portal.

Not built yet: Customers CRUD (`/customers`, four endpoints), full offline sync (only outbox
push + catalogue/settings snapshot pull), `/reports/export` for profit/expenses, Phase E
production hardening (rollout feature flags), and mail transport for password reset (answers `501`
when `RESEND_API_KEY` is unset).

| Area | State |
| --- | --- |
| Schema (27 tables, migrations up/down, embedded) | done |
| sqlc queries + generated code (`dbgen/` committed) | done |
| Auth + RBAC matrix pinned in `internal/domain/auth_test.go` | done |
| Licensing, seats, signed offline claims, single-use keys | done; never blocks a sale |
| Reports phases A–D | done |
| Sync device registration/listing + delta feed | done (scoped, see Not built) |
| Web portal + landing (Vue 3 SSG + SPA) | done |
| Customers CRUD | not built |
| Expenses API | implemented server-side; web console gaps tracked below |

## Running it

```bash
cp .env.example .env          # then edit JWT_SECRET
docker compose up --build     # postgres 18 + api on :8080
make seed                     # demo store, four users, two terminals
```

Local Go, no Docker:

```bash
createdb senjapos             # any PostgreSQL 16+
export POSTGRES_USER=pos POSTGRES_PASSWORD=pos POSTGRES_DB=senjapos
make migrate-up
make seed
make run
```

Log in: `POST /api/v1/auth/login` with `{"username":"senja.owner","password":"senja1234"}`.
Seeded accounts: `senja.owner`, `senja.admin`, `senja.kasir`, `senja.kasir2` (password
`senja1234`). Super admin: `go run ./cmd/superadmin -username <handle> -grant|-revoke` (applies on
next login; deliberately no HTTP route grants it).

## Layout

```
cmd/api          wiring, embedded migrations, graceful shutdown
cmd/grantlicense CLI to grant a store licence directly
cmd/licensekey   CLI to generate Ed25519 licence signing keys
cmd/migrate      explicit up/down/version
cmd/seed         demo data (never transactions: sales must go through checkout)
cmd/superadmin   CLI to grant/revoke super_admin flag on a user
db/migrations    0001_init.up.sql / .down.sql onward
db/queries       sqlc queries, one file per domain
docs/openapi.yaml HTTP contract (only retained doc file)
web/             Tunaique web portal & landing page (Vue 3 + Vite+ + shadcn-vue)
internal/
  adapter/http         Gin router, middleware, DTOs, handlers, problem+json
  adapter/postgres     sqlc-backed repositories
  domain               entities, error sentinels, RBAC (no http, no pgx)
  usecase              business logic (no http types)
  repository           interfaces consumed by usecases
  platform/            db, logger, storage, httpx, email, license, midtrans, openfacts
  pkg/                 money, invoice, validation
  architecture/        import-layering + openapi parity tests
```

Dependency direction: `http handler → usecase → repository interface → postgres → PostgreSQL`.

## Commands

| Target | What it does |
| --- | --- |
| `make setup` | one-time: tools, hooks, web install, `.env`, modules |
| `make generate` / `make verify-sqlc` | regenerate sqlc `dbgen/` / fail if stale |
| `make migrate-up` / `-down` / `-status` | migrations |
| `make run` / `make seed` | start API / seed demo data |
| `make test` | unit only, no DB, fast (<2s) |
| `make test-integration` | repositories + HTTP against real PostgreSQL (testcontainers) |
| `make test-all` | unit + integration |
| `make lint` | `go vet` + golangci-lint (fails if missing) |
| `make tools` | install pinned golangci-lint and sqlc |
| `make verify` | `verify-sqlc` + lint + test-all |
| `make cover` | combined coverage, generated sqlc excluded |
| `make build` | binaries into `./bin` |
| `make web-dev` / `make web-mock` | web portal dev / mock mode |
| `make web-check` / `make web-build` | web lint/format, vue-tsc, tests / production SSG build |

Shell export > `.env` > Makefile defaults (binary reads `os.Environ()` only; Makefile includes and
exports `.env`). Defaults: `POSTGRES_USER=pos`, `POSTGRES_PASSWORD=pos`, `POSTGRES_DB=senjapos`,
`JWT_SECRET=dev-only-secret-change-me-please-32-chars`; `JWT_SECRET` ≥ 32 chars,
`BCRYPT_COST` 10–15, `ACCESS_TOKEN_TTL` ≥ 12h. `make hooks` installs a pre-commit hook that runs
fmt, vet, short tests, integration compile check, sqlc freshness, golangci-lint, and web checks.

## Traps

1. Editing `db/queries/*.sql` requires committing regenerated `internal/adapter/postgres/dbgen/`
   (`make generate`); never hand-edit it. Guard: `make verify-sqlc`.
2. Adding a repository method requires updating `internal/repository/tenant_test.go`; it fails in
   both directions (missing scope declaration or stale declaration) and enforces
   `context.Context` first, `error` last.
3. Every store-scoped repository method takes `storeID` and uses it in the query. No
   `FindByID(id)` without it.
4. Never let a float touch money. `internal/pkg/money` is the only arithmetic site; tax rates are
   `int64` basis points (`RateScale = 10_000`); half-up only (`101 × 50% = 51`, `1 × 50% = 1`).
5. Layering is enforced by `internal/architecture/layering_test.go` (not depguard). No
   `*gin.Context`/`net/http`/`pgx` in usecase; no `internal/adapter` imports from domain/usecase/
   repository; HTTP adapter does not import `pgx` or `adapter/postgres`.
6. An audit failure must not roll back an operation that already took money: callers discard it
   (`_ = audit(...)`). Exception: inside the checkout transaction an audit failure aborts the sale.
7. Only `StockRepo.ApplyStockChange` writes `products.stock`; `ProductRepo` has no stock setter and
   PATCH rejects a `stock` field.
8. Business-rule state conflicts are `409` (`StateConflictError`), not 404/500;
   `adapter/postgres/transaction.go` re-translates.
9. `Idempotency-Key`'s endpoint is the route template (`"POST /transactions/checkout"`), never a
   concrete path. Keys are scoped `(store_id, key, endpoint)`; failed operations are not recorded.
10. Route order in `internal/adapter/http/router.go` is load-bearing: register static paths
    (`/products/lookup`, `/low-stock`, `/export`, `/import-template`, `/import`,
    `/transactions/checkout`, `/export`, `/table-orders/stream`) before parameterized ones.

## Rules the code enforces

Each has a test that fails when broken.

- **Money is integer rupiah.** `internal/pkg/money` is the only arithmetic place; rounding is
  half-up; `tax_rate` is basis points rendered as exact `numeric(5,4)` string.
- **Tenancy is in the signature.** `tenant_test.go` enumerates every repository method.
- **Invoices come from a template.** Reset period derived from template; conflicting changes
  return `409 INVOICE_FORMAT_CONFLICT`.
- **Audit entries hold diffs**, never full row snapshots.
- **Uploads are signed and sandboxed.** Media behind short-lived HMAC URL; SVG served as attachment
  with `Content-Security-Policy: sandbox`.
- **One writer of `products.stock`** (`StockRepo.ApplyStockChange`), with
  `stock_movements.stock_after` written from the same projection; ledger invariant tested by
  `TestStockInvariantUnderRandomOperations`.
- **Checkout is one transaction with the lock inside it.** `TxnRepo.Checkout` takes a pure pricing
  function, locks products ascending in SQL, then writes.
- **Money pipeline is pure and shared.** `money.Price` implements the ten steps with no DB, clock,
  or float; `buildCheckoutPlan` wraps it.
- **`business_date` is the store's calendar**, resolved via `ResolveBusinessDate`; never bucket on
  `created_at`.
- **Tax has one knob and rounding is a discount.** `tax_rate = 0` only; `rounding_discount` is
  subtracted after tax; identity
  `total == subtotal - discountAmount + taxAmount - roundingDiscount` asserted over 1,800 combos
  and a SQL CHECK.
- **A 5xx says what went wrong in the log**; response stays masked.
- **Transactions are append-only**; void/refund post new movements.
- Error mapping: `ErrNotFound` 404 / `StateConflictError` 409 / `ErrUnauthorized` 401 /
  `ErrForbidden` 403 / DTO validation 422 / malformed JSON 400, rendered as RFC 7807
  `application/problem+json`.

## Decisions that differ from the original PRD

The original PRD prose was retired during the documentation consolidation; these recorded decisions
remain normative alongside `docs/openapi.yaml` and the tests.

| # | PRD | What this repo does | Why |
| - | --- | ------------------- | --- |
| 1 | §5.5.1 clamps oversold stock to 0 | allows negative stock | the clamp breaks the §5.5 invariant that §11.5 tests; §5.5, §7.7 and §15.1 all say allow negative |
| 2 | `transactions` has no `device_id` | column added | §6.7's Z-report filters by it, so without it the variance is uncomputable |
| 3 | 22 tables | 23, adding `transaction_refunds` | §6.2 needs a per-refund record; without one, partial refunds and `adjustments[]` cannot exist |
| 4 | `cash_sessions.device_id` nullable | `NOT NULL` | the `UNIQUE (store_id, device_id) WHERE status='open'` index is a no-op with NULLs |
| 5 | §6.5 rejects business dates older than 90 days | 365 days | a 90-day hard reject silently caps offline duration, contradicting the §7.12 / §15.3 "no protocol cap" decision |
| 6 | §9.11 says invoice blocks are `1–500` | 100–5000, default 1000 | §7.3 and the table CHECK constraint both say 100–5000 |
| 7 | §7.4.1 offers three cursor-safety mechanisms | one time-based grace window (`SYNC_FEED_GRACE`, 60s) | the `server_seq <= since + lag` form is dimensionally wrong, and a lag in sequence numbers is not a lag |
| 8 | `GET /settings` returns four groups | five, adding `offline` | §5.4 defines `offline.*` keys but §9.9 omits them from the response |
| 9 | §9.13 / §9.14 list `page=` for shifts and audit logs | keyset pagination | §8.4 states offset pagination on an append-only, time-ordered table is a correctness bug |
| 10 | §9.5 checkout accepts `tax_enabled?` | ignored; the store's setting wins | a client could otherwise turn off tax on its own sale |
| 11 | §9 has no media endpoint | `GET /media/*path`, signed | §5.4 stores relative keys but defines no way to fetch them, and `<img>` cannot send a bearer token |
| 12 | §14.12 commits oapi-codegen output | hand-written handlers, spec validated in CI | 99 operations of generated server stubs is ceremony with no benefit while the handler shapes are still moving |
| 13 | §5.1 lists `RoundTo(1249, 100) = 1000` | 1200 | the normative formula in the same section gives 1200, and half-up agrees; the table entry is a typo |
| 14 | §9 defines no product-image endpoint | `POST /products/:id/image` added | §1.1 lists image upload as a required capability and products carry `image_url`; without the route the UI cannot photograph a product |
| 15 | §8.5.1 implies idempotency records are found by `(key, endpoint)` | also scoped by `store_id` | `(key, endpoint)` is globally unique, so a tenant presenting another tenant's key would have received that tenant's stored response body |
| 16 | §6.1 step 4 answers 409 for an over-cap discount, but §8.3 has no matching code | 409 with code `BIZ_RULE_VIOLATION` | the status follows §6.1 and the code follows §8.3; §8.3 lists `BIZ_RULE_VIOLATION` as a 422, so the status and the code disagree in the PRD itself |
| 17 | §6.1 step 8 rounds the total with no floor | rounding is skipped below one step, and never lands under the pre-tax amount | rounding a 60-rupiah sale to 100 charges 33 extra and distorts the tax from 7 to 40; rounding a 145-rupiah sale down to 100 undercharges by 45 |
| 18 | §9.7 offers `format=json\|html\|pdf` on the receipt | json and html served; pdf returns `501 NOT_IMPLEMENTED` | §3 defers server-side PDF to v1.1; returning a 200 with a broken file would be worse than saying so |
| 19 | §6.1 step 8 rounds the total and re-derives tax from it | tax is exact; the round-down is an explicit `rounding_discount` line | re-deriving tax means the tax figure is fitted to the total, which distorts it (a 60-rupiah sale charged 100 turned 7 rupiah of tax into 40). Modelling rounding as a discount leaves the tax exact and the receipt identity trivial |
| 20 | §5.4 has `tax_enabled` and `tax_rate` | `tax_rate` only; `0` means no tax | two knobs for one decision is how a store ends up believing tax is off while charging it. Dropped the column in migration `0002` |
| 21 | §9.1 specifies a forgot-password flow | `202` via Resend (`501` when `RESEND_API_KEY` is unset) | Supports optional `locale` (`id`/`en`). Still answers `501` when no mail transport is configured instead of faking a `202`. `dev/reset-link` remains outside production |
| 22 | §9.5 requires `note` on `POST /products/:id/stock-adjust` | `note` is optional | keeps quick stock counts and adjustments low-friction; the movement ledger still records who, when, `type`, and `qty_delta` |

Also resolved: the permission matrix was derived from each endpoint's Auth column and pinned in
`internal/domain/auth_test.go`; transaction export is one row per line item with header money
repeated (columns live in `internal/usecase/txnexport.go`).

## Licensing model

- **Offline (perpetual)**: single store/terminal, `mode: "offline"`, `expiresAt: null`, local-only
  data, manual JSON backup; outbox sync queue disabled; invoices use
  `OFF-<deviceId>-<YYYYMMDD>-<seq>`.
- **Online (subscription)**: multi-terminal sync to cloud, real-time owner reporting, automatic
  cloud backup; sales keep working during ISP outages and sync later.
- **"Offline is the floor"**: when an online subscription lapses, the register is never locked.
  Cashier sales continue locally; management features pause and the licence enters grace/lock per
  policy. The licence lock is client-enforced (see Known limits).
- **Upgrade offline → online**: super-admin changes the store licence to online with a seat quota;
  client picks it up on next licence refresh/login. Historical offline sales stay `local` (not
  bulk-uploaded); products/catalog move via backup/restore.
- API: `GET /license/status` carries `mode` and `accessStatus` (`scheduled` vs published `grace`
  for a not-yet-started licence); owner-only redeem/revoke; super-admin activate and single-use
  `POST /license/keys`; Ed25519 claims signed by `licensekey`.

## Web portal

Vue 3 + Vite+ (`vp`) + Tailwind v4 + `shadcn-vue` + Pinia + Vue Router + `vite-ssg`; static
prerendering for public SEO routes, SPA for authenticated console routes. Three surfaces with
strict visibility boundaries:

| Surface | Routes | Indexing | Roles |
| --- | --- | --- | --- |
| Marketing landing | `/`, `/pricing`, `/download`, `/signup`, `/help` | index, follow | anonymous |
| Owner login/picker | `/login` | noindex | owner, admin |
| Owner console | `/app/*` | noindex | owner, admin (+ super_admin read-only audit) |
| Hidden Super Admin login/console | `/internal/ops/login`, `/internal/ops/*` (or `ops.tunaique.app`) | noindex, nofollow, noarchive | super_admin; zero links from public/owner UI |

- **Design:** web uses a warm paper + emerald ledger palette (`--background: oklch(0.982 0.004 80)`,
  `--primary: oklch(0.46 0.11 165)`), Inter + JetBrains Mono, `tabular-nums` on money; marketing
  dial `ENERGY 2 / RHYTHM 2 / MOTION 2` (editorial, bento, hairline borders, restrained motion);
  consoles dial `1/1/1` like the desktop till. No neon mesh/purple SaaS gradients/stock photos.
  Tokens live in `web/src/assets/main.css`.
- **UI rules:** every data view has loading/error/empty/success states; WCAG 2.2 AA; dialogs/sheets
  always title + description; use `useId()` for form ids; semantic tokens (`bg-primary`, etc.) not
  raw hex; `size-*` for squares, `gap-*` not `space-x/y`.
- **API:** request/response strictly `lowerCamelCase`, every store-scoped call sends `X-Store-Id`,
  branch on problem `code` not HTTP status.
- **Portal security:** tenant privacy in audit mode (masks tenant financials/HPP per RBAC),
  browser-safe refresh via `HttpOnly tunaique_refresh` + double-submit `tunaique_csrf` /
  `X-CSRF-Token`, hidden super-admin is obscurity *plus* server-side `is_super_admin` claim check.

## Engineering backlog

- **Coverage:** ~82% combined (83.4% excluding `dbgen`). Keep a ratchet (fail on drop, don't chase a
  number); future fault-injection tests are most valuable around partial writes (register,
  provision, checkout, seat release).
- **Known caveats:** top-products revenue is pre-discount while profit is post-discount until a
  discount-allocation rule exists; `itemsSold` does not net refunds; device list uses `stale:true`
  while admin directory uses `never` for the same state; multi-store "today" uses `stores[0]`
  timezone; CLI grants audit without actor id.
- **Security/ops:** production `CORS_ALLOWED_ORIGINS` must include the portal origin; updater
  `/updates/*` and signed `/media/*` are public by design (consider a per-IP rate limit on
  `/updates/files/*`); password recovery stays `501` without mail transport; rollout feature flags
  still pending.
- **Tests worth adding:** concurrency races (parallel trial creation, two redemptions of one key),
  golden files for XLSX/CSV column order, smoke tests for `cmd/*`.
- **Coverage gaps in `cmd/*` and thin handler branches** are noted in git history, not tracked
  separately here.

## Known limits

- Licence lock and offline mode are client-enforced; the server enforces roles and licence state
  but cannot stop a modified client. It protects honest shops and staff, not vendor revenue.
- Offline sync is intentionally scoped down: outbox push + catalogue/settings snapshot pull; no
  two-way collaboration, cursor-safety grace windows, or conflict feed. Oversell replay
  (`offlineSync: true`) records the sale with `sync_warning = 'oversell'` instead of discarding it.
- `storage.Storage` has one implementation (LocalDisk); env fields that were tunable but unread
  were deleted (`MAX_SYNC_OPS`, `REPORT_RATE_LIMIT`, `S3_*`, `INVOICE_BLOCK_SIZE*`, etc.). QRIS,
  expenses, customers tables, invoice blocks, billing, table orders are all active.
