package pg

import (
	"context"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/diagnostics"
)

// A wait for the lock of a different update is a lock wait, and a slow statement is dependency time.
func TestDiagnosticTimes(t *testing.T) {
	s := open(t)
	const hold = 200 * time.Millisecond
	for name, lock := range map[string]func(tx ops.Tx){
		"a collection lock": func(tx ops.Tx) { tx.LockCollections([]string{"c"}) },
		"a digest lock":     func(tx ops.Tx) { tx.LockDigests([]string{refA}) },
		"a producer lock":   func(tx ops.Tx) { tx.(ops.ProducerLock).LockProducer("p") },
		"the removal lock":  func(tx ops.Tx) { tx.(ops.RemovalGate).LockRemoval() },
	} {
		inside, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			update(s, func(tx ops.Tx) {
				lock(tx)
				close(inside)
				time.Sleep(hold)
			})
		}()
		<-inside
		work := &diagnostics.Work{}
		s.Session(diagnostics.WithWork(context.Background(), work)).Update(lock)
		<-done
		out := diagnostics.NewOutcome(diagnostics.OK, "")
		work.Measure(&out)
		if out.LockWait < hold/2 || out.Dependency <= 0 || out.Dependency >= hold/2 {
			t.Errorf("%s: a lock wait of %v and a dependency time of %v", name, out.LockWait, out.Dependency)
		}
	}
	work := &diagnostics.Work{}
	s.Session(diagnostics.WithWork(context.Background(), work)).(session).exec(`SELECT pg_sleep(0.2)`)
	out := diagnostics.NewOutcome(diagnostics.OK, "")
	work.Measure(&out)
	if out.LockWait != 0 || out.Dependency < hold {
		t.Errorf("a slow statement: a lock wait of %v and a dependency time of %v", out.LockWait, out.Dependency)
	}
}

// A statement that the caller cancels makes a cancelled attempt, and a statement at the deadline makes a timed-out
// attempt.
func TestDiagnosticsOfAStoppedStatement(t *testing.T) {
	s := open(t)
	registry := ops.NewRegistry()
	registry.Handle("read", func(c *ops.Call) envelope.Envelope {
		c.S.(session).exec(`SELECT pg_sleep(5)`)
		return c.Envelope("ok", nil, nil)
	})
	store := ops.New(ops.Writer, s, registry)
	store.Observer = diagnostics.New(nil, 0)
	call := func(ctx context.Context) { store.Call(ctx, jsontext.S("read"), []byte(`{}`)) }
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	call(ctx)
	ctx, cancel = context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	call(ctx)
	counts := store.Observer.Snapshot().Operations[0]
	if counts.Started != 2 || counts.Completed[diagnostics.Cancelled] != 1 || counts.Completed[diagnostics.TimedOut] != 1 {
		t.Errorf("the counts are %+v", counts)
	}
}
