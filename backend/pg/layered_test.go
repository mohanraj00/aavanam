package pg

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/storagetest"
)

type countedStorage struct {
	*Store
	count int
}

func (s *countedStorage) Session(ctx context.Context) ops.Session {
	r := s.Store.Session(ctx).(session)
	r.q = countedQueries{r.q, &s.count}
	return r
}

type countedQueries struct {
	querier
	count *int
}

func (q countedQueries) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	*q.count++
	return q.querier.Query(ctx, sql, args...)
}

func (q countedQueries) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	*q.count++
	return q.querier.QueryRow(ctx, sql, args...)
}

func (q countedQueries) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	*q.count++
	return q.querier.Exec(ctx, sql, args...)
}

func TestFirstLayeredReadQueries(t *testing.T) {
	storagetest.LayeredReadQueries(t, func(t *testing.T) storagetest.Backing { return open(t) },
		func(s storagetest.Backing, read func(ops.Storage)) int {
			counted := &countedStorage{Store: s.(*Store)}
			read(counted)
			return counted.count
		})
}
