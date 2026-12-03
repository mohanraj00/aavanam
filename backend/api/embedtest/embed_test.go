// Package embedtest_test has the test of a store that an application embeds. It is not in the folder of
// package api, so a module that imports package api does not get the PostgreSQL driver from its tests.
package embedtest_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mohanraj00/aavanam/backend/api"
	"github.com/mohanraj00/aavanam/backend/core/canon"
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/pg"
)

// An application that embeds the store imports only stable packages: api.Registry, pg.Open and ops.New
// give a writer store, and Store.Call runs a write and a read. The test needs AAVANAM_PG_DSN. It uses a new
// schema of that database, so it does not change the rows of the other tests. pgx only makes that schema.
func TestEmbeddedStoreOnPostgreSQL(t *testing.T) {
	dsn := os.Getenv("AAVANAM_PG_DSN")
	if dsn == "" {
		t.Skip("AAVANAM_PG_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	storage, err := pg.Open(ctx, schemaDSN(t, ctx, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer storage.Close()
	store := ops.New(ops.Writer, storage, api.Registry())

	const profile = `"descriptor_profile":"aavanam/base/v1"`
	data := "alpha"
	source := `{` + profile + `,"kind":"source","payload":{"digest":"` + jsontext.Digest([]byte(data)) +
		`","media_type":"text/plain","size":` + strconv.Itoa(len(data)) + `}}`
	set := `{` + profile + `,"kind":"binding-set"}`
	put := call(t, store, "put", `{"descriptors":[`+strconv.Quote(source)+`,`+strconv.Quote(set)+`],"payloads":{"`+
		jsontext.Digest([]byte(data))+`":"`+base64.StdEncoding.EncodeToString([]byte(data))+`"}}`)
	setRef := field(t, put.Items[1], "ref")
	unit := `{` + profile + `,"kind":"knowledge-unit","binding_set":"` + setRef + `"}`
	unitRef := field(t, call(t, store, "put", `{"descriptors":[`+strconv.Quote(unit)+`]}`).Items[0], "ref")
	snapshot := field(t, call(t, store, "create_snapshot", `{"collection":"c","units":["`+unitRef+`"]}`).Items[0], "ref")

	opened := call(t, store, "open_context", `{"roots":["`+snapshot+`"]}`)
	got := call(t, store, "get", `{"context":"`+opened.Context.Str+`","refs":["`+unitRef+`","`+setRef+`"]}`)
	if len(got.Items) != 2 {
		t.Fatalf("get gave %d items", len(got.Items))
	}
	for n, want := range []string{unitRef, setRef} {
		if item := got.Items[n]; item.Status != "ok" || field(t, item, "ref") != want {
			t.Errorf("get item %d: %s", n, canon.Canonical(item.Value()))
		}
	}
}

// call runs one operation and requires the status `ok`.
func call(t *testing.T, store *ops.Store, operation, request string) envelope.Envelope {
	t.Helper()
	e := store.Call(context.Background(), jsontext.S(operation), []byte(request))
	if e.Status != "ok" {
		t.Fatalf("%s: %s", operation, e.JSON())
	}
	return e
}

// field returns the text of a field of an item.
func field(t *testing.T, item envelope.Item, name string) string {
	t.Helper()
	for _, m := range item.Fields {
		if m.Key == name && m.Val.Kind == jsontext.String {
			return m.Val.Str
		}
	}
	t.Fatalf("the item has no text field %q: %s", name, canon.Canonical(item.Value()))
	return ""
}

// schemaDSN makes a new schema in the database of dsn and returns a DSN whose search path is that schema.
// The test removes the schema at its end.
func schemaDSN(t *testing.T, ctx context.Context, dsn string) string {
	t.Helper()
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	schema := "api_embed_" + hex.EncodeToString(suffix)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		return u.String()
	}
	return dsn + " search_path=" + schema
}
