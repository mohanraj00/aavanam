// Package userstore keeps one user store of document 28 in one SQLite file, separate from the files of a device store.
// The operations are in backend/core/user.
//
// A grant loses the writer role only at its release or at the end of its life: this storage does not see the end of a
// holder (USR-WRT-5).
package userstore

import (
	"bytes"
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
	"sync"
	"sync/atomic"

	_ "modernc.org/sqlite" // the driver

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/user"
)

// version is the `user_version` of the file. A file of a device store has 0 and a file of the Python reference has 28001
// (USR-ISO-3).
const version = 28002

// plain and sealed are the markers of the form of the content. The application selects the form when it makes the store,
// and it does not change (USR-SEA-1).
const (
	plain  = "plain"
	sealed = "sealed"
)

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

// ErrKey is the error KeyRefused of USR-SEA-5: a sealed store got no key or a wrong key, a plain store got a key, or the
// key does not have KeySize bytes.
var ErrKey = errors.New("the key does not agree with the user store")

// Options are the options of Create and Open.
type Options struct {
	// Key is the key of the application, with KeySize bytes. At Create, a key selects the sealed form, and nil selects
	// the plain form. Each Open of a sealed store needs the key. Make it with a secure random source, or derive it from a
	// strong secret (USR-SEA-3). The store keeps its own copy.
	Key []byte
}

func (o Options) key() ([]byte, error) {
	if o.Key != nil && len(o.Key) != KeySize {
		return nil, fmt.Errorf("%w: it has %d bytes, not %d", ErrKey, len(o.Key), KeySize)
	}
	return bytes.Clone(o.Key), nil
}

// File is the storage of one user store.
//
// The sealed form keeps the content from a person who has only the files. It does not hide the keys, the links, the
// states, the numbers, the sizes and the times. It does not show that the files are the newest copy, and it does not find
// a deleted row or a changed state. A person who can write to the files can remove a link, and an erase then does not
// select the content behind it (USR-SEA-8). It gives no protection from a person who has the key or reads the memory of
// the process.
type File struct {
	db *sql.DB
	// use lets ChangeKey and Close wait for the end of each transaction.
	use  sync.RWMutex
	key  []byte // nil for a plain store
	data atomic.Pointer[dataKey]
}

var _ user.Storage = (*File)(nil)

// Create makes the file of a new user store and opens it. A file that is there already is an error.
func Create(path string, o Options) (*File, error) {
	key, err := o.key() // before it makes a file
	if err != nil {
		return nil, err
	}
	// The file has the data of a person, so only its owner can read it. SQLite gives its journal the same mode.
	made, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if err := made.Close(); err != nil {
		return nil, err
	}
	f, err := connect(path, "mode=rw", key)
	if err == nil {
		if err = errors.Join(f.journal(), f.fill()); err == nil {
			return f, nil
		}
		f.Close()
	}
	return nil, errors.Join(err, os.Remove(path))
}

// Open opens the file of a user store. A file of a different store gives ErrWrongStore, and a key that does not agree with
// the store gives ErrKey. The store does not change then.
func Open(path string, o Options) (*File, error) {
	key, err := o.key()
	if err != nil {
		return nil, err
	}
	err = examine(path, "mode=ro", key, true)
	var failure interface{ Code() int }
	if errors.As(err, &failure) && failure.Code() == readOnlyRollback {
		// This reads the form as it is in the file and applies no journal. The stop can be in a change of the key, so only
		// the check after the journal tells if the key is correct.
		err = examine(path, "mode=ro&immutable=1", key, false)
	}
	if err != nil {
		if _, statErr := os.Stat(path); statErr != nil {
			return nil, statErr
		}
		if errors.Is(err, ErrWrongStore) || errors.Is(err, ErrKey) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrWrongStore, err)
	}
	f, err := connect(path, "mode=rw", key)
	if err != nil {
		return nil, err
	}
	// The first read applies the journal of a process that stopped (USR-CMT-8).
	if err := errors.Join(f.check(true), f.journal()); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

// readOnlyRollback is SQLITE_READONLY_ROLLBACK: a process stopped in a transaction, and a read-only connection cannot
// apply its rollback journal.
const readOnlyRollback = 776

// examine checks the form of a file and does not change the file.
func examine(path, parameters string, key []byte, whole bool) error {
	f, err := connect(path, parameters, key)
	if err != nil {
		return err
	}
	return errors.Join(f.check(whole), f.Close())
}

// check checks the form of the file and, if `whole` is true, that the key opens the data key.
func (f *File) check(whole bool) error {
	var found int
	if err := f.db.QueryRow(`PRAGMA user_version`).Scan(&found); err != nil {
		return err
	}
	if found != version {
		return fmt.Errorf("%w: it has the form version %d, not %d", ErrWrongStore, found, version)
	}
	var content string
	if err := f.db.QueryRow(`SELECT content_form FROM store`).Scan(&content); err != nil {
		return err
	}
	if content != plain && content != sealed {
		return fmt.Errorf("%w: its content has the form %q", ErrWrongStore, content)
	}
	if (content == sealed) != (f.key != nil) {
		return fmt.Errorf("%w: the content of the store is %s", ErrKey, content)
	}
	if !whole {
		return nil
	}
	return f.attempt(context.Background(), `BEGIN`, func(*tx) {})
}

// journal selects the journal mode DELETE. The end of each commit then deletes the journal. With `secure_delete`, an
// erased value leaves no bytes in the files, and no cleanup stays (USR-ERS-3, USR-SEA-7). An open reader makes the commit
// fail with no change. A file keeps the write-ahead mode of a different program, so this changes it back.
func (f *File) journal() error {
	var mode string
	if err := f.db.QueryRow(`PRAGMA journal_mode = DELETE`).Scan(&mode); err != nil {
		return err
	}
	if mode != "delete" {
		return fmt.Errorf("the file has the journal mode %q", mode)
	}
	return nil
}

// connect is the one place that opens the file. SQLite keeps its temporary tables in memory.
func connect(path, parameters string, key []byte) (*File, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: parameters + "&_pragma=busy_timeout(10000)&_pragma=secure_delete(1)&_pragma=temp_store(memory)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	return &File{db: db, key: bytes.Clone(key)}, nil // Close clears its own copy
}

func (f *File) fill() error {
	form, statements := plain, schema
	if f.key != nil {
		form, statements = sealed, append(schema[:len(schema):len(schema)], sealSchema)
	}
	return f.attempt(context.Background(), ``, func(tx *tx) {
		tx.exec(`BEGIN IMMEDIATE`)
		for _, statement := range statements {
			tx.exec(statement)
		}
		tx.exec(`INSERT INTO store (one, store_id, generation, generation_id, sequence, last_number, content_form)
			VALUES (1, '', 0, '', 0, 0, ?)`, form)
		tx.SetHead(user.NewHead())
		tx.exec(fmt.Sprintf(`PRAGMA user_version = %d`, version))
	})
}

// Close closes the file and removes its keys from the store. Each later operation fails (USR-SEA-9). Go can keep copies of
// a key in the memory of the process, so this is not a proof that no key stays there.
func (f *File) Close() error {
	f.use.Lock()
	defer f.use.Unlock()
	clear(f.key)
	if d := f.data.Swap(nil); d != nil {
		clear(d.key)
	}
	return f.db.Close()
}

// ChangeKey protects the data key of a sealed store with a different key of the application. The content does not change.
// A person who has the earlier key and an earlier copy of the file can still open the content, also content that the store
// seals after the change. If a different person can have the earlier key, make a new store (USR-SEA-3).
func (f *File) ChangeKey(ctx context.Context, key []byte) error {
	next, err := Options{Key: key}.key()
	if err != nil {
		return err
	}
	f.use.Lock()
	defer f.use.Unlock()
	if next == nil || f.key == nil {
		return fmt.Errorf("%w: only a sealed store has a key", ErrKey)
	}
	var changed *dataKey
	err = f.attempt(ctx, `BEGIN IMMEDIATE`, func(t *tx) {
		changed, err = wrap(next, t.data.key, t.head)
		raise(err)
		t.exec(`UPDATE seal SET wrapped = ?`, changed.wrapped)
	})
	if err != nil {
		return err
	}
	clear(f.key)
	f.key = next
	f.data.Store(changed)
	return nil
}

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
func (f *File) View(ctx context.Context, do func(user.Tx)) { f.hold(ctx, `BEGIN`, do) }

// Update runs f in a transaction that has the write lock from its start, so its checks and its changes are together.
func (f *File) Update(ctx context.Context, do func(user.Tx)) { f.hold(ctx, `BEGIN IMMEDIATE`, do) }

func (f *File) hold(ctx context.Context, begin string, do func(user.Tx)) {
	f.use.RLock()
	defer f.use.RUnlock()
	f.run(ctx, begin, func(t *tx) { do(t) })
}

// attempt is run with an error in place of a fault.
func (f *File) attempt(ctx context.Context, begin string, do func(*tx)) (err error) {
	defer func() {
		switch p := recover().(type) {
		case nil:
		case *ops.Fault:
			err = p
		default:
			panic(p)
		}
	}()
	f.run(ctx, begin, do)
	return nil
}

// run runs one transaction. With an empty `begin`, `do` starts it in a file that has no tables yet.
func (f *File) run(ctx context.Context, begin string, do func(*tx)) {
	conn, err := f.db.Conn(ctx)
	raise(err)
	defer conn.Close()
	t := &tx{ctx: ctx, conn: conn, file: f}
	done := false
	// The end of the transaction does not stop with the call, so the connection goes back with no open transaction.
	last := context.WithoutCancel(ctx)
	defer func() {
		if !done {
			_, _ = conn.ExecContext(last, `ROLLBACK`)
		}
	}()
	if begin != "" {
		t.exec(begin)
		t.head = t.Head()
		if f.key != nil {
			raise(t.unlock())
		}
	}
	do(t)
	raise(ctx.Err())
	_, err = conn.ExecContext(last, `COMMIT`)
	raise(err)
	done = true
	if t.data != nil {
		f.data.Store(t.data)
	}
}

func raise(err error) {
	if err != nil {
		ops.Raise(err)
	}
}

// tx is one transaction on one connection. A sealed store has the data key.
type tx struct {
	ctx  context.Context
	conn *sql.Conn
	file *File
	head user.Head
	data *dataKey
}

var _ user.Sealing = (*tx)(nil)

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
	renew := t.file.key != nil && (h.StoreID != t.head.StoreID || h.Generation != t.head.Generation)
	t.head = h
	if renew {
		t.renew()
	}
	held := h.Writer != ""
	t.exec(`UPDATE store SET store_id = ?, generation = ?, generation_id = ?, sequence = ?, last_number = ?, writer = ?,
		writer_start = ?, writer_life = ?`, h.StoreID, h.Generation.Number, h.Generation.ID, h.Sequence, h.LastNumber,
		sql.NullString{String: h.Writer, Valid: held}, sql.NullFloat64{Float64: h.Start, Valid: held}, sql.NullInt64{Int64: h.Life, Valid: held})
}

// Cleanup is `complete`: see journal.
func (t *tx) Cleanup() string { return user.Complete }

// The revisions

const revisionColumns = `SELECT key, revision, state, type, value, sources, request FROM revisions`

func (t *tx) revisionOf(scan func(...any)) user.Revision {
	var r user.Revision
	var kind, value []byte
	var sources, request sql.NullString
	scan(&r.Key, &r.Number, &r.State, &kind, &value, &sources, &request)
	r.Sources, r.Request = sourcesOf(sources), request.String
	if r.State != user.Erased {
		r.Type, r.Value = t.loaded(revisionPlace(r), kind, value)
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
		found, has = t.revisionOf(scan), true
		return false
	}, revisionColumns+` WHERE key = ? AND revision = ?`, key, number)
	return found, has
}

func (t *tx) List(prefix, after string, most int64) []user.Revision {
	var out []user.Revision
	t.rows(func(scan func(...any)) bool {
		r := t.revisionOf(scan)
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
	var kind, value []byte
	if live {
		kind, value = t.stored(revisionPlace(r), r.Type, r.Value)
	}
	t.exec(`INSERT INTO revisions (key, revision, state, type, value, sources, request) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (key, revision) DO UPDATE SET state = excluded.state, type = excluded.type, value = excluded.value,
		sources = excluded.sources, request = excluded.request`,
		r.Key, r.Number, r.State, when(live, kind), when(live, value), when(live, sourcesText(r.Sources)), when(live, r.Request))
}

// The requests

const requestColumns = `SELECT request, number, state, intent_type, input, affects, intent_sources, type, decision, sources,
	writes, erases, sequence, generation FROM requests`

func (t *tx) requestOf(scan func(...any)) user.Request {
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
		i.Affects, i.Sources = ops.Strings(parsed(affects)), sourcesOf(intentSources)
		i.Type, i.Input = t.loaded(intentPlace(r.Key, r.Number, i), intentType, input)
		r.Intent = &i
	}
	if kind != nil {
		x.Sources, x.Sequence = sourcesOf(sources), sequence.Int64
		x.Writes, x.Erases, x.Generation = changesOf(writes), changesOf(erases), generationOf(generation)
		x.Type, x.Decision = t.loaded(receiptPlace(r.Key, r.Number, x), kind, decision)
		r.Receipt = &x
	}
	return r
}

func (t *tx) request(where string, value any) (found user.Request, has bool) {
	t.rows(func(scan func(...any)) bool {
		found, has = t.requestOf(scan), true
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
		out = append(out, t.requestOf(scan))
		return true
	}, requestColumns+` WHERE number > ? AND state IN (?`+strings.Repeat(`, ?`, len(states)-1)+`) ORDER BY number LIMIT ?`, append(args, most)...)
	return out
}

// PutRequest keeps an intent and a receipt that the request has already, because the two do not change. Thus each content
// has one seal (USR-SEA-4).
func (t *tx) PutRequest(r user.Request) {
	var i user.Intent
	var x user.Receipt
	var intentType, input, kind, decision []byte
	asked, decided := r.Intent != nil, r.Receipt != nil
	t.rows(func(scan func(...any)) bool {
		scan(&intentType, &input, &kind, &decision)
		return false
	}, `SELECT intent_type, input, type, decision FROM requests WHERE request = ?`, r.Key)
	if asked {
		i = *r.Intent
		if intentType == nil {
			intentType, input = t.stored(intentPlace(r.Key, r.Number, i), i.Type, i.Input)
		}
	}
	if decided {
		x = *r.Receipt
		if kind == nil {
			kind, decision = t.stored(receiptPlace(r.Key, r.Number, x), x.Type, x.Decision)
		}
	}
	t.exec(`INSERT INTO requests (request, number, state, intent_type, input, affects, intent_sources, type, decision, sources,
		writes, erases, sequence, generation) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (request) DO UPDATE SET number = excluded.number, state = excluded.state, intent_type = excluded.intent_type,
		input = excluded.input, affects = excluded.affects, intent_sources = excluded.intent_sources, type = excluded.type,
		decision = excluded.decision, sources = excluded.sources, writes = excluded.writes, erases = excluded.erases,
		sequence = excluded.sequence, generation = excluded.generation`,
		r.Key, when(r.Number != 0, r.Number), r.State, when(asked, intentType), when(asked, whole(input)),
		when(asked, text(jsontext.Strings(i.Affects))), when(asked, sourcesText(i.Sources)), when(decided, kind), when(decided, whole(decision)),
		when(decided, sourcesText(x.Sources)), when(decided, changesText(x.Writes)), when(decided, changesText(x.Erases)),
		when(decided, x.Sequence), when(decided, generationText(x.Generation)))
}

// whole gives an empty column in place of NULL. The driver can give nil for an empty column.
func whole(content []byte) []byte {
	if content == nil {
		return []byte{}
	}
	return content
}

// State reads no content, so a content that fails its check does not stop an erase.
func (t *tx) State(s user.Source) (number int64, state string, has bool) {
	query, args := `SELECT revision, state FROM revisions WHERE key = ? AND revision = ?`, []any{s.Key, s.Revision}
	if s.Request != "" {
		query, args = `SELECT coalesce(number, 0), state FROM requests WHERE request = ?`, []any{s.Request}
	}
	t.rows(func(scan func(...any)) bool {
		scan(&number, &state)
		has = true
		return false
	}, query, args...)
	return number, state, has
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
		revision(t.revisionOf(scan))
		return true
	}, revisionColumns+` ORDER BY key, revision`) // SQLite compares the UTF-8 bytes of the keys
	t.rows(func(scan func(...any)) bool {
		request(t.requestOf(scan))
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

func sourcesText(list []user.Source) string { return text(jsontext.A(sourceValues(list))) }

func sourceValues(list []user.Source) []jsontext.Value {
	out := make([]jsontext.Value, len(list))
	for i, s := range list {
		if s.Request != "" {
			out[i] = jsontext.O(jsontext.M("request", jsontext.S(s.Request)))
		} else {
			out[i] = jsontext.O(jsontext.M("key", jsontext.S(s.Key)), jsontext.M("revision", jsontext.N(float64(s.Revision))))
		}
	}
	return out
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

func generationText(g user.Generation) string { return text(generationValue(g)) }

func generationValue(g user.Generation) jsontext.Value {
	return jsontext.O(jsontext.M("number", jsontext.N(float64(g.Number))), jsontext.M("id", jsontext.S(g.ID)))
}

func generationOf(column sql.NullString) user.Generation {
	v := parsed(column)
	number, _ := v.Get("number")
	id, _ := v.Get("id")
	return user.Generation{Number: integer(number), ID: id.Str}
}
