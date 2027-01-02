// Package userpg keeps user stores of document 28 in a PostgreSQL database. One database holds the stores of many users.
// The operations are in backend/core/user.
//
// The tables are in the schema aavanam_user, and no statement of the package pg reads or changes them. Thus a user store
// and a store of the base profile are separate, also in one database (USR-ISO-3).
//
// Each write transaction locks the row of its store before its first read. Thus the operations of one store have one
// serial order, also from different processes (USR-PRF-8), and a write of one store does not wait for a different store. A
// grant is in this row. It loses the writer role only at its release or at the end of its life: a connection that ends does
// not end the grant (USR-WRT-5). Each process must have a clock that agrees with the other clocks, or one `life` can end
// early.
//
// An erase removes the content from each row that this package reads (USR-ERS-3). PostgreSQL can keep the earlier bytes of
// a row in its files until it uses the space again, in its write-ahead log and in each backup. The operator has the duties
// of docs/how-to/back-up-and-restore.md, section "User stores", and CleanUp does a part of them. This package cannot see the end of this cleanup, so the
// field `cleanup` stays `pending` after the first erase of a store (USR-SEA-10).
//
// A name, a key and each other string of a request is in a `bytea` column, because a PostgreSQL `text` value cannot have
// U+0000. Each index uses the SHA-256 digest of such a string, because an entry of an index has a size limit.
package userpg

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/user"
)

// migrations has the schema changes in order. A change never edits an earlier entry: a new change is a new entry.
var migrations = []string{`
CREATE TABLE aavanam_user.stores (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name bytea NOT NULL,
    store_id bytea NOT NULL,
    generation bigint NOT NULL,
    generation_id bytea NOT NULL,
    sequence bigint NOT NULL,
    last_number bigint NOT NULL,
    writer bytea,
    writer_start double precision,
    writer_life bigint
);
CREATE UNIQUE INDEX stores_name ON aavanam_user.stores ((sha256(name)));
CREATE TABLE aavanam_user.revisions (
    store bigint NOT NULL REFERENCES aavanam_user.stores ON DELETE CASCADE,
    key bytea NOT NULL,
    revision bigint NOT NULL,
    state text NOT NULL,
    type bytea,
    value bytea,
    sources bytea,
    request bytea
);
CREATE UNIQUE INDEX revisions_key ON aavanam_user.revisions (store, (sha256(key)), revision);
CREATE TABLE aavanam_user.requests (
    store bigint NOT NULL REFERENCES aavanam_user.stores ON DELETE CASCADE,
    request bytea NOT NULL,
    number bigint,
    state text NOT NULL,
    intent_type bytea,
    input bytea,
    affects bytea,
    intent_sources bytea,
    type bytea,
    decision bytea,
    sources bytea,
    writes bytea,
    erases bytea,
    sequence bigint,
    generation bytea
);
CREATE UNIQUE INDEX requests_request ON aavanam_user.requests (store, (sha256(request)));
CREATE UNIQUE INDEX requests_number ON aavanam_user.requests (store, number);
CREATE TABLE aavanam_user.erases (
    store bigint NOT NULL REFERENCES aavanam_user.stores ON DELETE CASCADE,
    sequence bigint NOT NULL,
    position bigint NOT NULL,
    key bytea NOT NULL,
    revision bigint NOT NULL,
    generation bytea NOT NULL,
    PRIMARY KEY (store, sequence, position)
);
`, `
ALTER TABLE aavanam_user.stores ADD COLUMN superseded bigint, ADD COLUMN superseded_id bytea;
`}

// migrationLock is the key of the advisory lock that one migration run has.
const migrationLock = 0x61617661_6e616d10

// rollbackTime is the time that the rollback of a failed transaction can use.
const rollbackTime = 5 * time.Second

var (
	// ErrNoStore tells that the database has no user store with the name.
	ErrNoStore = errors.New("the database has no user store with this name")
	// ErrStoreExists tells that the database has a user store with the name.
	ErrStoreExists = errors.New("the database has a user store with this name")
)

// Database is a PostgreSQL database with user stores.
type Database struct{ pool *pgxpool.Pool }

// Open connects to the database of a DSN, checks that it answers and applies the schema changes. An error does not have the
// DSN, because a DSN can have a password.
func Open(ctx context.Context, dsn string) (*Database, error) {
	if dsn == "" {
		return nil, errors.New("the PostgreSQL storage needs a DSN")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, errors.New("the PostgreSQL configuration is not valid")
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, errors.New("PostgreSQL does not answer: " + err.Error())
	}
	if err := migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &Database{pool: pool}, nil
}

// Close closes the connections of the database.
func (d *Database) Close() { d.pool.Close() }

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(migrationLock)); err != nil {
			return err
		}
		// The simple protocol sends many statements in one message.
		if _, err := tx.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS aavanam_user;
			CREATE TABLE IF NOT EXISTS aavanam_user.schema_migrations (version integer PRIMARY KEY, applied timestamptz NOT NULL DEFAULT now())`,
			pgx.QueryExecModeSimpleProtocol); err != nil {
			return err
		}
		var applied int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM aavanam_user.schema_migrations`).Scan(&applied); err != nil {
			return err
		}
		if applied > len(migrations) {
			return fmt.Errorf("the user stores have schema version %d, and this program knows %d", applied, len(migrations))
		}
		for n := applied; n < len(migrations); n++ {
			if _, err := tx.Exec(ctx, migrations[n], pgx.QueryExecModeSimpleProtocol); err != nil {
				return fmt.Errorf("schema change %d of the user stores: %w", n+1, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO aavanam_user.schema_migrations (version) VALUES ($1)`, n+1); err != nil {
				return err
			}
		}
		return nil
	})
}

// Store is the storage of one user store.
type Store struct {
	pool *pgxpool.Pool
	id   int64 // the row in aavanam_user.stores
}

var _ user.Storage = (*Store)(nil)

// Create makes a new user store. The name is a name of the application for the store, as a path is for a store in a file.
// It is not a part of the store, and an erase does not remove it. Thus it must not have a personal value (USR-ERS-9). A
// name that the database has gives ErrStoreExists.
func (d *Database) Create(ctx context.Context, name string) (*Store, error) {
	if name == "" {
		return nil, errors.New("a user store needs a name")
	}
	h := user.NewHead()
	s := &Store{pool: d.pool}
	err := d.pool.QueryRow(ctx, `INSERT INTO aavanam_user.stores (name, store_id, generation, generation_id, sequence, last_number)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT ((sha256(name))) DO NOTHING RETURNING id`,
		[]byte(name), []byte(h.StoreID), h.Generation.Number, []byte(h.Generation.ID), h.Sequence, h.LastNumber).Scan(&s.id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrStoreExists
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Store finds the user store with a name. If there is none, the error is ErrNoStore.
func (d *Database) Store(ctx context.Context, name string) (*Store, error) {
	s := &Store{pool: d.pool}
	err := d.pool.QueryRow(ctx, `SELECT id FROM aavanam_user.stores WHERE sha256(name) = sha256($1) AND name = $1`, []byte(name)).Scan(&s.id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoStore
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Delete removes the user store with a name and each row of it. The application owns this decision, as it owns a delete of
// the file of a store. The delete waits for an update of the store. If there is no store, the error is ErrNoStore.
func (d *Database) Delete(ctx context.Context, name string) error {
	done, err := d.pool.Exec(ctx, `DELETE FROM aavanam_user.stores WHERE sha256(name) = sha256($1) AND name = $1`, []byte(name))
	if err == nil && done.RowsAffected() == 0 {
		err = ErrNoStore
	}
	return err
}

// Fingerprint returns a digest of the full logical state. The writer role is not a part of it (USR-ID-3).
func (s *Store) Fingerprint() string {
	digest := sha256.New()
	s.View(context.Background(), func(t user.Tx) {
		for _, query := range []string{
			`SELECT store_id, generation, generation_id, sequence, last_number, superseded, superseded_id FROM aavanam_user.stores WHERE id = $1`,
			`SELECT key, revision, state, type, value, sources, request FROM aavanam_user.revisions WHERE store = $1 ORDER BY key, revision`,
			`SELECT request, number, state, intent_type, input, affects, intent_sources, type, decision, sources, writes, erases, sequence,
				generation FROM aavanam_user.requests WHERE store = $1 ORDER BY request`,
			`SELECT sequence, position, key, revision, generation FROM aavanam_user.erases WHERE store = $1 ORDER BY sequence, position`} {
			t.(*tx).each(func(rows pgx.Rows) error {
				values, err := rows.Values()
				if err == nil {
					fmt.Fprintf(digest, "%#v\n", values)
				}
				return err
			}, query, s.id)
		}
	})
	return hex.EncodeToString(digest.Sum(nil))
}

// View runs f on one snapshot of the database.
func (s *Store) View(ctx context.Context, f func(user.Tx)) {
	s.run(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, f)
}

// Update runs f in a transaction that has the lock of the store from its start. The level is explicit: after the lock, each
// read gives the state of the last transaction that had it. A transaction at a higher level does not see this state.
func (s *Store) Update(ctx context.Context, f func(user.Tx)) {
	s.run(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(t user.Tx) {
		if one := 0; !t.(*tx).row([]any{&one}, `SELECT 1 FROM aavanam_user.stores WHERE id = $1 FOR UPDATE`, s.id) {
			ops.Raise(ErrNoStore)
		}
		f(t)
	})
}

func (s *Store) run(ctx context.Context, options pgx.TxOptions, f func(user.Tx)) {
	t, err := s.pool.BeginTx(ctx, options)
	raise(err)
	committed := false
	defer func() {
		if !committed { // the context of the call can be at its deadline, so the rollback has its own
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTime)
			defer cancel()
			_ = t.Rollback(last)
		}
	}()
	f(&tx{ctx: ctx, q: t, store: s.id})
	raise(t.Commit(ctx))
	committed = true
}

func raise(err error) {
	if err != nil {
		ops.Raise(err)
	}
}

// tx is one transaction on one store. Each statement names the store.
type tx struct {
	ctx   context.Context
	q     pgx.Tx
	store int64
}

func (t *tx) exec(sql string, args ...any) {
	_, err := t.q.Exec(t.ctx, sql, args...)
	raise(err)
}

// row scans one row. It returns false if the query gives no row.
func (t *tx) row(to []any, sql string, args ...any) bool {
	err := t.q.QueryRow(t.ctx, sql, args...).Scan(to...)
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	raise(err)
	return true
}

// each calls f for each row.
func (t *tx) each(f func(rows pgx.Rows) error, sql string, args ...any) {
	rows, err := t.q.Query(t.ctx, sql, args...)
	raise(err)
	defer rows.Close()
	for rows.Next() {
		raise(f(rows))
	}
	raise(rows.Err())
}

// Cleanup is `pending` if the store has an erase: see the package comment.
func (t *tx) Cleanup() string {
	var erased bool
	t.row([]any{&erased}, `SELECT EXISTS (SELECT 1 FROM aavanam_user.erases WHERE store = $1)`, t.store)
	if erased {
		return user.Pending
	}
	return user.Complete
}

func (t *tx) Head() user.Head {
	var h user.Head
	var id, generation, writer, newerID []byte
	var newer *int64
	var start *float64
	var life *int64
	if !t.row([]any{&id, &h.Generation.Number, &generation, &h.Sequence, &h.LastNumber, &writer, &start, &life, &newer, &newerID},
		`SELECT store_id, generation, generation_id, sequence, last_number, writer, writer_start, writer_life, superseded, superseded_id FROM aavanam_user.stores
		WHERE id = $1`, t.store) {
		ops.Raise(ErrNoStore)
	}
	h.StoreID, h.Generation.ID = string(id), string(generation)
	if writer != nil {
		h.Writer, h.Start, h.Life = string(writer), *start, *life
	}
	if newer != nil {
		h.Superseded = user.Generation{Number: *newer, ID: string(newerID)} // USR-WRT-7
	}
	return h
}

func (t *tx) SetHead(h user.Head) {
	held, newer := h.Writer != "", h.Superseded.Number != 0
	t.exec(`UPDATE aavanam_user.stores SET store_id = $2, generation = $3, generation_id = $4, sequence = $5, last_number = $6, writer = $7,
		writer_start = $8, writer_life = $9, superseded = $10, superseded_id = $11 WHERE id = $1`, t.store, []byte(h.StoreID), h.Generation.Number, []byte(h.Generation.ID),
		h.Sequence, h.LastNumber, when(held, []byte(h.Writer)), when(held, h.Start), when(held, h.Life),
		when(newer, h.Superseded.Number), when(newer, []byte(h.Superseded.ID)))
}

// when returns the value, or NULL if the object does not have it.
func when(has bool, value any) any {
	if has {
		return value
	}
	return nil
}

// The revisions

const revisionColumns = `SELECT r.key, r.revision, r.state, r.type, r.value, r.sources, r.request FROM aavanam_user.revisions r WHERE r.store = $1`

func revisionOf(row pgx.Row) (user.Revision, error) {
	var r user.Revision
	var key, kind, sources, request []byte
	err := row.Scan(&key, &r.Number, &r.State, &kind, &r.Value, &sources, &request)
	r.Key, r.Type, r.Sources, r.Request = string(key), string(kind), user.DecodeSources(string(sources)), string(request)
	return r, err
}

func (t *tx) Current(key string) int64 {
	var number int64
	t.row([]any{&number}, `SELECT coalesce(max(revision), 0) FROM aavanam_user.revisions WHERE store = $1 AND sha256(key) = sha256($2) AND key = $2`,
		t.store, []byte(key))
	return number
}

func (t *tx) revisions(sql string, args ...any) []user.Revision {
	var out []user.Revision
	t.each(func(rows pgx.Rows) error {
		r, err := revisionOf(rows)
		out = append(out, r)
		return err
	}, revisionColumns+sql, append([]any{t.store}, args...)...)
	return out
}

func (t *tx) Revision(key string, number int64) (user.Revision, bool) {
	found := t.revisions(` AND sha256(r.key) = sha256($2) AND r.key = $2 AND r.revision = $3`, []byte(key), number)
	if len(found) == 0 {
		return user.Revision{}, false
	}
	return found[0], true
}

func (t *tx) List(prefix, after string, most int64) []user.Revision {
	return t.revisions(` AND r.key > $2 AND substring(r.key FROM 1 FOR $4) = $3 AND NOT EXISTS (SELECT 1 FROM aavanam_user.revisions n
		WHERE n.store = r.store AND sha256(n.key) = sha256(r.key) AND n.key = r.key AND n.revision > r.revision)
		ORDER BY r.key LIMIT $5`, []byte(after), []byte(prefix), len(prefix), limit(most))
}

// limit returns NULL, which is no limit, for a negative number.
func limit(most int64) *int64 {
	if most < 0 {
		return nil
	}
	return &most
}

func (t *tx) PutRevision(r user.Revision) {
	live := r.State != user.Erased
	t.exec(`INSERT INTO aavanam_user.revisions (store, key, revision, state, type, value, sources, request) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (store, (sha256(key)), revision) DO UPDATE SET state = excluded.state, type = excluded.type, value = excluded.value,
		sources = excluded.sources, request = excluded.request`, t.store, []byte(r.Key), r.Number, r.State, when(live, []byte(r.Type)),
		when(live, r.Value), when(live, []byte(user.EncodeSources(r.Sources))), when(live, []byte(r.Request)))
}

// The requests

const requestColumns = `SELECT request, number, state, intent_type, input, affects, intent_sources, type, decision, sources, writes, erases,
	sequence, generation FROM aavanam_user.requests WHERE store = $1`

func requestOf(row pgx.Row) (user.Request, error) {
	var r user.Request
	var i user.Intent
	var x user.Receipt
	var number, sequence *int64
	var key, intentType, affects, intentSources, kind, sources, writes, erases, generation []byte
	err := row.Scan(&key, &number, &r.State, &intentType, &i.Input, &affects, &intentSources, &kind, &x.Decision, &sources, &writes, &erases,
		&sequence, &generation)
	r.Key = string(key)
	if number != nil {
		r.Number = *number
	}
	if intentType != nil {
		i.Type, i.Affects, i.Sources = string(intentType), user.DecodeTexts(string(affects)), user.DecodeSources(string(intentSources))
		r.Intent = &i
	}
	if kind != nil {
		x.Type, x.Sources, x.Sequence = string(kind), user.DecodeSources(string(sources)), *sequence
		x.Writes, x.Erases = user.DecodeChanges(string(writes)), user.DecodeChanges(string(erases))
		x.Generation = user.DecodeGeneration(string(generation))
		r.Receipt = &x
	}
	return r, err
}

func (t *tx) requests(sql string, args ...any) []user.Request {
	var out []user.Request
	t.each(func(rows pgx.Rows) error {
		r, err := requestOf(rows)
		out = append(out, r)
		return err
	}, requestColumns+sql, append([]any{t.store}, args...)...)
	return out
}

func (t *tx) request(sql string, value any) (user.Request, bool) {
	found := t.requests(sql, value)
	if len(found) == 0 {
		return user.Request{}, false
	}
	return found[0], true
}

func (t *tx) Request(key string) (user.Request, bool) {
	return t.request(` AND sha256(request) = sha256($2) AND request = $2`, []byte(key))
}

func (t *tx) RequestNumber(number int64) (user.Request, bool) {
	return t.request(` AND number = $2`, number)
}

func (t *tx) Requests(states []string, after, most int64) []user.Request {
	return t.requests(` AND number > $2 AND state = ANY($3) ORDER BY number LIMIT $4`, after, states, limit(most))
}

func (t *tx) PutRequest(r user.Request) {
	var i user.Intent
	var x user.Receipt
	if r.Intent != nil {
		i = *r.Intent
	}
	if r.Receipt != nil {
		x = *r.Receipt
	}
	asked, decided := r.Intent != nil, r.Receipt != nil
	columns := []string{"number", "state", "intent_type", "input", "affects", "intent_sources", "type", "decision", "sources", "writes", "erases",
		"sequence", "generation"}
	set := make([]string, len(columns))
	for n, c := range columns {
		set[n] = c + " = excluded." + c
	}
	t.exec(`INSERT INTO aavanam_user.requests (store, request, `+strings.Join(columns, ", ")+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		ON CONFLICT (store, (sha256(request))) DO UPDATE SET `+strings.Join(set, ", "),
		t.store, []byte(r.Key), when(r.Number != 0, r.Number), r.State, when(asked, []byte(i.Type)), when(asked, i.Input),
		when(asked, []byte(user.EncodeTexts(i.Affects))), when(asked, []byte(user.EncodeSources(i.Sources))), when(decided, []byte(x.Type)),
		when(decided, x.Decision), when(decided, []byte(user.EncodeSources(x.Sources))), when(decided, []byte(user.EncodeChanges(x.Writes))),
		when(decided, []byte(user.EncodeChanges(x.Erases))), when(decided, x.Sequence), when(decided, []byte(user.EncodeGeneration(x.Generation))))
}

// The erase

func (t *tx) Erases(after int64) []user.Erase {
	var out []user.Erase
	t.each(func(rows pgx.Rows) error {
		var e user.Erase
		var key, generation []byte
		err := rows.Scan(&e.Sequence, &e.Position, &key, &e.Revision, &generation)
		e.Key, e.Generation = string(key), user.DecodeGeneration(string(generation))
		out = append(out, e)
		return err
	}, `SELECT sequence, position, key, revision, generation FROM aavanam_user.erases WHERE store = $1 AND sequence > $2 ORDER BY sequence, position`,
		t.store, after)
	return out
}

func (t *tx) AddErase(e user.Erase) {
	t.exec(`INSERT INTO aavanam_user.erases (store, sequence, position, key, revision, generation) VALUES ($1, $2, $3, $4, $5, $6)`,
		t.store, e.Sequence, e.Position, []byte(e.Key), e.Revision, []byte(user.EncodeGeneration(e.Generation)))
}

func (t *tx) Each(revision func(user.Revision), request func(user.Request)) {
	t.each(func(rows pgx.Rows) error {
		r, err := revisionOf(rows)
		if err == nil {
			revision(r)
		}
		return err
	}, revisionColumns+` ORDER BY r.key, r.revision`, t.store) // PostgreSQL compares the bytes of a `bytea` column
	t.each(func(rows pgx.Rows) error {
		r, err := requestOf(rows)
		if err == nil {
			request(r)
		}
		return err
	}, requestColumns+` ORDER BY request`, t.store)
}

func (t *tx) LiveLinks(revision func(user.Revision), request func(user.Request)) {
	t.each(func(rows pgx.Rows) error {
		r := user.Revision{State: user.Live}
		var key, sources, by []byte
		err := rows.Scan(&key, &r.Number, &sources, &by)
		r.Key, r.Sources, r.Request = string(key), user.DecodeSources(string(sources)), string(by)
		revision(r)
		return err
	}, `SELECT key, revision, sources, request FROM aavanam_user.revisions WHERE store = $1 AND state = 'live'`, t.store)
	t.each(func(rows pgx.Rows) error {
		var r user.Request
		var key, affects, intentSources, sources, writes []byte
		err := rows.Scan(&key, &r.State, &affects, &intentSources, &sources, &writes)
		r.Key = string(key)
		if affects != nil {
			r.Intent = &user.Intent{Affects: user.DecodeTexts(string(affects)), Sources: user.DecodeSources(string(intentSources))}
		}
		if sources != nil {
			r.Receipt = &user.Receipt{Sources: user.DecodeSources(string(sources)), Writes: user.DecodeChanges(string(writes))}
		}
		request(r)
		return err
	}, `SELECT request, state, affects, intent_sources, sources, writes FROM aavanam_user.requests WHERE store = $1 AND state <> 'erased'`, t.store)
}
