package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
)

func end(t *testing.T, o *Observer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := o.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestBuckets(t *testing.T) {
	for n, want := range map[int64]Bucket{-1: "", 0: "0", 1: "le_1024", 1024: "le_1024", 1025: "le_16384", 1 << 26: "le_67108864", 1<<26 + 1: "gt_67108864"} {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %q, not %q", n, got, want)
		}
	}
	for n, want := range map[int64]Bucket{-1: "", 0: "0", 1: "le_1", 2: "le_10", 10000: "le_10000", 10001: "gt_10000"} {
		if got := Count(n); got != want {
			t.Errorf("Count(%d) = %q, not %q", n, got, want)
		}
	}
}

// A name, a code and a result that are not in the closed sets do not go to the sink.
func TestClosedSets(t *testing.T) {
	var lines bytes.Buffer
	o := New(JSONLines(&lines), 0)
	o.Start(OperationLayer, "secret-name").End(NewOutcome("secret-result", "secret-code"))
	end(t, o)
	want := `{"schema":"aavanam-diagnostics/v1","layer":"operation","operation":"other","stage":"other","result":"failed","code":"other",`
	if got := lines.String(); !strings.HasPrefix(got, want) || strings.Contains(got, "secret") {
		t.Errorf("the line is %s", got)
	}
	var event map[string]any
	if err := json.Unmarshal(lines.Bytes(), &event); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"queue_wait_us", "lock_wait_us", "dependency_us", "request_bytes", "result_bytes", "items", "items_not_ok"} {
		if value, has := event[name]; !has || value != nil {
			t.Errorf("%s is %v, not null: an attempt did not measure it", name, value)
		}
	}
}

func TestOutcomeOf(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	failure := func(code string) envelope.Envelope {
		return envelope.New(jsontext.S("read"), envelope.StatusOf(code), envelope.R(code)).WithItems(nil)
	}
	for _, c := range []struct {
		name   string
		ctx    context.Context
		e      envelope.Envelope
		result Result
		code   string
	}{
		{"ok", context.Background(), envelope.New(jsontext.S("read"), "ok"), OK, ""},
		{"ok before the cancel", cancelled, envelope.New(jsontext.S("read"), "ok"), OK, ""},
		{"partial", context.Background(), failure("items_not_ok"), Partial, "items_not_ok"},
		{"refused", context.Background(), failure("unknown_ref"), Refused, "unknown_ref"},
		{"refused before the cancel", cancelled, failure("unknown_ref"), Refused, "unknown_ref"},
		{"timed out", context.Background(), failure("deadline_exceeded"), TimedOut, "deadline_exceeded"},
		{"storage fault", context.Background(), failure("storage_error"), Failed, "storage_error"},
		{"cancelled", cancelled, failure("storage_error"), Cancelled, CodeCancelled},
	} {
		if out := OutcomeOf(c.ctx, c.e); out.Result != c.result || out.Code != c.code {
			t.Errorf("%s: %s %q, not %s %q", c.name, out.Result, out.Code, c.result, c.code)
		}
	}
}

// A sink that does not return blocks no attempt. The counts have each attempt, and each event is delivered, dropped
// or failed.
func TestSlowSink(t *testing.T) {
	release := make(chan struct{})
	o := New(func(Event) error { <-release; return nil }, 4)
	const calls = 100
	var wait sync.WaitGroup
	for range calls {
		wait.Go(func() { o.Start(OperationLayer, "read").End(NewOutcome(OK, "")) })
	}
	wait.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if err := o.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the close of a slow observer gives %v", err)
	}
	o.Start(OperationLayer, "read").End(NewOutcome(OK, "")) // after the close
	close(release)
	end(t, o)
	s := o.Snapshot()
	if c := s.Operations[0]; len(s.Operations) != 1 || c.Started != calls+1 || c.Completed[OK] != calls+1 || c.Unfinished != 0 {
		t.Errorf("the counts are %+v", s.Operations)
	}
	if s.Delivered+s.Dropped != calls+1 || s.Delivered < 4 || s.Delivered > 5 || s.Failed != 0 {
		t.Errorf("%d delivered, %d dropped, %d failed", s.Delivered, s.Dropped, s.Failed)
	}
}

func TestFailedSink(t *testing.T) {
	n := 0
	o := New(func(Event) error {
		n++
		if n%2 == 0 {
			panic("no")
		}
		return errors.New("no")
	}, 0)
	for range 10 {
		o.Start(RequestLayer, "export").End(NewOutcome(Refused, "bundle_incomplete"))
	}
	end(t, o)
	if s := o.Snapshot(); s.Failed != 10 || s.Delivered+s.Dropped != 0 || s.Operations[0].Completed[Refused] != 10 {
		t.Errorf("the counts are %+v", s)
	}
}

func TestUnfinishedAttempt(t *testing.T) {
	o := New(nil, 0)
	attempt := o.Start(OperationLayer, "import")
	if c := o.Snapshot().Operations[0]; c.Started != 1 || c.Unfinished != 1 {
		t.Errorf("before the end: %+v", c)
	}
	attempt.End(NewOutcome(Cancelled, CodeCancelled))
	if c := o.Snapshot().Operations[0]; c.Unfinished != 0 || c.Completed[Cancelled] != 1 {
		t.Errorf("after the end: %+v", c)
	}
}

func TestDisabledObserver(t *testing.T) {
	var o *Observer
	var w *Work
	if n := testing.AllocsPerRun(100, func() {
		o.Start(OperationLayer, "read").End(Outcome{})
		w.LockWait(w.Now())
		w.Dependency(w.Now())
	}); n != 0 {
		t.Errorf("a disabled observer makes %v allocations", n)
	}
	end(t, o)
	if s := o.Snapshot(); len(s.Operations) != 0 {
		t.Errorf("the counts are %+v", s)
	}
}
