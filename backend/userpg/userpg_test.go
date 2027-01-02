package userpg

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/storagetest"
	"github.com/mohanraj00/aavanam/backend/core/user"
)

// The tests of user stores in PostgreSQL that a vector cannot express: many stores in one database, two processes, a
// connection that ends and the rows after an erase. They need AAVANAM_PG_DSN. Each test removes only the stores that it made.

const value = "a synthetic value that the erase removes"

type object = map[string]any

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func intent(request, input string, affects ...string) object {
	return object{"request": request, "type": "sample/request/v1", "input": b64(input), "affects": append([]string{}, affects...), "sources": []any{}}
}

func write(key string, expected int, v string) object {
	return object{"key": key, "expected": expected, "type": "sample/text/v1", "value": b64(v), "sources": []any{}}
}

func commit(grant, request, how string, writes, erases []object) object {
	return object{"grant": grant, "request": request, "intent": how, "type": "sample/decision/v1", "decision": b64("done"), "sources": []any{},
		"writes": append([]object{}, writes...), "erases": append([]object{}, erases...)}
}

func decision(grant string) object {
	return commit(grant, "r2", "none", []object{write("n", 0, "new")}, []object{{"key": "k", "expected": 1}})
}

func call(t *testing.T, s user.Storage, operation string, request any) object {
	t.Helper()
	text, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out object
	if err := json.Unmarshal((&user.Store{Storage: s}).Call(ctx, jsontext.S(operation), text).JSON(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// code returns the status of an `ok` result, or the one reason of each other result.
func code(result object) string {
	if reasons := result["reasons"].([]any); len(reasons) == 1 {
		return reasons[0].(object)["code"].(string)
	}
	return result["status"].(string)
}

func want(t *testing.T, result object, expected string) object {
	t.Helper()
	if got := code(result); got != expected {
		t.Fatalf("%s: got %s, want %s", result["operation"], got, expected)
	}
	return result
}

func items(result object) []object {
	var out []object
	for _, i := range result["items"].([]any) {
		out = append(out, i.(object))
	}
	return out
}

func acquire(t *testing.T, s user.Storage) string {
	t.Helper()
	return want(t, call(t, s, "user_acquire", object{"life": 600}), "ok")["grant"].(string)
}

func database(t *testing.T) *Database {
	t.Helper()
	dsn := os.Getenv("AAVANAM_PG_DSN")
	if dsn == "" {
		t.Skip("AAVANAM_PG_DSN is not set")
	}
	d, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func create(t *testing.T, d *Database) (string, *Store) {
	t.Helper()
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	name := "test " + hex.EncodeToString(random)
	s, err := d.Create(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Delete(context.Background(), name); err != nil && !errors.Is(err, ErrNoStore) {
			t.Error(err)
		}
	})
	return name, s
}

func TestUserStorage(t *testing.T) {
	d := database(t)
	storagetest.User(t, func(t *testing.T) storagetest.UserBacking {
		_, s := create(t, d)
		return s
	})
}

func TestTheNameOfAStore(t *testing.T) { // USR-ID-1, USR-ID-2
	ctx, d := context.Background(), database(t)
	name, s := create(t, d)
	if _, err := d.Create(ctx, name); !errors.Is(err, ErrStoreExists) {
		t.Fatalf("the second create gives %v", err)
	}
	if _, err := d.Create(ctx, ""); err == nil {
		t.Fatal("the create took an empty name")
	}
	grant := acquire(t, s)
	want(t, call(t, s, "user_commit", commit(grant, "r", "none", []object{write("k", 0, "")}, nil)), "ok")
	again, err := database(t).Store(ctx, name) // an open of the database a second time
	if err != nil {
		t.Fatal(err)
	}
	if again.Fingerprint() != s.Fingerprint() {
		t.Fatal("the state is different after an open")
	}
	want(t, call(t, again, "user_acquire", object{"life": 60}), "writer_busy") // the grant is in the store
	if err := d.Delete(ctx, name); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store(ctx, name); !errors.Is(err, ErrNoStore) {
		t.Fatalf("after the delete, the store gives %v", err)
	}
	if err := d.Delete(ctx, name); !errors.Is(err, ErrNoStore) {
		t.Fatalf("the second delete gives %v", err)
	}
	for operation, request := range map[string]object{"user_info": {}, "user_acquire": {"life": 60}, "user_intent": intent("r", "input")} {
		want(t, call(t, s, operation, request), "storage_error")
	}
	if n := rows(t, d.pool, s.id); n != 0 {
		t.Fatalf("the delete left %d rows", n)
	}
}

// rows returns the number of the rows of one store in the tables of the content.
func rows(t *testing.T, pool *pgxpool.Pool, id int64) (n int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM aavanam_user.revisions WHERE store = $1) +
		(SELECT count(*) FROM aavanam_user.requests WHERE store = $1) + (SELECT count(*) FROM aavanam_user.erases WHERE store = $1)`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Two stores with the same keys and the same request keys. Each operation on one store leaves the other store as it is.
func TestTwoStoresAreIsolated(t *testing.T) { // USR-ISO-2, USR-ERS-3
	d := database(t)
	_, first := create(t, d)
	_, second := create(t, d)
	grants := map[*Store]string{}
	for _, s := range []*Store{first, second} {
		grants[s] = acquire(t, s) // one writer for each store
		want(t, call(t, s, "user_intent", intent("r1", value, "k")), "ok")
		want(t, call(t, s, "user_commit", commit(grants[s], "r1", "stored", []object{write("k", 0, value)}, nil)), "ok")
	}
	want(t, call(t, second, "user_commit", commit(grants[first], "x", "none", []object{write("x", 0, "")}, nil)), "writer_lost")
	before := second.Fingerprint()
	want(t, call(t, first, "user_commit", decision(grants[first])), "ok")
	want(t, call(t, first, "user_release", object{"grant": grants[first]}), "ok")
	if second.Fingerprint() != before {
		t.Fatal("an erase in one store changed a different store")
	}
	if found := items(want(t, call(t, second, "user_get", object{"reads": []object{{"key": "k"}}}), "ok"))[0]; found["value"] != b64(value) {
		t.Fatalf("the record of the other store is %v", found)
	}
	want(t, call(t, second, "user_get", object{"reads": []object{{"key": "n"}}}), "unknown_user_key")
	want(t, call(t, second, "user_commit", commit(grants[second], "r3", "none", []object{write("k", 1, "next")}, nil)), "ok")
	// The other store has a later revision of the same key. The list of this store has its own current revision.
	want(t, call(t, second, "user_commit", commit(grants[second], "r5", "none", []object{write("n", 0, "1")}, nil)), "ok")
	want(t, call(t, second, "user_commit", commit(grants[second], "r6", "none", []object{write("n", 1, "2")}, nil)), "ok")
	if found := items(want(t, call(t, first, "user_list", object{"prefix": "n"}), "ok")); len(found) != 1 || found[0]["revision"] != 1.0 {
		t.Fatalf("the list is %v", found)
	}
	// A transaction that is open on one store does not stop a write of the other store.
	first.Update(context.Background(), func(user.Tx) {
		want(t, call(t, second, "user_intent", intent("r4", "input")), "ok")
	})
}

// A restore writes one new store. The store of the backup has the same store ID in the same database, and it does not change.
func TestARestoreChangesOneStore(t *testing.T) { // USR-ISO-2, USR-BAK-7, USR-BAK-8
	d := database(t)
	_, first := create(t, d)
	_, second := create(t, d)
	for _, s := range []*Store{first, second} {
		grant := acquire(t, s)
		want(t, call(t, s, "user_intent", intent("r1", value, "k")), "ok")
		want(t, call(t, s, "user_commit", commit(grant, "r1", "stored", []object{write("k", 0, value)}, nil)), "ok")
		want(t, call(t, s, "user_release", object{"grant": grant}), "ok")
	}
	key := b64(strings.Repeat("k", 32))
	exported := want(t, call(t, first, "user_export", object{"key": key}), "ok")
	before := []string{first.Fingerprint(), second.Fingerprint()}
	unchanged := func(after string) {
		t.Helper()
		if first.Fingerprint() != before[0] || second.Fingerprint() != before[1] {
			t.Fatalf("%s changed a different store", after)
		}
	}
	_, third := create(t, d)
	restore := object{"key": key, "file": items(exported)[0]["file"], "expected_store_id": exported["store_id"], "newest_generation": 1,
		"erase_list": []object{{"store_id": exported["store_id"], "key": "k", "revision": 1, "sequence": 9, "generation": exported["generation"]}}}
	want(t, call(t, second, "user_restore", restore), "store_not_empty")
	unchanged("a refused restore")
	restored := want(t, call(t, third, "user_restore", restore), "ok")
	unchanged("a restore with an erase list")
	if restored["store_id"] != exported["store_id"] || restored["generation"].(object)["number"] != 2.0 {
		t.Fatalf("the restored store is %v, %v", restored["store_id"], restored["generation"])
	}
	read := object{"reads": []object{{"key": "k"}}}
	want(t, call(t, third, "user_get", read), "record_erased")
	grant := acquire(t, third)
	want(t, call(t, third, "user_commit", commit(grant, "r2", "none", []object{write("n", 0, "new")}, nil)), "ok")
	unchanged("a commit after the restore")
	for _, s := range []*Store{first, second} {
		if found := items(want(t, call(t, s, "user_get", read), "ok"))[0]; found["value"] != b64(value) {
			t.Fatalf("the record of the other store is %v", found)
		}
	}
}

// The erase removes the value from each row of each table, in the text form of the row.
func TestAnEraseLeavesNoContentInARow(t *testing.T) { // USR-ERS-3
	ctx, d := context.Background(), database(t)
	_, s := create(t, d)
	count := func() (n int) {
		for _, table := range []string{"revisions", "requests", "erases"} {
			var found int
			if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM aavanam_user.`+table+` r WHERE store = $1 AND strpos(r::text, $2) > 0`, s.id,
				hex.EncodeToString([]byte(value))).Scan(&found); err != nil {
				t.Fatal(err)
			}
			n += found
		}
		return n
	}
	grant := acquire(t, s)
	want(t, call(t, s, "user_intent", intent("r1", value, "k")), "ok")
	linked := write("m", 0, value)
	linked["sources"] = []object{{"request": "r1"}} // the erase of k selects the request, and then this record (USR-ERS-2)
	want(t, call(t, s, "user_commit", commit(grant, "r1", "stored", []object{write("k", 0, value), linked}, nil)), "ok")
	if count() != 3 {
		t.Fatalf("%d rows have the value, so this test shows nothing", count())
	}
	if got := call(t, s, "user_info", object{}); got["cleanup"] != "complete" {
		t.Fatalf("cleanup %v before an erase", got["cleanup"])
	}
	erased := want(t, call(t, s, "user_commit", decision(grant)), "ok")
	if count() != 0 {
		t.Fatalf("%d rows have the value after the erase", count())
	}
	// PostgreSQL can keep the earlier row versions and its write-ahead log, so the store does not say `complete` (USR-SEA-10).
	if got := call(t, s, "user_info", object{}); erased["cleanup"] != "pending" || got["cleanup"] != "pending" {
		t.Fatalf("cleanup %v and %v after an erase", erased["cleanup"], got["cleanup"])
	}
	// A cleanup of the operator does not change the value.
	if _, err := d.pool.Exec(ctx, `VACUUM aavanam_user.revisions, aavanam_user.requests`); err != nil {
		t.Fatal(err)
	}
	if got := call(t, s, "user_info", object{}); got["cleanup"] != "pending" {
		t.Fatalf("cleanup %v after a vacuum", got["cleanup"])
	}
}

// cutting ends the connection of the transaction at one place in a commit.
type cutting struct {
	*Store
	pool  *pgxpool.Pool
	place string
}

type cuttingTx struct {
	user.Tx
	cut func(place string)
}

func (c cutting) Update(ctx context.Context, f func(user.Tx)) {
	c.Store.Update(ctx, func(t user.Tx) {
		f(cuttingTx{t, func(place string) {
			if place != c.place {
				return
			}
			var pid int
			raise(t.(*tx).q.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid))
			_, err := c.pool.Exec(ctx, `SELECT pg_terminate_backend($1)`, pid)
			raise(err)
		}})
	})
}

func (t cuttingTx) PutRevision(r user.Revision) { t.Tx.PutRevision(r); t.cut("revision") }
func (t cuttingTx) AddErase(e user.Erase)       { t.Tx.AddErase(e); t.cut("erase") }
func (t cuttingTx) PutRequest(r user.Request) {
	t.Tx.PutRequest(r)
	if r.State != user.Erased {
		t.cut("receipt")
	}
}

// A connection that ends in a commit leaves the state from before the commit. It does not end the grant, so a different
// writer does not get the role, and the holder can send the commit again.
func TestAConnectionThatEndsInACommit(t *testing.T) { // USR-CMT-8, USR-WRT-5
	d := database(t)
	_, s := create(t, d)
	grant := acquire(t, s)
	want(t, call(t, s, "user_commit", commit(grant, "r1", "none", []object{write("k", 0, value)}, nil)), "ok")
	before := s.Fingerprint()
	for _, place := range []string{"revision", "erase", "receipt"} {
		want(t, call(t, cutting{s, d.pool, place}, "user_commit", decision(grant)), "storage_error")
		if s.Fingerprint() != before {
			t.Fatalf("%s: the commit changed the store", place)
		}
		want(t, call(t, s, "user_acquire", object{"life": 60}), "writer_busy")
	}
	want(t, call(t, s, "user_commit", decision(grant)), "ok")
	if item := items(want(t, call(t, s, "user_commit", decision(grant)), "ok"))[0]; item["repeated"] != true {
		t.Fatalf("the retry wrote the commit again: %v", item)
	}
}

// The role goes to a different process, and the first process finds its grant lost at its next commit (USR-WRT-3). The
// check is in the transaction of the commit: here the grant changes while the commit waits for the lock of the store.
func TestACommitChecksTheRoleAfterItsWait(t *testing.T) { // USR-PRF-8, USR-WRT-3
	d := database(t)
	_, s := create(t, d)
	grant := acquire(t, s)
	result := make(chan object, 1)
	s.Update(context.Background(), func(tx user.Tx) {
		go func() {
			result <- call(t, s, "user_commit", commit(grant, "r1", "none", []object{write("k", 0, value)}, nil))
		}()
		for waiting := false; !waiting; time.Sleep(5 * time.Millisecond) {
			if err := d.pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE wait_event_type = 'Lock'
				AND query LIKE '%aavanam_user.stores WHERE id = $1 FOR UPDATE%' AND datname = current_database())`).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
		}
		h := tx.Head()
		h.Writer = "a different grant"
		tx.SetHead(h)
	})
	want(t, <-result, "writer_lost")
	if rows(t, d.pool, s.id) != 0 {
		t.Fatal("the commit of the lost grant wrote a row")
	}
}

// TestProcess is the body of a different server process of the tests below.
func TestProcess(t *testing.T) {
	name, role, arg := os.Getenv("USERPG_NAME"), os.Getenv("USERPG_ROLE"), os.Getenv("USERPG_ARG")
	if name == "" {
		t.Skip("only a different test starts this")
	}
	s, err := database(t).Store(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	switch role {
	case "acquire":
		fmt.Println("result:" + code(call(t, s, "user_acquire", object{"life": 60})))
	case "intents":
		for n := range 10 {
			for { // the input contains its own number (USR-REQ-9)
				number := int(call(t, s, "user_info", object{})["last_number"].(float64)) + 1
				request := intent(fmt.Sprintf("%s-%d", arg, n), fmt.Sprintf("event %d", number))
				request["number"] = number
				result := call(t, s, "user_intent", request)
				if code(result) == "ok" {
					break
				}
				want(t, result, "number_moved")
			}
		}
	}
}

// The connection of a writer ends, its life ends, and a different server process gets the role. The first process then gets a
// closed result for its commit, and nothing changes.
func TestADifferentProcessGetsTheRoleOfALostWriter(t *testing.T) { // USR-CMT-8, USR-WRT-4, USR-WRT-5
	d := database(t)
	name, s := create(t, d)
	first := want(t, call(t, s, "user_acquire", object{"life": 2}), "ok")["grant"].(string)
	started := time.Now()
	lost := commit(first, "r1", "none", []object{write("k", 0, value)}, nil)
	want(t, call(t, cutting{s, d.pool, "revision"}, "user_commit", lost), "storage_error")
	before := s.Fingerprint()
	other := func() string {
		c := exec.Command(os.Args[0], "-test.run=^TestProcess$")
		c.Env = append(os.Environ(), "USERPG_NAME="+name, "USERPG_ROLE=acquire")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return string(out)
	}
	for !strings.Contains(other(), "result:ok") { // the process gets writer_busy until the end of the life
		if time.Since(started) > 30*time.Second {
			t.Fatal("no other process gets the role after the end of the life")
		}
	}
	if time.Since(started) < 2*time.Second {
		t.Fatal("a different process got the role before the end of the life")
	}
	want(t, call(t, s, "user_commit", lost), "writer_lost")
	want(t, call(t, s, "user_acquire", object{"grant": first, "life": 60}), "writer_lost")
	if s.Fingerprint() != before {
		t.Fatal("the commit of the lost writer changed the store")
	}
}

func TestManyProcesses(t *testing.T) { // USR-PRF-8, USR-REQ-4, USR-REQ-9, USR-WRT-1
	d := database(t)
	name, s := create(t, d)
	outputs := func(role string) []string {
		var runs []*exec.Cmd
		var texts []*bytes.Buffer
		for n := range 4 {
			c, out := exec.Command(os.Args[0], "-test.run=^TestProcess$"), &bytes.Buffer{}
			c.Env = append(os.Environ(), "USERPG_NAME="+name, "USERPG_ROLE="+role, "USERPG_ARG="+fmt.Sprint(n))
			c.Stdout, c.Stderr = out, out
			if err := c.Start(); err != nil {
				t.Fatal(err)
			}
			runs, texts = append(runs, c), append(texts, out)
		}
		var out []string
		for n, c := range runs {
			if err := c.Wait(); err != nil {
				t.Fatalf("%s: %v\n%s", role, err, texts[n])
			}
			out = append(out, texts[n].String())
		}
		return out
	}
	outputs("intents")
	found := items(call(t, s, "user_requests", object{}))
	if len(found) != 40 {
		t.Fatalf("%d intents", len(found))
	}
	for n, i := range found {
		if i["number"] != float64(n+1) || i["intent"].(object)["input"] != b64(fmt.Sprintf("event %d", n+1)) {
			t.Fatalf("intent %d is %v", n+1, i)
		}
	}
	got := 0
	for _, text := range outputs("acquire") {
		if strings.Contains(text, "result:ok") {
			got++
		} else if !strings.Contains(text, "result:writer_busy") {
			t.Fatal(text)
		}
	}
	if got != 1 {
		t.Fatalf("%d processes have the writer role", got)
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	d := database(t)
	for range 2 {
		if err := migrate(context.Background(), d.pool); err != nil {
			t.Fatal(err)
		}
	}
	var version int
	if err := d.pool.QueryRow(context.Background(), `SELECT max(version) FROM aavanam_user.schema_migrations`).Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("version %d, error %v", version, err)
	}
}

func TestAStorageErrorHasNoValues(t *testing.T) { // USR-PRF-5, STS-MAL-1
	name, _ := create(t, database(t))
	d := database(t)
	s, err := d.Store(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	text, _ := json.Marshal(call(t, s, "user_intent", intent("r1", value)))
	if !strings.Contains(string(text), "storage_error") || strings.Contains(string(text), b64(value)) {
		t.Fatalf("the result is %s", text)
	}
}
