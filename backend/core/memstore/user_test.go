package memstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/storagetest"
	"github.com/mohanraj00/aavanam/backend/core/user"
)

func TestUserStorage(t *testing.T) {
	storagetest.User(t, func(*testing.T) storagetest.UserBacking { return NewUser() })
}

// A call waits for an update of a different call, and its deadline comes in the wait. The call then does no work.
func TestAUserCallWhoseDeadlineComesInTheWait(t *testing.T) {
	calls := map[string]func(*User, context.Context, func(user.Tx)){"read": (*User).View, "write": (*User).Update}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			s := NewUser()
			locked, release := make(chan struct{}), make(chan struct{})
			go s.Update(context.Background(), func(user.Tx) { close(locked); <-release })
			<-locked
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			ran, raised := false, make(chan any, 1)
			go func() {
				defer func() { raised <- recover() }()
				call(s, ctx, func(user.Tx) { ran = true })
			}()
			<-ctx.Done()
			time.Sleep(20 * time.Millisecond) // the call is in its wait
			close(release)
			if got := <-raised; got == nil || ran {
				t.Fatalf("the call gave %v, and its work ran: %v", got, ran)
			} else if err, ok := got.(error); ok && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("the call gave %v", err)
			}
			done := false
			call(s, context.Background(), func(user.Tx) { done = true }) // the lock is free again
			if !done {
				t.Fatal("the next call did no work")
			}
		})
	}
}
