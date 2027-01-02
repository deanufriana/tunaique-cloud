// Package postgres implements repository interfaces via sqlc (§4.1).
package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"

	"tunaique-cloud/internal/adapter/postgres/dbgen"
	"tunaique-cloud/internal/platform/db"
	"tunaique-cloud/internal/repository"
)

// Aliases keep the mappers in convert.go readable.
type (
	dbgenStore  = dbgen.Store
	dbgenUser   = dbgen.User
	dbgenMember = dbgen.StoreMember
	dbgenDevice = dbgen.Device
)

type DB struct {
	pool  *db.Pool
	repos repository.Repository
}

func New(pool *db.Pool) *DB {
	repos := NewRepos(pool)
	repos.Txn = newTxnRepo(pool, dbgen.New(pool)) // pool-backed so Checkout owns its tx
	return &DB{pool: pool, repos: repos}
}

func (d *DB) Repository() repository.Repository { return d.repos }

// InTx retries serialisation failures and deadlocks (§5.5.2).
func (d *DB) InTx(ctx context.Context, fn func(ctx context.Context, repos repository.Repository) error) error {
	return db.RetryTx(ctx, d.pool, func(tx pgx.Tx) error {
		return fn(ctx, NewRepos(tx))
	})
}

func NewRepos(q db.Querier) repository.Repository {
	queries := dbgen.New(q)
	return repository.Repository{
		Store:   &storeRepo{q: queries},
		User:    &userRepo{q: queries},
		Member:  &memberRepo{q: queries},
		Device:  &deviceRepo{q: queries},
		Token:   &tokenRepo{q: queries},
		Audit:   &auditRepo{q: queries},
		Setting: &settingRepo{q: queries},
		Catalog: &catalogRepo{q: queries},

		Category:        &categoryRepo{q: queries},
		Unit:            &unitRepo{q: queries},
		ExpenseCategory: &expenseCategoryRepo{q: queries},
		Expense:         &expenseRepo{q: queries},
		Sync:            &syncRepo{q: queries},
		Product:         &productRepo{q: queries},
		Stock:           &stockRepo{q: queries},
		Idempotency:     &idempotencyRepo{q: queries},
		License:         &licenseRepo{q: queries},
		Admin:           &adminRepo{q: queries},
		Report:          &reportRepo{q: queries},
		NumberBlock:     &numberBlockRepo{q: queries},
		DiningTable:     &diningTableRepo{q: queries},
		TableOrder:      &tableOrderRepo{q: queries},
		Billing:         &billingRepo{q: queries},
		Txn:             newTxnRepo(nil, queries), // nil pool forbids Checkout inside an outer tx
	}
}

var _ repository.TxManager = (*DB)(nil)

func (d *DB) MemberRoleLookup() *memberRepo { return d.repos.Member.(*memberRepo) }
