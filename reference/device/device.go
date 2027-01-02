// Package device is the device store of document 21: a device store and its local output store in two
// SQLite files, with the FTS5 index of `search_text` (layout `aavanam/device-sqlite/v1`). Each store is an
// ops.Storage of the Go core.
package device

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"modernc.org/sqlite"

	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/check"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/core/text"
	"github.com/mohanraj00/aavanam/backend/diagnostics"
)

// Layout is the identity of the layout profile (DEV-PRF-1).
const Layout = "aavanam/device-sqlite/v1"

// The files of a device store and their roles (DEV-LAY-1).
const (
	DeviceFile = "device.sqlite"
	OutputFile = "output.sqlite"
)

// contextEnds is the table of the end of the declared life of a read context (DEV-LAY-6). A file of an
// earlier version of the layout does not have it. The store adds it in the transaction that adds its first
// row (DEV-MIG-5), so an open and a read do not change such a file (DEV-MIG-4).
const contextEnds = `CREATE TABLE IF NOT EXISTS main.context_ends (id TEXT PRIMARY KEY, expires INTEGER NOT NULL)`

// tables has the tables of both files (DEV-LAY-3, DEV-OUT-5). The indexes are not tables.
var tables = []string{
	`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	`CREATE TABLE objects (ref BLOB PRIMARY KEY, kind BLOB NOT NULL, logical_id BLOB, collection BLOB,
		canonical BLOB NOT NULL) WITHOUT ROWID`,
	`CREATE INDEX objects_snapshot ON objects (collection) WHERE kind = CAST('snapshot' AS BLOB)`,
	`CREATE TABLE edges (src BLOB NOT NULL, dst BLOB NOT NULL, field TEXT NOT NULL, PRIMARY KEY (src, dst, field))
		WITHOUT ROWID`,
	`CREATE INDEX edges_dst ON edges (dst, src)`,
	`CREATE TABLE payloads (digest BLOB PRIMARY KEY, size INTEGER NOT NULL, data BLOB NOT NULL) WITHOUT ROWID`,
	`CREATE TABLE deferred (digest BLOB NOT NULL, ref BLOB NOT NULL, PRIMARY KEY (digest, ref)) WITHOUT ROWID`,
	`CREATE INDEX deferred_ref ON deferred (ref)`,
	`CREATE TABLE contexts (id TEXT PRIMARY KEY, roots BLOB NOT NULL, capabilities BLOB NOT NULL)`,
	contextEnds,
	`CREATE TABLE closures (root BLOB NOT NULL, member BLOB NOT NULL, PRIMARY KEY (root, member)) WITHOUT ROWID`,
	`CREATE TABLE table_rows (digest BLOB NOT NULL, idx INTEGER NOT NULL, row BLOB NOT NULL, PRIMARY KEY (digest, idx))
		WITHOUT ROWID`,
}

// deviceTables has the tables of the device file only (DEV-LAY-3, DEV-FTS-1, DEV-FTS-6).
var deviceTables = []string{
	`CREATE TABLE imports (seq INTEGER PRIMARY KEY, roots BLOB NOT NULL)`,
	`CREATE TABLE text_docs (id INTEGER PRIMARY KEY, digest BLOB NOT NULL UNIQUE)`,
	`CREATE VIRTUAL TABLE text_index USING fts5(tokens, tokenize='ascii', detail='full', content='')`,
	wordDocs,
	wordIndex,
}

// wordDocs and wordIndex are the tables of the index for the word rule `aavanam/text/v2` (DEV-FTS-6, DEV-FTS-7). A
// file of an earlier version of the layout does not have them. The store adds both in the transaction that
// adds the first row of `word_docs` (DEV-MIG-5).
const (
	wordDocs = `CREATE TABLE IF NOT EXISTS main.word_docs (id INTEGER PRIMARY KEY, digest BLOB NOT NULL UNIQUE,
		same INTEGER NOT NULL)`
	wordIndex = `CREATE VIRTUAL TABLE IF NOT EXISTS main.word_index USING fts5(tokens, tokenize='ascii', detail='full',
		content='', contentless_delete=1)`
)

// Create makes the two files of a device store in a directory, with their tables and their `meta` rows
// (DEV-LAY-1, DEV-PRF-2). A file that is there already is an error.
func Create(dir string) error {
	for name, role := range map[string]string{DeviceFile: "device", OutputFile: "output"} {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("%s is there already", path)
		}
		db, err := sql.Open("sqlite", path)
		if err != nil {
			return err
		}
		statements := append([]string{`PRAGMA journal_mode = WAL`}, tables...)
		if role == "device" {
			statements = append(statements, deviceTables...)
		}
		for _, s := range statements {
			if _, err = db.Exec(s); err != nil {
				break
			}
		}
		if err == nil {
			_, err = db.Exec(`INSERT INTO meta (key, value) VALUES ('layout', ?), ('role', ?)`, Layout, role)
		}
		if closeErr := db.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// Store is one store of the layout: the device store, or its local output store.
type Store struct {
	db       *sql.DB
	role     string
	readOnly bool
	schemas  []string // the schemas that a read uses: "main", and "device" for the local output store
	// heads has the declared columns and the number of rows of each table that this open of the store
	// parsed (ops.RowCache). The layout has no column for them (DEV-LAY-3), so a new open parses the
	// payload of a table one time, and reads its rows from `table_rows` after that.
	heads sync.Map // digest, then tableHead
	// output is the local output store of the device store, or nil. `gc_collect` reads its objects and its
	// open read contexts (BUN-RMV-4).
	output *Store
	// known is the removal count of the device file at the last call of this open (DEV-RMV-2). If the
	// count changes, a transaction of DEV-RMV-3 removed content, and the open drops its table heads.
	known atomic.Int64
	// ends is true after a read found the table `context_ends` in the file of the store (DEV-MIG-1).
	ends  atomic.Bool
	words atomic.Bool // the device file has the tables `word_docs` and `word_index` (hasWords)
}

// removalCount is the `meta` row of the removal count of the device file (DEV-RMV-2): `{d}` is the schema
// of the device file. A file with no row has the count 0.
const removalCount = `SELECT coalesce((SELECT CAST(value AS INTEGER) FROM {d}.meta WHERE key = 'removals'), 0)`

// removals reads the removal count of the device file. The local output store reads it through its
// attachment (DEV-OUT-2), so the two stores of one directory have one count.
func (v view) removals() int64 {
	var count int64
	defer v.diag.Dependency(v.diag.Now())
	if err := v.q.QueryRowContext(v.ctx, strings.ReplaceAll(removalCount, "{d}", v.deviceSchema())).Scan(&count); err != nil {
		ops.Raise(err)
	}
	return count
}

// seen has the removal epoch at the start of a call.
type seen struct {
	known bool
	epoch int64
}

// tableHead is the head of one table of the row cache.
type tableHead struct {
	columns []string
	count   int
}

// Open opens the device store and the local output store of a directory. It checks the `meta` rows
// and the declared type of `objects.kind` in each file (DEV-PRF-2, DEV-LAY-2 rule 2).
func Open(dir string) (device, output *Store, err error) {
	return openStores(dir, false)
}

// OpenReadOnly opens both existing files without write access (DEV-RO-1).
// For an operation that needs a context, use the identity of an existing open context (BUN-RO-4).
func OpenReadOnly(dir string) (device, output *Store, err error) {
	return openStores(dir, true)
}

func openStores(dir string, readOnly bool) (device, output *Store, err error) {
	// The attachment is a file URI. A relative path in it would give a URI authority, so the path is absolute.
	if dir, err = filepath.Abs(dir); err != nil {
		return nil, nil, err
	}
	devicePath, outputPath := filepath.Join(dir, DeviceFile), filepath.Join(dir, OutputFile)
	dsn := func(path string) string {
		if readOnly {
			return (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(10000)"}).String()
		}
		return path + "?_pragma=busy_timeout(10000)&_txlock=immediate" // DEV-UPD-1: BEGIN IMMEDIATE
	}
	device = &Store{db: sql.OpenDB(connector{dsn: dsn(devicePath)}), role: "device", readOnly: readOnly, schemas: []string{"main"}}
	// DEV-OUT-2: the output file reads the device file through a read-only attachment.
	attach := (&url.URL{Scheme: "file", Path: devicePath, RawQuery: "mode=ro"}).String()
	output = &Store{db: sql.OpenDB(connector{dsn: dsn(outputPath), attach: attach}), role: "output", readOnly: readOnly,
		schemas: []string{"main", "device"}}
	for _, s := range []*Store{device, output} {
		if err = s.checkLayout(); err != nil {
			device.Close()
			output.Close()
			return nil, nil, err
		}
	}
	device.output = output
	return device, output, nil
}

// ReadOnly reports the mode of this open (DEV-RO-1).
func (s *Store) ReadOnly() bool { return s.readOnly }

// Close closes the connections of the store.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) checkLayout() error {
	rows := map[string]string{}
	found, err := s.db.Query(`SELECT key, value FROM main.meta`)
	if err != nil {
		return fmt.Errorf("the %s file is not a store of %s: %w", s.role, Layout, err)
	}
	defer found.Close()
	for found.Next() {
		var key, value string
		if err := found.Scan(&key, &value); err != nil {
			return err
		}
		rows[key] = value
	}
	if err := found.Err(); err != nil {
		return err
	}
	if rows["layout"] != Layout || rows["role"] != s.role {
		return fmt.Errorf("the %s file is not a store of %s (DEV-PRF-2)", s.role, Layout)
	}
	var kindType string
	if err := s.db.QueryRow(`SELECT type FROM pragma_table_info('objects', 'main') WHERE name = 'kind'`).Scan(&kindType); err != nil {
		return fmt.Errorf("the %s file is not a store of %s: cannot read the declared type of objects.kind (DEV-LAY-2 rule 2): %w",
			s.role, Layout, err)
	}
	if !strings.EqualFold(kindType, "BLOB") {
		return fmt.Errorf("the %s file is not a store of %s: objects.kind has type %q, want BLOB (DEV-LAY-2 rule 2)",
			s.role, Layout, kindType)
	}
	return nil // DEV-MIG-4: the open adds no table to a file of an earlier version
}

// noEnds stands for the table `context_ends` in a query on a file that does not have it: a table with no
// row (DEV-MIG-1).
const noEnds = `(SELECT NULL AS id, 0 AS expires WHERE 0)`

// hasEnds tells if the file of the store has the table `context_ends`. A file does not lose the table, so
// the store keeps the answer yes. It keeps it only from a read with no update, because an update that
// adds the table can roll back. A different program can add the table, so the answer no is not kept.
func (v view) hasEnds() bool {
	if v.s.ends.Load() {
		return true
	}
	var count int
	defer v.diag.Dependency(v.diag.Now())
	err := v.q.QueryRowContext(v.ctx, `SELECT count(*) FROM main.sqlite_master WHERE type = 'table' AND name = 'context_ends'`).Scan(&count)
	if err != nil {
		ops.Raise(err)
	}
	if count == 1 && v.work == nil {
		v.s.ends.Store(true)
	}
	return count == 1
}

// ends returns the query with the table `context_ends` of the file in the place of `{e}`.
func (v view) ends(query string) string {
	if v.hasEnds() {
		return strings.ReplaceAll(query, "{e}", "main.context_ends")
	}
	return strings.ReplaceAll(query, "{e}", noEnds)
}

// connector opens connections to one file. A connection of the output file attaches the device file.
type connector struct{ dsn, attach string }

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Driver().Open(c.dsn)
	if err != nil || c.attach == "" {
		return conn, err
	}
	args := []driver.NamedValue{{Ordinal: 1, Value: c.attach}}
	if _, err := conn.(driver.ExecerContext).ExecContext(ctx, `ATTACH DATABASE ? AS device`, args); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func (connector) Driver() driver.Driver { return &sqlite.Driver{} }

// key returns the 32 bytes of a reference or a digest (DEV-LAY-2 rule 1).
func key(ref string) []byte {
	out, err := hex.DecodeString(strings.TrimPrefix(ref, "sha256:"))
	if err != nil || len(out) != 32 {
		ops.Raise(fmt.Errorf("%q is not a reference", ref))
	}
	return out
}

// refOf returns the reference of 32 bytes.
func refOf(b []byte) string { return "sha256:" + hex.EncodeToString(b) }

// list returns the RFC 8785 bytes of a list of strings (DEV-LAY-2 rule 4).
func list(values []string) []byte { return canon.Canonical(jsontext.Strings(values)) }

// listOf returns the strings of a JSON list of the store.
func listOf(data []byte) []string {
	v, err := jsontext.Parse(data, jsontext.Strict)
	if err != nil {
		ops.Raise(errors.New("a JSON list of the store is not JSON"))
	}
	return ops.Strings(v)
}

// querier is a connection pool or a transaction.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// view reads one store. The reads of a session use the pool, and the reads of an update use its transaction.
type view struct {
	s   *Store
	ctx context.Context
	q   querier
	// pending has the table heads of an update. The store keeps them after the commit.
	pending map[string]tableHead
	// work has the other state of an update, or nil for a read with no update.
	work *work
	// walked has the last walk of a call, or nil for an update and for a check of the file.
	walked *walked
	// diag adds the times of the call for the observer. SQLite waits for a lock at the start of a transaction, so
	// that start is a lock wait. A wait of a read for a lock is a part of its dependency time.
	diag *diagnostics.Work
}

// walked is the closure of the context roots with no closure rows. A call can ask for the members many times, for
// example one time for each block of a search. Thus a session keeps the closure until the call ends. The closure of a
// stored root does not change (BUN-IMP-2).
type walked struct {
	roots   []string
	closure map[string]struct{}
}

// work is the state of one update that is not in the transaction.
type work struct {
	dropped []string // the digests whose bytes the update removed: the store drops their table heads
	finish  []func() // the steps that run when the update ends, with a commit or with no commit
}

// in returns the query for one schema: `{s}` is the schema.
func in(query, schema string) string { return strings.ReplaceAll(query, "{s}", schema) }

// one reads one value from the first schema that has it. It tells if a schema has it.
func (v view) one(query string, dst any, args ...any) bool {
	defer v.diag.Dependency(v.diag.Now())
	for _, schema := range v.s.schemas {
		err := v.q.QueryRowContext(v.ctx, in(query, schema), args...).Scan(dst)
		if err == nil {
			return true
		}
		if !errors.Is(err, sql.ErrNoRows) {
			ops.Raise(err)
		}
	}
	return false
}

// keys returns the references of a query in each schema, in ascending order, with no duplicate.
func (v view) keys(query string, args ...any) []string {
	parts := make([]string, len(v.s.schemas))
	for n, schema := range v.s.schemas {
		parts[n] = in(query, schema)
	}
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, `SELECT k FROM (`+strings.Join(parts, " UNION ")+`) ORDER BY k`, args...)
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			ops.Raise(err)
		}
		out = append(out, refOf(b))
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return out
}

func (v view) Object(ref string) (string, []byte, bool) {
	var row struct {
		kind []byte
		text []byte
	}
	defer v.diag.Dependency(v.diag.Now())
	for _, schema := range v.s.schemas {
		err := v.q.QueryRowContext(v.ctx, in(`SELECT kind, canonical FROM {s}.objects WHERE ref = ?`, schema), key(ref)).
			Scan(&row.kind, &row.text)
		if err == nil {
			return string(row.kind), row.text, true
		}
		if !errors.Is(err, sql.ErrNoRows) {
			ops.Raise(err)
		}
	}
	return "", nil, false
}

func (v view) Targets(ref string) []string {
	return v.keys(`SELECT dst AS k FROM {s}.edges WHERE src = ?1`, key(ref))
}

func (v view) Sources(ref string) []string {
	return v.keys(`SELECT src AS k FROM {s}.edges WHERE dst = ?1`, key(ref))
}

func (v view) Blob(digest string) ([]byte, bool) {
	var data []byte
	if !v.one(`SELECT data FROM {s}.payloads WHERE digest = ?`, &data, key(digest)) {
		return nil, false
	}
	if data == nil {
		data = []byte{}
	}
	return data, true
}

func (v view) HasDeferred(ref string) bool {
	var n int
	return v.one(`SELECT 1 FROM {s}.deferred WHERE ref = ? LIMIT 1`, &n, key(ref))
}

func (v view) DeferredRefs(digest string) []string {
	return v.keys(`SELECT ref AS k FROM {s}.deferred WHERE digest = ?1`, key(digest))
}

// HasSnapshot reads only the file of the store, as a store in memory does.
func (v view) HasSnapshot(collection string) bool {
	var n int
	defer v.diag.Dependency(v.diag.Now())
	err := v.q.QueryRowContext(v.ctx, `SELECT 1 FROM main.objects
		WHERE kind = CAST('snapshot' AS BLOB) AND collection = ? LIMIT 1`,
		[]byte(collection)).Scan(&n)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		ops.Raise(err)
	}
	return err == nil
}

// HasLayer tells if the file of the store has a layer with the base collection (LYR-DEF-5). The table
// `objects` has no column for the base of a layer (DEV-LAY-3), so the read uses the descriptors. Only a
// writer store has sections (PUB-SEC-1), so no operation of a device store makes this read.
func (v view) HasLayer(collection string) bool {
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, `SELECT canonical FROM main.objects WHERE kind = CAST('layer' AS BLOB)`)
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	for rows.Next() {
		var text []byte
		if err := rows.Scan(&text); err != nil {
			ops.Raise(err)
		}
		desc, formError := jsontext.Parse(text, jsontext.Strict)
		if formError != nil {
			ops.Raise(errors.New("a stored descriptor is not JSON"))
		}
		if base, ok := check.CollectionOf(desc); ok && base == collection {
			return true
		}
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return false
}

// Only the local output store has a catalog (DEV-OUT-4). Neither store has a section, a gate or
// a producer section (PUB-SEC-1, PRD-SEC-1).

func (v view) Removals() []ops.RemovalRecord                { return nil }
func (v view) HasRemoval(string) bool                       { return false }
func (v view) RemovedRefs() []string                        { return nil }
func (v view) Section(string) (string, bool)                { return "", false }
func (v view) Gated(string) bool                            { return false }
func (v view) ProducerObject(string, string) ([]byte, bool) { return nil, false }
func (v view) ProducerRemoved(string, string) bool          { return false }
func (v view) ProducerRemovals(string) []ops.Removal        { return nil }
func (v view) ProducerEntries(string, string) []ops.Entry   { return nil }

// Context reads the record of a read context, and the end of its declared life from `context_ends`
// (DEV-LAY-6). A context with no row there has no declared life, and so does each context of a file with
// no such table (DEV-MIG-1).
func (v view) Context(id string) (ops.ContextRecord, bool) {
	var roots, capabilities []byte
	var expires int64
	query := v.ends(`SELECT x.roots, x.capabilities,
		coalesce((SELECT e.expires FROM {e} e WHERE e.id = x.id), 0) FROM main.contexts x WHERE x.id = ?`)
	defer v.diag.Dependency(v.diag.Now())
	err := v.q.QueryRowContext(v.ctx, query, id).
		Scan(&roots, &capabilities, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return ops.ContextRecord{}, false
	}
	if err != nil {
		ops.Raise(err)
	}
	return ops.ContextRecord{Roots: listOf(roots), Capabilities: listOf(capabilities), Expires: expires}, true
}

// strings returns the first column of a query, as strings.
func (v view) strings(query string, args ...any) []string {
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, query, args...)
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			ops.Raise(err)
		}
		out = append(out, value)
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return out
}

// own returns the first column of a query on the file of the store, as references.
func (v view) own(query string, args ...any) []string {
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, query, args...)
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			ops.Raise(err)
		}
		out = append(out, refOf(b))
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return out
}

func (v view) ContextsWith(ref string) []string {
	return v.strings(`SELECT x.id FROM main.contexts x WHERE EXISTS (SELECT 1 FROM json_each(x.roots) r
		JOIN main.closures c ON c.root = unhex(substr(r.value, 8)) WHERE c.member = ?) ORDER BY x.id`, key(ref))
}

func (v view) OpenRoots(now int64) []string {
	return v.own(v.ends(`SELECT DISTINCT unhex(substr(r.value, 8)) AS k FROM main.contexts x, json_each(x.roots) r
		WHERE NOT EXISTS (SELECT 1 FROM {e} e WHERE e.id = x.id AND e.expires <= ?) ORDER BY k`), now)
}

func (v view) EndedContexts(now int64) []string {
	return v.strings(v.ends(`SELECT id FROM {e} WHERE expires <= ? ORDER BY id`), now)
}

// OwnObjects reads only the file of the store (BUN-RMV-2).
func (v view) OwnObjects() []ops.Listed {
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, `SELECT ref, kind FROM main.objects ORDER BY ref`)
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	var out []ops.Listed
	for rows.Next() {
		var ref, kind []byte
		if err := rows.Scan(&ref, &kind); err != nil {
			ops.Raise(err)
		}
		out = append(out, ops.Listed{Ref: refOf(ref), Kind: string(kind)})
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return out
}

func (v view) OwnBlobs() []string {
	return v.own(`SELECT digest FROM main.payloads ORDER BY digest`)
}

func (v view) Naming(digest string) []string {
	return v.own(`SELECT ref FROM main.objects WHERE instr(canonical, ?) > 0 ORDER BY ref`, []byte(digest))
}

// members is the query of the content of a read context: the closures of its roots (CTX-OPN-2, KND-DEP-3).
// A device store and its local output store have no removal record (REL-RMV-1), and `gc_collect` removes
// the `refs` of each object that it removes (DEV-RMV-3). Thus each reference of the closure of a root of an
// open context names an object, and the content has no reference with no object (REL-RMV-8).
const members = `SELECT DISTINCT c.member FROM main.contexts x, json_each(x.roots) r
	JOIN main.closures c ON c.root = unhex(substr(r.value, 8)) WHERE x.id = ?1`

// uncachedRoots selects the context roots whose closures the store must walk
// (DEV-LAY-4, BUN-RO-2 and MIG-STG-4).
const uncachedRoots = `SELECT r.value FROM main.contexts x, json_each(x.roots) r WHERE x.id = ?1
	AND NOT EXISTS (SELECT 1 FROM main.closures c WHERE c.root = unhex(substr(r.value, 8)))`

// reach returns what ops.ClosureIn gives for the roots. One query reads the references of a part of a level of the walk.
func (v view) reach(roots []string) map[string]struct{} {
	seen := make(map[string]struct{}, len(roots))
	var level []string
	add := func(refs []string) {
		for _, ref := range refs {
			if _, ok := seen[ref]; !ok {
				seen[ref] = struct{}{}
				level = append(level, ref)
			}
		}
	}
	add(roots)
	for len(level) > 0 {
		refs := level
		level = nil
		for part := range slices.Chunk(refs, closurePart) {
			for _, targets := range v.TargetsOf(part) {
				add(targets)
			}
		}
	}
	return seen
}

// walk returns the closure of the roots that uncachedRoots gives. The caller does not change it. Each step of the walk
// is a query with the context of the call, so the walk stops at the end of that context. Then the call keeps nothing.
func (v view) walk(roots []string) map[string]struct{} {
	if v.walked == nil {
		return v.reach(roots)
	}
	if !slices.Equal(v.walked.roots, roots) {
		*v.walked = walked{roots, v.reach(roots)}
	}
	return v.walked.closure
}

func (v view) IsMember(context, ref string) bool {
	// An empty string means a cache hit. Check the hit and the missing roots in
	// one query so a concurrent cache fill cannot hide a member.
	roots := v.strings(`SELECT '' FROM (`+members+`) WHERE member = ?2 UNION ALL `+uncachedRoots, context, key(ref))
	if len(roots) == 0 {
		return false
	}
	if slices.Contains(roots, "") {
		return true
	}
	_, found := v.walk(roots)[ref]
	return found
}

func (v view) Members(context string) []string {
	// Check for missing roots first. A concurrent cache fill can then add rows
	// to the second query, and the set below removes duplicates.
	roots := v.strings(uncachedRoots, context)
	out := v.own(members+` ORDER BY c.member`, context)
	if len(roots) == 0 {
		return out
	}
	all := maps.Clone(v.walk(roots))
	for _, ref := range out {
		all[ref] = struct{}{}
	}
	return ops.Sorted(all)
}

// hexList returns the JSON list of the hexadecimal digits of each reference, for `json_each`.
func hexList(refs []string) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, ref := range refs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		b.WriteString(hex.EncodeToString(key(ref)))
		b.WriteByte('"')
	}
	b.WriteByte(']')
	return b.String()
}

// Closure returns the closure of a root (ops.ClosureIndex): the rows of `closures` in each file, or, for a
// root with no row, a walk of the references (KND-DEP-3).
func (v view) Closure(root string) []string {
	if out := v.keys(`SELECT member AS k FROM {s}.closures WHERE root = ?1`, key(root)); len(out) > 0 {
		return out
	}
	return ops.Sorted(ops.ClosureIn(v, []string{root}))
}

// pairs returns the second column of a query for each key of a list, from the first schema that has the
// key. The query has `{s}` for the schema and one argument: the JSON list of the keys.
func (v view) pairs(query string, refs []string) map[string][]byte {
	out := make(map[string][]byte, len(refs))
	if len(refs) == 0 {
		return out
	}
	list := hexList(refs)
	defer v.diag.Dependency(v.diag.Now())
	for _, schema := range v.s.schemas {
		rows, err := v.q.QueryContext(v.ctx, in(query, schema), list)
		if err != nil {
			ops.Raise(err)
		}
		for rows.Next() {
			var ref, value []byte
			if err := rows.Scan(&ref, &value); err != nil {
				rows.Close()
				ops.Raise(err)
			}
			if value == nil {
				value = []byte{}
			}
			if _, has := out[refOf(ref)]; !has {
				out[refOf(ref)] = value
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			ops.Raise(err)
		}
	}
	return out
}

// Objects returns the canonical text of each descriptor of a list (ops.BatchReader).
func (v view) Objects(refs []string) map[string][]byte {
	return v.pairs(`SELECT ref, canonical FROM {s}.objects WHERE ref IN (SELECT unhex(value) FROM json_each(?))`, refs)
}

// Blobs returns the bytes of each digest of a list that the store has (ops.BatchReader).
func (v view) Blobs(digests []string) map[string][]byte {
	return v.pairs(`SELECT digest, data FROM {s}.payloads WHERE digest IN (SELECT unhex(value) FROM json_each(?))`, digests)
}

// HasBlobs returns each digest of a list whose bytes the store has, with no read of the bytes (ops.BlobPresence).
func (v view) HasBlobs(digests []string) map[string]bool {
	out := make(map[string]bool, len(digests))
	if len(digests) == 0 {
		return out
	}
	for _, digest := range v.keys(`SELECT digest AS k FROM {s}.payloads WHERE digest IN (SELECT unhex(value) FROM json_each(?1))`, hexList(digests)) {
		out[digest] = true
	}
	return out
}

// Deferred returns each descriptor of a list that a deferred record names (ops.BatchReader).
func (v view) Deferred(refs []string) map[string]bool {
	out := map[string]bool{}
	if len(refs) == 0 {
		return out
	}
	for _, ref := range v.keys(`SELECT ref AS k FROM {s}.deferred WHERE ref IN (SELECT unhex(value) FROM json_each(?1))`, hexList(refs)) {
		out[ref] = true
	}
	return out
}

// MembersOf returns each reference of a list that IsMember gives (ops.SelectiveReader).
func (v view) MembersOf(context string, refs []string) map[string]bool {
	out := map[string]bool{}
	if len(refs) == 0 {
		return out
	}
	// Check for missing roots first, as Members does.
	roots := v.strings(uncachedRoots, context)
	for _, ref := range v.own(members+` AND c.member IN (SELECT unhex(value) FROM json_each(?2))`, context, hexList(refs)) {
		out[ref] = true
	}
	if len(roots) > 0 {
		all := v.walk(roots)
		for _, ref := range refs {
			if _, found := all[ref]; found {
				out[ref] = true
			}
		}
	}
	return out
}

// SourcesOf returns the objects of one kind that refer to each reference of a list (ops.SelectiveReader). An
// object and its references are in the same file.
func (v view) SourcesOf(kind string, refs []string) map[string][]string {
	if len(refs) == 0 {
		return map[string][]string{}
	}
	parts := make([]string, len(v.s.schemas))
	for n, schema := range v.s.schemas {
		parts[n] = in(`SELECT e.dst AS d, e.src AS s FROM {s}.edges e JOIN {s}.objects o ON o.ref = e.src
			WHERE e.dst IN (SELECT unhex(value) FROM json_each(?1)) AND o.kind = ?2`, schema)
	}
	out, _ := v.sourcePairs(`SELECT d, s FROM (`+strings.Join(parts, " UNION ")+`) ORDER BY d, s`, hexList(refs), []byte(kind))
	return out
}

// TargetsOf returns the `refs` of each object of a list (ops.TargetReader). An object with no references is not in the
// result.
func (v view) TargetsOf(refs []string) map[string][]string {
	if len(refs) == 0 {
		return map[string][]string{}
	}
	parts := make([]string, len(v.s.schemas))
	for n, schema := range v.s.schemas {
		parts[n] = in(`SELECT src AS s, dst AS d FROM {s}.edges WHERE src IN (SELECT unhex(value) FROM json_each(?1))`, schema)
	}
	out, _ := v.sourcePairs(`SELECT s, d FROM (`+strings.Join(parts, " UNION ")+`) ORDER BY s, d`, hexList(refs))
	return out
}

// MemberSourcesOf returns the sources of one kind in the content of a read context (ops.KindSourceReader). It reads
// each edge to the list one time, and looks for its source in the closures of the context roots.
func (v view) MemberSourcesOf(context, kind string, refs []string) map[string][]string {
	if len(refs) == 0 {
		return map[string][]string{}
	}
	parts := make([]string, len(v.s.schemas))
	for n, schema := range v.s.schemas {
		parts[n] = in(`SELECT e.dst AS d, e.src AS s FROM {s}.edges e JOIN {s}.objects o ON o.ref = e.src
			WHERE e.dst IN (SELECT unhex(value) FROM json_each(?2)) AND o.kind = ?3`, schema)
	}
	edges := strings.Join(parts, " UNION ")
	list := hexList(refs)
	// Read the matching sources and the missing roots in one statement, as IsMember does.
	out, roots := v.sourcePairs(`WITH roots AS MATERIALIZED (SELECT unhex(substr(r.value, 8)) AS root
			FROM main.contexts x, json_each(x.roots) r WHERE x.id = ?1)
		SELECT d, s FROM (`+edges+`) WHERE EXISTS (SELECT 1 FROM roots CROSS JOIN main.closures c WHERE c.root = roots.root AND c.member = s)
		UNION ALL SELECT unhex(substr(value, 8)), NULL FROM (`+uncachedRoots+`)`, context, list, []byte(kind))
	if len(roots) > 0 {
		all := v.walk(roots)
		for ref, sources := range v.SourcesOf(kind, refs) {
			for _, source := range sources {
				if _, found := all[source]; found {
					out[ref] = append(out[ref], source)
				}
			}
		}
	}
	for ref, sources := range out {
		slices.Sort(sources)
		out[ref] = slices.Compact(sources)
	}
	return out
}

var _ interface {
	ops.ContextSourceReader
	ops.KindSourceReader
	ops.TargetReader
} = session{}

func (v view) MemberSources(context string, refs []string) map[string][]string {
	if len(refs) == 0 {
		return nil
	}
	parts := make([]string, len(v.s.schemas))
	for n, schema := range v.s.schemas {
		parts[n] = in(`SELECT dst AS d, src AS s FROM {s}.edges
			WHERE dst IN (SELECT unhex(value) FROM json_each(?2))`, schema)
	}
	edges := `SELECT DISTINCT d, s FROM (` + strings.Join(parts, " UNION ") + `) WHERE s IN `
	list := hexList(refs)
	// Read the matching sources and the missing roots in one statement, as IsMember does.
	out, roots := v.sourcePairs(edges+`(`+members+`) UNION ALL
		SELECT unhex(substr(value, 8)), NULL FROM (`+uncachedRoots+`)`, context, list)
	if len(roots) > 0 {
		walked, _ := v.sourcePairs(edges+`(SELECT unhex(value) FROM json_each(?1))`,
			hexList(ops.Sorted(v.walk(roots))), list)
		for ref, sources := range walked {
			out[ref] = append(out[ref], sources...)
		}
	}
	for ref, sources := range out {
		slices.Sort(sources)
		out[ref] = slices.Compact(sources)
	}
	return out
}

// RemovalSources is empty for a device store and its output store (REL-RMV-1).
func (v view) RemovalSources(string, []string) map[string][]string { return nil }

// sourcePairs reads edges and any roots that have no stored closure. A NULL source marks a root.
func (v view) sourcePairs(query string, args ...any) (map[string][]string, []string) {
	out := map[string][]string{}
	var roots []string
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, query, args...)
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	for rows.Next() {
		var target, source []byte
		if err := rows.Scan(&target, &source); err != nil {
			ops.Raise(err)
		}
		if source == nil {
			roots = append(roots, refOf(target))
		} else {
			out[refOf(target)] = append(out[refOf(target)], refOf(source))
		}
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return out, roots
}

// TextIndexed tells if the device file has the tokens of a digest (DEV-FTS-2, DEV-OUT-3).
func (v view) TextIndexed(digest string) bool {
	var n int
	return v.textOne(`SELECT 1 FROM {d}.text_docs WHERE digest = ?`, &n, key(digest))
}

// TextCandidates reads the index for the digests of a list (ops.TextIndex). A candidate is an indexed
// digest whose document has the tokens as one phrase (DEV-FTS-4). A digest with no row in `text_docs` is
// not in the index (DEV-OUT-3). The FTS5 query has only the tokens, and no text of the request.
func (v view) TextCandidates(tokens, digests []string) (candidates, unindexed []string) {
	if len(tokens) == 0 || len(digests) == 0 {
		return nil, digests
	}
	return v.candidatesIn(`SELECT digest, id IN (SELECT rowid FROM {d}.text_index WHERE text_index MATCH ?1)
		FROM {d}.text_docs WHERE digest IN (SELECT unhex(value) FROM json_each(?2))`, tokens, digests)
}

// candidatesIn runs a query that gives each indexed digest of the list and tells if it is a candidate. ?1 is the
// FTS5 phrase of the tokens, and ?2 is the list of the digests.
func (v view) candidatesIn(query string, tokens, digests []string) (candidates, unindexed []string) {
	query = strings.ReplaceAll(query, "{d}", v.deviceSchema())
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, query, `"`+strings.Join(tokens, " ")+`"`, hexList(digests))
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	indexed := make(map[string]bool, len(digests))
	for rows.Next() {
		var b []byte
		var possible bool
		if err := rows.Scan(&b, &possible); err != nil {
			ops.Raise(err)
		}
		indexed[refOf(b)] = true
		if possible {
			candidates = append(candidates, refOf(b))
		}
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	for _, digest := range digests {
		if !indexed[digest] {
			unindexed = append(unindexed, digest)
		}
	}
	return candidates, unindexed
}

// PutTextTokens adds the document of a digest to the text index of the device file (DEV-FTS-2, DEV-FTS-3).
// The output file has no text index (DEV-OUT-5), so on the local output store it has no effect. A search
// on the local output store then scans each digest that the device file does not index (DEV-OUT-3).
func (v view) PutTextTokens(digest string, tokens []string) {
	if v.s.role != "device" || v.TextIndexed(digest) {
		return
	}
	defer v.diag.Dependency(v.diag.Now())
	result, err := v.q.ExecContext(v.ctx, `INSERT INTO main.text_docs (digest) VALUES (?)`, key(digest))
	if err != nil {
		ops.Raise(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		ops.Raise(err)
	}
	if _, err := v.q.ExecContext(v.ctx, `INSERT INTO main.text_index (rowid, tokens) VALUES (?, ?)`, id,
		strings.Join(tokens, " ")); err != nil {
		ops.Raise(err)
	}
}

// hasWords tells if the device file has the tables `word_docs` and `word_index` (DEV-MIG-1). As with hasEnds, the
// store keeps only the answer yes, and only from a read with no update.
func (v view) hasWords() bool {
	if v.s.words.Load() {
		return true
	}
	var count int
	v.textOne(`SELECT count(*) FROM {d}.sqlite_schema WHERE type = 'table' AND name IN ('word_docs', 'word_index')`, &count)
	if count == 2 && v.work == nil {
		v.s.words.Store(true)
	}
	return count == 2
}

// wordEntries gives each digest that the device file has in the index for `aavanam/text/v2` (DEV-FTS-9). A row with
// `same` equal to 1 uses the document of the digest in `text_index`.
const wordEntries = `{d}.word_docs w LEFT JOIN {d}.text_docs t ON w.same = 1 AND t.digest = w.digest
	WHERE (w.same = 0 OR t.id IS NOT NULL)`

// WordIndexed is TextIndexed for the word rule `aavanam/text/v2`.
func (v view) WordIndexed(digest string) bool {
	var n int
	return v.hasWords() && v.textOne(`SELECT 1 FROM `+wordEntries+` AND w.digest = ?`, &n, key(digest))
}

// WordCandidates is TextCandidates for the word rule `aavanam/text/v2` (DEV-FTS-9).
func (v view) WordCandidates(tokens, digests []string) (candidates, unindexed []string) {
	if len(tokens) == 0 || len(digests) == 0 || !v.hasWords() {
		return nil, digests
	}
	return v.candidatesIn(`SELECT w.digest, CASE w.same
			WHEN 1 THEN t.id IN (SELECT rowid FROM {d}.text_index WHERE text_index MATCH ?1)
			ELSE w.id IN (SELECT rowid FROM {d}.word_index WHERE word_index MATCH ?1) END
		FROM `+wordEntries+` AND w.digest IN (SELECT unhex(value) FROM json_each(?2))`, tokens, digests)
}

// PutWordTokens adds the index entry of a digest for the word rule `aavanam/text/v2` (DEV-FTS-7, DEV-FTS-8). On the
// local output store it has no effect, as PutTextTokens.
func (v view) PutWordTokens(digest string, tokens []string, same bool) {
	if v.s.role != "device" {
		return
	}
	defer v.diag.Dependency(v.diag.Now())
	exec := func(query string, args ...any) sql.Result {
		result, err := v.q.ExecContext(v.ctx, query, args...)
		if err != nil {
			ops.Raise(err)
		}
		return result
	}
	if !v.hasWords() {
		exec(wordDocs)
		exec(wordIndex)
	}
	// A digest with a row keeps it, also a row that a program of an earlier version left (DEV-FTS-10).
	result := exec(`INSERT INTO main.word_docs (digest, same) VALUES (?, ?) ON CONFLICT DO NOTHING`, key(digest), same)
	if added, err := result.RowsAffected(); err != nil {
		ops.Raise(err)
	} else if added == 0 || same {
		return
	}
	id, err := result.LastInsertId()
	if err != nil {
		ops.Raise(err)
	}
	exec(`INSERT INTO main.word_index (rowid, tokens) VALUES (?, ?)`, id, strings.Join(tokens, " "))
}

// The row cache (ops.RowCache). The rows of a table are in `table_rows` of the file of the store
// (DEV-LAY-3, DEV-OUT-5), from the first use of the table (DEV-LAY-4). The declared columns are in the
// memory of this open of the store. A value of the cache always comes with the payload bytes in the store.

// TableHead returns the head of a table that this open of the store parsed.
func (v view) TableHead(digest string) ([]string, int, bool) {
	if head, ok := v.pending[digest]; ok {
		return head.columns, head.count, true
	}
	if head, ok := v.s.heads.Load(digest); ok {
		return head.(tableHead).columns, head.(tableHead).count, true
	}
	return nil, 0, false
}

// PutTable adds the rows of a table, if the file does not have them, and keeps the head after the commit.
// A read with no update has no effect.
func (v view) PutTable(digest string, columns []string, rows [][]byte) {
	if _, _, ok := v.TableHead(digest); ok || v.pending == nil {
		return
	}
	var n int
	defer v.diag.Dependency(v.diag.Now())
	err := v.q.QueryRowContext(v.ctx, `SELECT 1 FROM main.table_rows WHERE digest = ? LIMIT 1`, key(digest)).Scan(&n)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		ops.Raise(err)
	}
	if err != nil { // the file has no row of the table
		for idx, row := range rows {
			if _, err := v.q.ExecContext(v.ctx, `INSERT INTO main.table_rows (digest, idx, row) VALUES (?, ?, ?)`,
				key(digest), idx, row); err != nil {
				ops.Raise(err)
			}
		}
	}
	v.pending[digest] = tableHead{append([]string(nil), columns...), len(rows)}
}

func (v view) TableRow(digest string, index int) ([]byte, bool) {
	var row []byte
	defer v.diag.Dependency(v.diag.Now())
	err := v.q.QueryRowContext(v.ctx, `SELECT row FROM main.table_rows WHERE digest = ? AND idx = ?`, key(digest), index).Scan(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false
	}
	if err != nil {
		ops.Raise(err)
	}
	return row, true
}

func (v view) TableRows(digest string) [][]byte {
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, `SELECT row FROM main.table_rows WHERE digest = ? ORDER BY idx`, key(digest))
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var row []byte
		if err := rows.Scan(&row); err != nil {
			ops.Raise(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return out
}

// deviceSchema returns the schema of the device file in a connection of the store.
func (v view) deviceSchema() string { return v.s.schemas[len(v.s.schemas)-1] }

// trustKey is the start of the key of each `meta` row of the trust state (SGN-DEV-1).
const trustKey = "statement_"

// Trust returns each part of the trust state, from its `meta` row of the device file (ops.TrustState,
// SGN-DEV-1). One query reads all rows, so they come from one committed state of the file (SGN-IMP-1). The
// local output store reads the rows through its attachment (DEV-OUT-2, SGN-PRF-4). A file with no row has no
// value for the part, as a file of an earlier version of the layout (DEV-MIG-1).
func (v view) Trust() map[string]string {
	query := strings.ReplaceAll(`SELECT substr(key, ?), value FROM {d}.meta WHERE key IN (?, ?, ?)`, "{d}", v.deviceSchema())
	defer v.diag.Dependency(v.diag.Now())
	rows, err := v.q.QueryContext(v.ctx, query, len(trustKey)+1,
		trustKey+ops.TrustRoot, trustKey+ops.TrustKeys, trustKey+ops.TrustCompromised)
	if err != nil {
		ops.Raise(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var part, value string
		if err := rows.Scan(&part, &value); err != nil {
			ops.Raise(err)
		}
		out[part] = value
	}
	if err := rows.Err(); err != nil {
		ops.Raise(err)
	}
	return out
}

func (v view) textOne(query string, dst any, args ...any) bool {
	defer v.diag.Dependency(v.diag.Now())
	err := v.q.QueryRowContext(v.ctx, strings.ReplaceAll(query, "{d}", v.deviceSchema()), args...).Scan(dst)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		ops.Raise(err)
	}
	return err == nil
}

// Session returns the store for one call. The context gives the deadline of each query.
func (s *Store) Session(ctx context.Context) ops.Session {
	diag := diagnostics.WorkOf(ctx)
	diag.MeasuresLock()
	diag.MeasuresDependency()
	return session{view{s: s, ctx: ctx, q: s.db, walked: &walked{}, diag: diag}, &seen{}}
}

type session struct {
	view
	seen *seen // the removal epoch at the start of the call
}

// RemovalEpoch returns the removal count of the device file (ops.RemovalEpoch, DEV-RMV-2). The session
// keeps it: an update of the session that finds a different count stops before its first write
// (ops.ErrRemoved). The count is in the file, so each open of the directory reads the same count.
func (v session) RemovalEpoch() int64 {
	epoch := v.removals()
	v.seen.known, v.seen.epoch = true, epoch
	if v.s.known.Swap(epoch) != epoch {
		v.s.heads.Clear() // a table head of a removed payload is not correct now
	}
	return epoch
}

// SeeRemovalEpoch gives the session the epoch that a call read at its start (ops.RemovalSeen).
func (v session) SeeRemovalEpoch(epoch int64) { v.seen.known, v.seen.epoch = true, epoch }

// Update runs fn in one transaction. The transaction of the device file is BEGIN IMMEDIATE (DEV-UPD-1).
// If fn panics, the transaction rolls back and the panic continues (BUN-UPD-6).
func (v session) Update(fn func(tx ops.Tx)) {
	start := v.diag.Now()
	t, err := v.s.db.BeginTx(v.ctx, nil)
	v.diag.LockWait(start)
	if err != nil {
		ops.Raise(err)
	}
	done := false
	defer func() {
		if !done {
			defer v.diag.Dependency(v.diag.Now())
			t.Rollback()
		}
	}()
	// The transaction has the write lock of its file. A `gc_collect` has the write lock of the two files
	// until it ends (DEV-RMV-3), and it increments the removal count of the device file in its transaction
	// (DEV-RMV-2). Thus an update that starts after a removal reads the new count here, and the dispatch
	// runs its call again (LIF-GC-5). This read is the first read of the transaction.
	if v.seen.known && (view{s: v.s, ctx: v.ctx, q: t, diag: v.diag}).removals() != v.seen.epoch {
		ops.Raise(ops.ErrRemoved)
	}
	state := &work{}
	defer func() {
		for _, step := range state.finish {
			step()
		}
	}()
	work := view{s: v.s, ctx: v.ctx, q: t, pending: map[string]tableHead{}, work: state, diag: v.diag}
	if v.s.role == "device" {
		fn(deviceTx{tx{work}})
	} else {
		fn(tx{work})
	}
	start = v.diag.Now()
	err = t.Commit()
	v.diag.Dependency(start)
	if err != nil {
		ops.Raise(err)
	}
	done = true
	for _, digest := range state.dropped {
		v.s.heads.Delete(digest)
	}
	for digest, head := range work.pending {
		v.s.heads.Store(digest, head)
	}
}

// tx is one update of a store.
type tx struct{ view }

// deviceTx is one update of the device store. It also keeps the import record.
type deviceTx struct{ tx }

func (t tx) exec(query string, args ...any) {
	defer t.diag.Dependency(t.diag.Now())
	if _, err := t.q.ExecContext(t.ctx, query, args...); err != nil {
		ops.Raise(err)
	}
}

// LockCollections and LockDigests have no effect: the transaction has the write lock of the file.
func (t tx) LockCollections([]string) {}
func (t tx) LockDigests([]string)     {}

// LockRemoval has no effect: the transaction has the write lock of the file (ops.RemovalGate).
func (t tx) LockRemoval() {}

// AdvanceEpoch adds 1 to the removal count of the device file, in the transaction of the removal
// (ops.RemovalGate, DEV-RMV-2).
func (t tx) AdvanceEpoch() {
	t.exec(`INSERT INTO main.meta (key, value) VALUES ('removals', '1')
		ON CONFLICT(key) DO UPDATE SET value = CAST(CAST(value AS INTEGER) + 1 AS TEXT)`)
}

// PutTrust sets one part of the trust state in its `meta` row of the device file, in the transaction of
// `declare_statement_root` or `rotate_statement_keys` (ops.TrustUpdate, SGN-DEV-2). Only the update of the
// device store has it, so no call on the local output store writes these rows.
func (t deviceTx) PutTrust(part, value string) {
	t.exec(`INSERT INTO main.meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		trustKey+part, value)
}

// PutObject adds a descriptor and its references (DEV-UPD-1 rules 1, KND-DEP-2). A descriptor that the
// store has, or that the device store of the local output store has, does not change (IDN-CAN-3, BUN-IMP-8).
func (t tx) PutObject(o ops.Object) {
	if _, _, ok := t.Object(o.Ref); ok {
		return
	}
	desc, err := jsontext.Parse(o.Text, jsontext.Strict)
	if err != nil {
		ops.Raise(fmt.Errorf("the descriptor %s is not JSON", o.Ref))
	}
	var logicalID, collection any
	if v, ok := desc.Get("logical_id"); ok {
		logicalID = []byte(v.Str) // DEV-LAY-2 rule 2
	}
	if v, ok := desc.Get("collection"); ok && v.Kind == jsontext.String {
		collection = []byte(v.Str)
	}
	ref := key(o.Ref)
	t.exec(`INSERT INTO main.objects (ref, kind, logical_id, collection, canonical) VALUES (?, ?, ?, ?, ?)`,
		ref, []byte(o.Kind), logicalID, collection, o.Text) // DEV-LAY-2 rule 2
	for _, r := range check.References(desc) {
		t.exec(`INSERT OR IGNORE INTO main.edges (src, dst, field) VALUES (?, ?, ?)`, ref, key(r.Ref), r.Field)
	}
}

// PutBlob adds the bytes of a digest one time (IDN-DIG-2).
func (t tx) PutBlob(digest string, data []byte) {
	if _, ok := t.Blob(digest); ok {
		return
	}
	if data == nil {
		data = []byte{}
	}
	t.exec(`INSERT INTO main.payloads (digest, size, data) VALUES (?, ?, ?)`, key(digest), len(data), data)
}

func (t tx) ClearDeferred(digest string) {
	t.exec(`DELETE FROM main.deferred WHERE digest = ?`, key(digest))
}

func (t tx) PutDeferred(digest, ref string) {
	t.exec(`INSERT OR IGNORE INTO main.deferred (digest, ref) VALUES (?, ?)`, key(digest), key(ref))
}

// DeclareGate has no effect. A device store has no catalog and refuses each publication (BUN-IMP-6), so a
// gated collection changes no result of the store (PUB-GAT-1). The application can declare it on each store.
func (t tx) DeclareGate(string) {}

var errNoCatalog = errors.New("a device store has no catalog, no section, no gate and no producer section")

func (t tx) PutRemoval(ops.RemovalRecord)               { ops.Raise(errNoCatalog) }
func (t tx) DeclareSection(string, string)              { ops.Raise(errNoCatalog) }
func (t tx) PutProducerObject(string, string, []byte)   { ops.Raise(errNoCatalog) }
func (t tx) DeleteProducerObject(string, string)        { ops.Raise(errNoCatalog) }
func (t tx) PutProducerRemoval(string, ops.Removal)     { ops.Raise(errNoCatalog) }
func (t tx) PutProducerEntry(string, string, ops.Entry) { ops.Raise(errNoCatalog) }

// closurePart is the largest number of references in one statement of a walk or of an insert of closure rows.
const closurePart = 4096

// PutContext adds a read context, and the closure of each root that the file does not have (DEV-UPD-3).
// The closure of a stored root does not change, because each target of a stored descriptor is in the
// store (BUN-IMP-2). Thus a root with closure rows has all of them.
func (t tx) PutContext(id string, record ops.ContextRecord) {
	// One query gives the roots with no closure row, so a context with many roots makes one read.
	start := t.diag.Now()
	rows, err := t.q.QueryContext(t.ctx, `SELECT DISTINCT value FROM json_each(?)
		WHERE NOT EXISTS (SELECT 1 FROM main.closures WHERE root = unhex(value))`, hexList(record.Roots))
	if err != nil {
		ops.Raise(err)
	}
	var absent []string
	for rows.Next() {
		var digits string
		if err := rows.Scan(&digits); err != nil {
			rows.Close()
			ops.Raise(err)
		}
		absent = append(absent, "sha256:"+digits)
	}
	err = rows.Err()
	rows.Close()
	t.diag.Dependency(start)
	if err != nil {
		ops.Raise(err)
	}
	for _, root := range absent {
		for part := range slices.Chunk(ops.Sorted(t.reach([]string{root})), closurePart) {
			t.exec(`INSERT OR IGNORE INTO main.closures (root, member) SELECT ?1, unhex(value) FROM json_each(?2)`, key(root), hexList(part))
		}
	}
	t.exec(`INSERT INTO main.contexts (id, roots, capabilities) VALUES (?, ?, ?)`, id, list(record.Roots),
		list(record.Capabilities))
	if record.Expires != 0 { // DEV-LAY-6: only a context with a declared life has a row
		t.exec(contextEnds) // DEV-MIG-5: a file of an earlier version gets the table with its first row
		t.exec(`INSERT INTO main.context_ends (id, expires) VALUES (?, ?)`, id, record.Expires)
	}
}

// DeleteContexts removes the `contexts` row and the `context_ends` row of each context (DEV-LAY-6). A
// file with no table `context_ends` has no such row (DEV-MIG-1).
func (t tx) DeleteContexts(ids []string) {
	ends := len(ids) > 0 && t.hasEnds()
	for _, id := range ids {
		t.exec(`DELETE FROM main.contexts WHERE id = ?`, id)
		if ends {
			t.exec(`DELETE FROM main.context_ends WHERE id = ?`, id)
		}
	}
}

// The removal methods change only the file of the store (DEV-RMV-3, BUN-RMV-2).

func (t tx) DeleteObjects(refs []string) {
	if len(refs) > 0 {
		t.exec(`DELETE FROM main.objects WHERE ref IN (SELECT unhex(value) FROM json_each(?))`, hexList(refs))
	}
}

func (t tx) DeleteEdges(sources []string) {
	if len(sources) == 0 {
		return
	}
	list := hexList(sources)
	t.exec(`DELETE FROM main.edges WHERE src IN (SELECT unhex(value) FROM json_each(?))`, list)
	t.exec(`DELETE FROM main.closures WHERE root IN (SELECT unhex(value) FROM json_each(?1))
		OR member IN (SELECT unhex(value) FROM json_each(?1))`, list)
}

func (t tx) DeleteDeferred(refs []string) {
	if len(refs) > 0 {
		t.exec(`DELETE FROM main.deferred WHERE ref IN (SELECT unhex(value) FROM json_each(?))`, hexList(refs))
	}
}

// DeleteBlobs removes the `payloads` row, the `table_rows` rows and the rows of the two text indexes of each
// digest (DEV-RMV-3). `text_index` keeps no content (DEV-FTS-1), so FTS5 needs the document of
// a row to remove it. The document is a function of the bytes (DEV-FTS-3), so the store makes it again
// from the bytes before it removes them.
func (t tx) DeleteBlobs(digests []string) {
	for _, digest := range digests {
		k := key(digest)
		if t.s.role == "device" {
			var id int64
			start := t.diag.Now()
			err := t.q.QueryRowContext(t.ctx, `SELECT id FROM main.text_docs WHERE digest = ?`, k).Scan(&id)
			t.diag.Dependency(start)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				ops.Raise(err)
			}
			if err == nil {
				var data []byte
				start := t.diag.Now()
				err := t.q.QueryRowContext(t.ctx, `SELECT data FROM main.payloads WHERE digest = ?`, k).Scan(&data)
				t.diag.Dependency(start)
				if err != nil {
					ops.Raise(fmt.Errorf("the text index has the digest %s, and the store cannot read its bytes: %w", digest, err))
				}
				t.exec(`INSERT INTO main.text_index (text_index, rowid, tokens) VALUES ('delete', ?, ?)`, id,
					strings.Join(text.TokensOf(data), " "))
				t.exec(`DELETE FROM main.text_docs WHERE id = ?`, id)
			}
			if t.hasWords() {
				t.exec(`DELETE FROM main.word_index WHERE rowid = (SELECT id FROM main.word_docs WHERE digest = ?)`, k)
				t.exec(`DELETE FROM main.word_docs WHERE digest = ?`, k)
			}
		}
		t.exec(`DELETE FROM main.payloads WHERE digest = ?`, k)
		t.exec(`DELETE FROM main.table_rows WHERE digest = ?`, k)
		delete(t.pending, digest)
		t.work.dropped = append(t.work.dropped, digest)
	}
}

// ImportRoots returns each root of each `imports` row (ops.ImportLog, BUN-RMV-4).
func (t deviceTx) ImportRoots() []string {
	defer t.diag.Dependency(t.diag.Now())
	rows, err := t.q.QueryContext(t.ctx, `SELECT roots FROM main.imports ORDER BY seq`)
	if err != nil {
		ops.Raise(err)
	}
	var lists [][]byte
	for rows.Next() {
		var roots []byte
		if err := rows.Scan(&roots); err != nil {
			rows.Close()
			ops.Raise(err)
		}
		lists = append(lists, roots)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		ops.Raise(err)
	}
	set := map[string]struct{}{}
	for _, roots := range lists {
		for _, root := range listOf(roots) {
			set[root] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for root := range set {
		out = append(out, root)
	}
	sort.Strings(out)
	return out
}

// Output returns a reader of the local output store that does not change until the update ends
// (ops.OutputView, DEV-RMV-3). It starts a BEGIN IMMEDIATE transaction on the output file, so no other
// connection writes to that file. The transaction writes nothing, and it rolls back when the update ends.
// Each update that has the write lock of the two files takes the lock of the device file first, and only
// this method takes the two locks. Thus two updates do not wait for each other in a circle.
func (t deviceTx) Output() (ops.Reader, bool) {
	out := t.s.output
	if out == nil {
		return nil, false
	}
	start := t.diag.Now()
	held, err := out.db.BeginTx(t.ctx, nil)
	t.diag.LockWait(start)
	if err != nil {
		ops.Raise(err)
	}
	t.work.finish = append(t.work.finish, func() { held.Rollback() })
	return view{s: out, ctx: t.ctx, q: held, diag: t.diag}, true
}

// ActiveSet reads the `meta` row `active_set` (ops.ActiveSetReader, DEV-SET-1). A file with no such row has
// no active set (DEV-MIG-1).
func (v view) ActiveSet() (string, []string, bool) {
	var text string
	if !v.one(`SELECT value FROM main.meta WHERE key = 'active_set'`, &text) {
		return "", nil, false
	}
	value, err := jsontext.Parse([]byte(text), jsontext.Strict)
	id, _ := value.Get("set_id")
	roots, _ := value.Get("roots")
	if err != nil || id.Kind != jsontext.String || roots.Kind != jsontext.Array {
		ops.Raise(errors.New("the meta row active_set is not a record of DEV-SET-1"))
	}
	return id.Str, ops.Strings(roots), true
}

// PutActiveSet adds or replaces the `meta` row `active_set` in the transaction of `activate_set`, and
// changes no other row (ops.ActiveSetWriter, DEV-SET-2). The first such transaction adds the row to a
// file of an earlier version (DEV-MIG-5).
func (t deviceTx) PutActiveSet(id string, roots []string) {
	record := canon.Canonical(jsontext.O(jsontext.M("set_id", jsontext.S(id)), jsontext.M("roots", jsontext.Strings(roots))))
	t.exec(`INSERT INTO main.meta (key, value) VALUES ('active_set', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, string(record))
}

// PutImport adds the `imports` row of an `ok` import (DEV-UPD-2).
func (t deviceTx) PutImport(roots []string) {
	t.exec(`INSERT INTO main.imports (seq, roots) VALUES ((SELECT count(*) + 1 FROM main.imports), ?)`, list(roots))
}
