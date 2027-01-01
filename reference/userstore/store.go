// Package userstore keeps one user store of document 28 in one SQLite file, separate from the files of a device store.
// The operations are in backend/core/user.
//
// A grant loses the writer role only at its release or at the end of its life: this storage does not see the end of a
// holder (USR-WRT-5).
package userstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // the driver

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/user"
)

// form is the `user_version` of the file. A file of a device store has 0 and a file of the Python reference has 28001
// (USR-ISO-3).
const form = 28002

// plain is the marker of the one form of the content that this version has. The application selects the form when it makes
// the store, and it does not change.
const plain = "plain"

var schema = []string{
	`CREATE TABLE store (one INTEGER PRIMARY KEY CHECK (one = 1), store_id TEXT NOT NULL, generation INTEGER NOT NULL,
		generation_id TEXT NOT NULL, sequence INTEGER NOT NULL, last_number INTEGER NOT NULL, writer TEXT, writer_start REAL,
		writer_life INTEGER, content_form TEXT NOT NULL)`,
	`CREATE TABLE revisions (key TEXT NOT NULL, revision INTEGER NOT NULL, state TEXT NOT NULL, type BLOB, value BLOB,
		sources TEXT, request TEXT, PRIMARY KEY (key, revision))`,
	`CREATE TABLE requests (request TEXT PRIMARY KEY, number INTEGER UNIQUE, state TEXT NOT NULL, intent_type BLOB, input BLOB,
		affects TEXT, intent_sources TEXT, type BLOB, decision BLOB, sources TEXT, writes TEXT, erases TEXT, sequence INTEGER,
		generation TEXT)`,
	`CREATE TABLE erases (sequence INTEGER NOT NULL, position INTEGER NOT NULL, key TEXT NOT NULL, revision INTEGER NOT NULL,
		generation TEXT NOT NULL, PRIMARY KEY (sequence, position))`,
}

// ErrWrongStore tells that the file is not a user store of this form (USR-ISO-3).
var ErrWrongStore = errors.New("the file is not a user store of this form")

// ErrKey tells that the key of the call does not agree with the form of the content. This version has only the plain
// form, so each key gives this error. The store does not keep content in the plain form for an application that gives a key.
var ErrKey = errors.New("this version has no user store with a key")

// Options are the options of Create and Open.
type Options struct {
	// Key is the key of the application for a sealed form (#366). A plain store has no key.
	Key []byte
}

// File is the storage of one user store.
type File struct{ db *sql.DB }

var _ user.Storage = (*File)(nil)

// Create makes the file of a new user store and opens it. A file that is there already is an error.
func Create(path string, o Options) (*File, error) {
	if o.Key != nil {
		return nil, ErrKey // before it makes a file
	}
	// The file has the data of a person, so only its owner can read it. SQLite gives its journal the same mode.
	made, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if err := made.Close(); err != nil {
		return nil, err
	}
	f, err := connect(path, "mode=rw")
	if err == nil {
		if err = f.fill(); err == nil {
			return f, nil
		}
		f.Close()
	}
	return nil, errors.Join(err, os.Remove(path))
}

// Open opens the file of a user store. A file of a different store gives ErrWrongStore, and a key gives ErrKey. The file
// does not change then.
func Open(path string, o Options) (*File, error) {
	if o.Key != nil {
		return nil, ErrKey
	}
	err := examine(path, "mode=ro")
	var failure interface{ Code() int }
	if errors.As(err, &failure) && failure.Code() == readOnlyRollback {
		err = examine(path, "mode=ro&immutable=1") // this reads the form as it is in the file and applies no journal
	}
	if err != nil {
		if _, statErr := os.Stat(path); statErr != nil {
			return nil, statErr
		}
		if errors.Is(err, ErrWrongStore) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrWrongStore, err)
	}
	f, err := connect(path, "mode=rw")
	if err != nil {
		return nil, err
	}
	if err := f.check(); err != nil { // the first read applies the journal of a process that stopped (USR-CMT-8)
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

// readOnlyRollback is SQLITE_READONLY_ROLLBACK: a process stopped in a transaction, and a read-only connection cannot
// apply its rollback journal.
const readOnlyRollback = 776

// examine checks the form of a file and does not change the file.
func examine(path, parameters string) error {
	f, err := connect(path, parameters)
	if err != nil {
		return err
	}
	return errors.Join(f.check(), f.Close())
}

func (f *File) check() error {
	var version int
	if err := f.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version != form {
		return fmt.Errorf("%w: it has the form version %d, not %d", ErrWrongStore, version, form)
	}
	var content string
	if err := f.db.QueryRow(`SELECT content_form FROM store`).Scan(&content); err != nil {
		return err
	}
	if content != plain {
		return fmt.Errorf("%w: its content has the form %q", ErrWrongStore, content)
	}
	return nil
}

// connect is the one place that opens the file. With `secure_delete` and a rollback journal, an erased value leaves no
// bytes in the file (USR-ERS-3). A write-ahead log could keep them.
func connect(path, parameters string) (*File, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: parameters + "&_pragma=busy_timeout(10000)&_pragma=secure_delete(1)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	return &File{db: db}, nil
}

func (f *File) fill() (err error) {
	defer func() {
		if fault, ok := recover().(*ops.Fault); ok {
			err = fault
		}
	}()
	f.Update(context.Background(), func(t user.Tx) {
		tx := t.(*tx)
		for _, statement := range schema {
			tx.exec(statement)
		}
		tx.exec(`INSERT INTO store (one, store_id, generation, generation_id, sequence, last_number, content_form)
			VALUES (1, '', 0, '', 0, 0, ?)`, plain)
		tx.SetHead(user.NewHead())
		tx.exec(fmt.Sprintf(`PRAGMA user_version = %d`, form))
	})
	return nil
}

// Close closes the file.
func (f *File) Close() error { return f.db.Close() }

// Fingerprint returns a digest of the full logical state. The writer role is not a part of it (USR-ID-3).
func (f *File) Fingerprint() string {
	digest := sha256.New()
	f.View(context.Background(), func(t user.Tx) {
		for _, query := range []string{`SELECT store_id, generation, generation_id, sequence, last_number FROM store`,
			`SELECT * FROM revisions ORDER BY key, revision`, `SELECT * FROM requests ORDER BY request`,
			`SELECT * FROM erases ORDER BY sequence, position`} {
			t.(*tx).dump(digest, query)
		}
	})
	return hex.EncodeToString(digest.Sum(nil))
}

// View runs f in a read transaction.
func (f *File) View(ctx context.Context, do func(user.Tx)) { f.run(ctx, `BEGIN`, do) }

// Update runs f in a transaction that has the write lock from its start, so its checks and its changes are together.
func (f *File) Update(ctx context.Context, do func(user.Tx)) { f.run(ctx, `BEGIN IMMEDIATE`, do) }

func (f *File) run(ctx context.Context, begin string, do func(user.Tx)) {
	conn, err := f.db.Conn(ctx)
	raise(err)
	defer conn.Close()
	t := &tx{ctx: ctx, conn: conn}
	t.exec(begin)
	done := false
	// The end of the transaction does not stop with the call, so the connection goes back with no open transaction.
	last := context.WithoutCancel(ctx)
	defer func() {
		if !done {
			_, _ = conn.ExecContext(last, `ROLLBACK`)
		}
	}()
	do(t)
	raise(ctx.Err())
	_, err = conn.ExecContext(last, `COMMIT`)
	raise(err)
	done = true
}

func raise(err error) {
	if err != nil {
		ops.Raise(err)
	}
}

// tx is one transaction on one connection.
type tx struct {
	ctx  context.Context
	conn *sql.Conn
}

func (t *tx) exec(query string, args ...any) {
	_, err := t.conn.ExecContext(t.ctx, query, args...)
	raise(err)
}

// rows calls f for each row until f returns false.
func (t *tx) rows(f func(scan func(...any)) bool, query string, args ...any) {
	found, err := t.conn.QueryContext(t.ctx, query, args...)
	raise(err)
	defer found.Close()
	scan := func(to ...any) { raise(found.Scan(to...)) }
	for found.Next() {
		if !f(scan) {
			return
		}
	}
	raise(found.Err())
}

// dump writes each row of a query to w.
func (t *tx) dump(w io.Writer, query string) {
	found, err := t.conn.QueryContext(t.ctx, query)
	raise(err)
	defer found.Close()
	columns, err := found.Columns()
	raise(err)
	row, to := make([]any, len(columns)), make([]any, len(columns))
	for i := range row {
		to[i] = &row[i]
	}
	for found.Next() {
		raise(found.Scan(to...))
		fmt.Fprintf(w, "%#v\n", row)
	}
	raise(found.Err())
}

func (t *tx) Head() user.Head {
	var h user.Head
	var writer sql.NullString
	var start sql.NullFloat64
	var life sql.NullInt64
	raise(t.conn.QueryRowContext(t.ctx, `SELECT store_id, generation, generation_id, sequence, last_number, writer, writer_start,
		writer_life FROM store`).Scan(&h.StoreID, &h.Generation.Number, &h.Generation.ID, &h.Sequence, &h.LastNumber, &writer, &start, &life))
	h.Writer, h.Start, h.Life = writer.String, start.Float64, life.Int64
	return h
}

func (t *tx) SetHead(h user.Head) {
	held := h.Writer != ""
	t.exec(`UPDATE store SET store_id = ?, generation = ?, generation_id = ?, sequence = ?, last_number = ?, writer = ?,
		writer_start = ?, writer_life = ?`, h.StoreID, h.Generation.Number, h.Generation.ID, h.Sequence, h.LastNumber,
		sql.NullString{String: h.Writer, Valid: held}, sql.NullFloat64{Float64: h.Start, Valid: held}, sql.NullInt64{Int64: h.Life, Valid: held})
}

// The content: the type and the value of a revision, the type and the input of an intent, and the type and the decision of
// a receipt. Each write of content calls stored, and each read calls loaded, so a sealed form changes only this pair (#366).

func stored(content []byte) []byte {
	if content == nil {
		return []byte{} // not NULL
	}
	return content
}

func loaded(column []byte) []byte { return column }

// The revisions

const revisionColumns = `SELECT key, revision, state, type, value, sources, request FROM revisions`

func revisionOf(scan func(...any)) user.Revision {
	var r user.Revision
	var kind, value []byte
	var sources, request sql.NullString
	scan(&r.Key, &r.Number, &r.State, &kind, &value, &sources, &request)
	r.Sources, r.Request = sourcesOf(sources), request.String
	if r.State != user.Erased {
		r.Type, r.Value = string(loaded(kind)), loaded(value)
	}
	return r
}

func (t *tx) Current(key string) int64 {
	var number int64
	raise(t.conn.QueryRowContext(t.ctx, `SELECT coalesce(max(revision), 0) FROM revisions WHERE key = ?`, key).Scan(&number))
	return number
}

func (t *tx) Revision(key string, number int64) (found user.Revision, has bool) {
	t.rows(func(scan func(...any)) bool {
		found, has = revisionOf(scan), true
		return false
	}, revisionColumns+` WHERE key = ? AND revision = ?`, key, number)
	return found, has
}

func (t *tx) List(prefix, after string, most int64) []user.Revision {
	var out []user.Revision
	t.rows(func(scan func(...any)) bool {
		r := revisionOf(scan)
		if !strings.HasPrefix(r.Key, prefix) { // the keys with the prefix are together, and the first key is one of them
			return false
		}
		out = append(out, r)
		return true
	}, revisionColumns+` r WHERE key > ? AND key >= ? AND revision = (SELECT max(revision) FROM revisions WHERE key = r.key)
		ORDER BY key LIMIT ?`, after, prefix, most)
	return out
}

func (t *tx) PutRevision(r user.Revision) {
	live := r.State != user.Erased
	t.exec(`INSERT INTO revisions (key, revision, state, type, value, sources, request) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (key, revision) DO UPDATE SET state = excluded.state, type = excluded.type, value = excluded.value,
		sources = excluded.sources, request = excluded.request`,
		r.Key, r.Number, r.State, when(live, stored([]byte(r.Type))), when(live, stored(r.Value)), when(live, sourcesText(r.Sources)), when(live, r.Request))
}

// The requests

const requestColumns = `SELECT request, number, state, intent_type, input, affects, intent_sources, type, decision, sources,
	writes, erases, sequence, generation FROM requests`

func requestOf(scan func(...any)) user.Request {
	var r user.Request
	var i user.Intent
	var x user.Receipt
	var number, sequence sql.NullInt64
	var intentType, input, kind, decision []byte
	var affects, intentSources, sources, writes, erases, generation sql.NullString
	scan(&r.Key, &number, &r.State, &intentType, &input, &affects, &intentSources, &kind, &decision, &sources, &writes, &erases,
		&sequence, &generation)
	r.Number = number.Int64
	if intentType != nil {
		i.Type, i.Input = string(loaded(intentType)), loaded(input)
		i.Affects, i.Sources = ops.Strings(parsed(affects)), sourcesOf(intentSources)
		r.Intent = &i
	}
	if kind != nil {
		x.Type, x.Decision = string(loaded(kind)), loaded(decision)
		x.Sources, x.Sequence = sourcesOf(sources), sequence.Int64
		x.Writes, x.Erases, x.Generation = changesOf(writes), changesOf(erases), generationOf(generation)
		r.Receipt = &x
	}
	return r
}

func (t *tx) request(where string, value any) (found user.Request, has bool) {
	t.rows(func(scan func(...any)) bool {
		found, has = requestOf(scan), true
		return false
	}, requestColumns+where, value)
	return found, has
}

func (t *tx) Request(key string) (user.Request, bool) { return t.request(` WHERE request = ?`, key) }

func (t *tx) RequestNumber(number int64) (user.Request, bool) {
	return t.request(` WHERE number = ?`, number)
}

func (t *tx) Requests(states []string, after, most int64) []user.Request {
	args := []any{after}
	for _, s := range states {
		args = append(args, s)
	}
	var out []user.Request
	t.rows(func(scan func(...any)) bool {
		out = append(out, requestOf(scan))
		return true
	}, requestColumns+` WHERE number > ? AND state IN (?`+strings.Repeat(`, ?`, len(states)-1)+`) ORDER BY number LIMIT ?`, append(args, most)...)
	return out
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
	t.exec(`INSERT INTO requests (request, number, state, intent_type, input, affects, intent_sources, type, decision, sources,
		writes, erases, sequence, generation) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (request) DO UPDATE SET number = excluded.number, state = excluded.state, intent_type = excluded.intent_type,
		input = excluded.input, affects = excluded.affects, intent_sources = excluded.intent_sources, type = excluded.type,
		decision = excluded.decision, sources = excluded.sources, writes = excluded.writes, erases = excluded.erases,
		sequence = excluded.sequence, generation = excluded.generation`,
		r.Key, when(r.Number != 0, r.Number), r.State, when(asked, stored([]byte(i.Type))), when(asked, stored(i.Input)),
		when(asked, text(jsontext.Strings(i.Affects))), when(asked, sourcesText(i.Sources)), when(decided, stored([]byte(x.Type))), when(decided, stored(x.Decision)),
		when(decided, sourcesText(x.Sources)), when(decided, changesText(x.Writes)), when(decided, changesText(x.Erases)),
		when(decided, x.Sequence), when(decided, generationText(x.Generation)))
}

// The erase

func (t *tx) Erases(after int64) []user.Erase {
	var out []user.Erase
	t.rows(func(scan func(...any)) bool {
		var e user.Erase
		var generation sql.NullString
		scan(&e.Sequence, &e.Position, &e.Key, &e.Revision, &generation)
		e.Generation = generationOf(generation)
		out = append(out, e)
		return true
	}, `SELECT sequence, position, key, revision, generation FROM erases WHERE sequence > ? ORDER BY sequence, position`, after)
	return out
}

func (t *tx) AddErase(e user.Erase) {
	t.exec(`INSERT INTO erases (sequence, position, key, revision, generation) VALUES (?, ?, ?, ?, ?)`, e.Sequence, e.Position, e.Key,
		e.Revision, generationText(e.Generation))
}

func (t *tx) Each(revision func(user.Revision), request func(user.Request)) {
	t.rows(func(scan func(...any)) bool {
		revision(revisionOf(scan))
		return true
	}, revisionColumns+` ORDER BY key, revision`) // SQLite compares the UTF-8 bytes of the keys
	t.rows(func(scan func(...any)) bool {
		request(requestOf(scan))
		return true
	}, requestColumns+` ORDER BY request`)
}

func (t *tx) LiveLinks(revision func(user.Revision), request func(user.Request)) {
	t.rows(func(scan func(...any)) bool {
		r := user.Revision{State: user.Live}
		var sources sql.NullString
		scan(&r.Key, &r.Number, &sources, &r.Request)
		r.Sources = sourcesOf(sources)
		revision(r)
		return true
	}, `SELECT key, revision, sources, request FROM revisions WHERE state = 'live'`)
	t.rows(func(scan func(...any)) bool {
		var r user.Request
		var affects, intentSources, sources, writes sql.NullString
		scan(&r.Key, &r.State, &affects, &intentSources, &sources, &writes)
		if affects.Valid {
			r.Intent = &user.Intent{Affects: ops.Strings(parsed(affects)), Sources: sourcesOf(intentSources)}
		}
		if sources.Valid {
			r.Receipt = &user.Receipt{Sources: sourcesOf(sources), Writes: changesOf(writes)}
		}
		request(r)
		return true
	}, `SELECT request, state, affects, intent_sources, sources, writes FROM requests WHERE state <> 'erased'`)
}

// The columns

// when returns the value, or NULL if the object does not have it.
func when(has bool, value any) any {
	if has {
		return value
	}
	return nil
}

func text(v jsontext.Value) string { return string(canon.Canonical(v)) }

func parsed(column sql.NullString) jsontext.Value {
	if !column.Valid {
		return jsontext.Value{}
	}
	v, err := jsontext.Parse([]byte(column.String), jsontext.Strict)
	if err != nil {
		ops.Raise(fmt.Errorf("a JSON column of the user store: %w", err))
	}
	return v
}

func integer(v jsontext.Value) int64 {
	n, _ := v.Int()
	return n
}

func sourcesText(list []user.Source) string {
	out := make([]jsontext.Value, len(list))
	for i, s := range list {
		if s.Request != "" {
			out[i] = jsontext.O(jsontext.M("request", jsontext.S(s.Request)))
		} else {
			out[i] = jsontext.O(jsontext.M("key", jsontext.S(s.Key)), jsontext.M("revision", jsontext.N(float64(s.Revision))))
		}
	}
	return text(jsontext.A(out))
}

func sourcesOf(column sql.NullString) []user.Source {
	list := parsed(column).Arr
	out := make([]user.Source, len(list))
	for i, v := range list {
		key, _ := v.Get("key")
		revision, _ := v.Get("revision")
		request, _ := v.Get("request")
		out[i] = user.Source{Key: key.Str, Revision: integer(revision), Request: request.Str}
	}
	return out
}

// changesText has the key and the expected revision of each entry: the new revision minus 1.
func changesText(list []user.Change) string {
	out := make([]jsontext.Value, len(list))
	for i, c := range list {
		out[i] = jsontext.A([]jsontext.Value{jsontext.S(c.Key), jsontext.N(float64(c.Revision - 1))})
	}
	return text(jsontext.A(out))
}

func changesOf(column sql.NullString) []user.Change {
	list := parsed(column).Arr
	out := make([]user.Change, len(list))
	for i, v := range list {
		out[i] = user.Change{Key: v.Arr[0].Str, Revision: integer(v.Arr[1]) + 1}
	}
	return out
}

func generationText(g user.Generation) string {
	return text(jsontext.O(jsontext.M("number", jsontext.N(float64(g.Number))), jsontext.M("id", jsontext.S(g.ID))))
}

func generationOf(column sql.NullString) user.Generation {
	v := parsed(column)
	number, _ := v.Get("number")
	id, _ := v.Get("id")
	return user.Generation{Number: integer(number), ID: id.Str}
}
