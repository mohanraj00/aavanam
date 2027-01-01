package memstore

import (
	"context"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/ops"
	"github.com/mohanraj00/aavanam/backend/diagnostics"
)

// A read and an update that wait for a different update have a lock wait. A call with no wait has the lock wait 0.
// The storage in memory has no dependency.
func TestDiagnosticLockWait(t *testing.T) {
	for name, call := range map[string]func(ops.Session){
		"a read":    func(s ops.Session) { s.HasDeferred("a") },
		"an update": func(s ops.Session) { s.Update(func(ops.Tx) {}) },
	} {
		for _, hold := range []time.Duration{0, 50 * time.Millisecond} {
			s := New()
			inside, done := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				update(s, func(ops.Tx) { close(inside); time.Sleep(hold) })
			}()
			<-inside
			if hold == 0 {
				<-done
			}
			work := &diagnostics.Work{}
			call(s.Session(diagnostics.WithWork(context.Background(), work)))
			<-done
			out := diagnostics.NewOutcome(diagnostics.OK, "")
			work.Measure(&out)
			if out.LockWait < hold/2 || (hold == 0 && out.LockWait > 10*time.Millisecond) || out.Dependency != diagnostics.NotMeasured {
				t.Errorf("%s with a hold of %v: a lock wait of %v and a dependency time of %v", name, hold, out.LockWait, out.Dependency)
			}
		}
	}
}
