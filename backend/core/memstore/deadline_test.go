package memstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// fault runs f and returns the storage fault that it raised.
func fault(f func()) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = p.(*ops.Fault)
		}
	}()
	f()
	return nil
}

// A call waits for an update of a different call, and its deadline comes in the wait. The call then reads and writes
// nothing (#309, NET-LIM-2, STS-MAL-2). The same call with no deadline completes after the wait.
func TestADeadlineInTheWaitForAnUpdate(t *testing.T) {
	const ref = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	calls := map[string]func(s ops.Session){
		"read":  func(s ops.Session) { s.Object(ref) },
		"write": func(s ops.Session) { s.Update(func(tx ops.Tx) { tx.PutBlob(ref, []byte("late")) }) },
	}
	for name, call := range calls {
		for _, limited := range []bool{true, false} {
			s := New()
			ctx, cancel := context.WithCancel(context.Background())
			if limited {
				ctx, cancel = context.WithTimeout(context.Background(), 20*time.Millisecond)
			}
			defer cancel()
			held, done := make(chan struct{}), make(chan error, 1)
			go func() {
				<-held
				done <- fault(func() { call(s.Session(ctx)) })
			}()
			update(s, func(ops.Tx) {
				close(held)
				if limited {
					<-ctx.Done()
				}
				time.Sleep(20 * time.Millisecond) // the call is in its wait
			})
			err := <-done
			if limited != errors.Is(err, context.DeadlineExceeded) || (!limited && err != nil) {
				t.Errorf("%s, limited %v: the call gives %v", name, limited, err)
			}
			if _, has := s.Session(context.Background()).Blob(ref); has != (name == "write" && !limited) {
				t.Errorf("%s, limited %v: the store has the bytes: %v", name, limited, has)
			}
		}
	}
}

// The deadline comes in the update, before its commit. The store then keeps the state of before the update.
func TestADeadlineInAnUpdate(t *testing.T) { // STS-MAL-2
	const ref = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	s := New()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	err := fault(func() {
		s.Session(ctx).Update(func(tx ops.Tx) {
			tx.PutBlob(ref, []byte("late"))
			<-ctx.Done()
		})
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the update gives %v", err)
	}
	if _, has := s.Session(context.Background()).Blob(ref); has {
		t.Error("the update changed the store after its deadline")
	}
}

// A call on a local output store has the lock of its device store also. If its deadline comes in the wait for the output
// store, it gives back the lock of the device store. If not, the next update of the device store does not end.
func TestADeadlineInTheWaitForAnOutputStore(t *testing.T) {
	device := New()
	output := device.Output()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	output.mu.Lock()
	done := make(chan error, 1)
	go func() { done <- fault(func() { output.Session(ctx).Blob("absent") }) }()
	<-ctx.Done()
	time.Sleep(20 * time.Millisecond)
	output.mu.Unlock()
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the read gives %v", err)
	}
	if !device.mu.TryLock() {
		t.Error("the stopped read kept the lock of the device store")
	}
}
