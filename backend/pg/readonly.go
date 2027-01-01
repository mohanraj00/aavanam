package pg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// OpenReadOnly connects to the database of a DSN for reads only. It does not apply a schema change. If the
// database does not have the schema version of this program, the open fails. Each transaction of the
// connections is read-only, so the store cannot change the database. An error does not have the DSN, because
// a DSN can have a password.
func OpenReadOnly(ctx context.Context, dsn string) (*Store, error) {
	if dsn == "" {
		return nil, errors.New("the PostgreSQL storage needs a DSN")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("the PostgreSQL configuration is not valid")
	}
	config.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, errors.New("the PostgreSQL configuration is not valid")
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, errors.New("PostgreSQL does not answer: " + err.Error())
	}
	var has bool
	applied := 0
	err = pool.QueryRow(ctx, `SELECT to_regclass('schema_migrations') IS NOT NULL`).Scan(&has)
	if err == nil && has {
		err = pool.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&applied)
	}
	if err == nil && applied != len(migrations) {
		err = fmt.Errorf("the database has schema version %d, and this program knows %d. A read-only open does not change the schema",
			applied, len(migrations))
	}
	if err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

// Snapshot runs fn with a reader of one state of the store. The reader uses one read-only transaction with
// the isolation level REPEATABLE READ, so a write of a different program does not change what fn reads.
// The reader is valid only in fn. A storage fault in fn comes back as the error.
func (s *Store) Snapshot(ctx context.Context, fn func(r ops.Reader)) (err error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	defer func() {
		if p := recover(); p != nil {
			fault, ok := p.(*ops.Fault)
			if !ok {
				panic(p)
			}
			err = fault
		}
	}()
	fn(view{ctx: ctx, q: tx, life: time.Duration(s.life.Load())})
	return nil
}
