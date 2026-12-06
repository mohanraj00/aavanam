package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/storagetest"
)

// The flag --storage selects the storage. The default is PostgreSQL. The storage in memory has no context
// life, so --context-life with it is an error.
func TestStorageFlag(t *testing.T) {
	if o, err := parse(nil, io.Discard); err != nil || o.storage != "pg" {
		t.Errorf("the default storage: %+v %v", o, err)
	}
	if o, err := parse([]string{"--storage", "mem"}, io.Discard); err != nil || o.storage != "mem" {
		t.Errorf("--storage mem: %+v %v", o, err)
	}
	for _, args := range [][]string{{"--storage", "sqlite"}, {"--storage", ""}, {"--storage", "mem", "--context-life", "1h"},
		{"--storage", "mem", "--context-life", "0"}} {
		if _, err := parse(args, io.Discard); err == nil {
			t.Errorf("the arguments %v are not correct", args)
		}
	}
	if _, err := parse([]string{"--storage", "pg", "--context-life", "1h"}, io.Discard); err != nil {
		t.Errorf("--context-life with --storage pg: %v", err)
	}
}

// --storage mem with AAVANAM_PG_DSN set is an error, also with an empty value: one run has one storage. With
// no DSN, the storage is in memory, and the log says in one line that the data is lost at the stop.
func TestMemoryStorage(t *testing.T) {
	o := options1(t, "--storage", "mem")
	for _, dsn := range []string{"postgres://127.0.0.1/db", ""} {
		var log bytes.Buffer
		getenv := func(name string) (string, bool) { return dsn, name == "AAVANAM_PG_DSN" }
		if _, _, err := openStorage(context.Background(), o, getenv, &log); err == nil || !strings.Contains(err.Error(), "AAVANAM_PG_DSN") {
			t.Errorf("--storage mem with AAVANAM_PG_DSN=%q: %v", dsn, err)
		}
		if log.Len() != 0 {
			t.Errorf("a start that failed wrote to the log: %q", log.String())
		}
	}
	var log bytes.Buffer
	storage, closeStorage, err := openStorage(context.Background(), o, func(string) (string, bool) { return "", false }, &log)
	if err != nil {
		t.Fatal(err)
	}
	defer closeStorage()
	if _, ok := storage.(*memstore.Store); !ok {
		t.Errorf("the storage of --storage mem is %T", storage)
	}
	if lines := strings.Split(strings.TrimSpace(log.String()), "\n"); len(lines) != 1 || !strings.Contains(lines[0], "lost when the process stops") {
		t.Errorf("the start log: %q", log.String())
	}
}

// buffer is a log that a test reads while the service writes it.
type buffer struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

// serve runs the command until the end of the test or a call of the returned function. It returns the read URL
// and the log.
func serve(t *testing.T, args ...string) (string, *buffer, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	log := &buffer{}
	done := make(chan error, 1)
	go func() { done <- run(ctx, args, log) }()
	stop := func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("the run: %v", err)
		}
	}
	end := time.Now().Add(10 * time.Second)
	for time.Now().Before(end) {
		if _, address, found := strings.Cut(log.String(), "the read listener is at "); found {
			t.Cleanup(func() {
				if ctx.Err() == nil {
					stop()
				}
			})
			return strings.TrimSpace(address), log, stop
		}
		select {
		case err := <-done:
			t.Fatalf("the run stopped: %v %s", err, log.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	t.Fatalf("the read listener did not start: %s", log.String())
	return "", nil, nil
}

// The command with --storage mem has the gates, the sections, the policies, the read listener and the write
// socket of its flags (PUB-GAT-1, PUB-SEC-1, PUB-RCP-1, NET-TRN-5). After a stop and a new start, the store
// is empty.
func TestMemoryRun(t *testing.T) {
	t.Setenv("AAVANAM_PG_DSN", "")
	if err := os.Unsetenv("AAVANAM_PG_DSN"); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int64
	validator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}))
	defer validator.Close()
	socket := filepath.Join(folder(t), "w.sock")
	args := []string{"--storage", "mem", "--read-addr", "127.0.0.1:0", "--write-socket", socket, "--gate", "notes",
		"--section", "public=serving", "--policy", "accept=" + validator.URL + "/accept"}
	readURL, log, stop := serve(t, args...)
	if !strings.Contains(log.String(), "the storage is in memory") {
		t.Errorf("the start log: %q", log.String())
	}
	write, base := over(socket), "http://socket/v1/op/"
	const profile = `"descriptor_profile":"aavanam/base/v1"`
	_, body := post(t, write, base+"put", storagetest.Put([]string{`{` + profile + `,"kind":"binding-set"}`, storagetest.Source("alpha")}, "alpha"))
	unit := `{` + profile + `,"kind":"knowledge-unit","binding_set":"` + field(t, body, "ref") + `"}`
	_, body = post(t, write, base+"put", storagetest.Put([]string{unit}))
	units := `"units":["` + field(t, body, "ref") + `"]`
	receipt := `{` + profile + `,"kind":"receipt","producer":"p","payload":{"digest":"` + jsontext.Digest([]byte("r")) + `","media_type":"text/plain","size":1}}`
	_, body = post(t, write, base+"put", storagetest.Put([]string{receipt}, "r"))
	receiptRef := field(t, body, "ref")
	publish := func(collection string) (snapshot, result string) {
		_, body := post(t, write, base+"create_snapshot", `{"collection":"`+collection+`",`+units+`}`)
		snapshot = field(t, body, "ref")
		_, body = post(t, write, base+"create_candidate", `{"snapshot":"`+snapshot+`","policy":"accept","expected_head":null}`)
		_, result = post(t, write, base+"publish", `{"candidate":"`+field(t, body, "candidate")+`","receipt":"`+receiptRef+`"}`)
		return snapshot, result
	}
	if _, body := publish("notes"); !strings.Contains(body, "activation_required") || asked.Load() != 0 {
		t.Errorf("a publish in the gated collection of the flag: %s, %d validator calls", body, asked.Load())
	}
	head, body := publish("open")
	if field(t, body, "disposition") != "published" || asked.Load() != 1 {
		t.Errorf("a publish with the validator of the flag: %s, %d validator calls", body, asked.Load())
	}
	if _, body := post(t, http.DefaultClient, readURL+"/v1/op/publications", `{"collection":"open"}`); field(t, body, "head") != head {
		t.Errorf("a read of the new head on the read listener: %s", body)
	}
	stop()
	readURL, _, _ = serve(t, args...)
	if _, body := post(t, http.DefaultClient, readURL+"/v1/op/publications", `{"collection":"open"}`); strings.Contains(body, head) {
		t.Errorf("the store after a restart is not empty: %s", body)
	}
}
