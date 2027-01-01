package diagnostics

import (
	"context"
	"sync/atomic"
	"time"
)

// Work adds the lock waits and the dependency times of one call. A storage gets it from the context of its session.
// Each method accepts a nil Work, and then it does nothing. Two intervals must not overlap, or the sum counts the
// same time two times.
type Work struct {
	lock, dependency                 atomic.Int64
	measuresLock, measuresDependency atomic.Bool
}

type workKey struct{}

// WithWork returns a context that has a Work.
func WithWork(ctx context.Context, w *Work) context.Context {
	return context.WithValue(ctx, workKey{}, w)
}

// WorkOf returns the Work of a context, or nil if no observer needs it.
func WorkOf(ctx context.Context) *Work {
	w, _ := ctx.Value(workKey{}).(*Work)
	return w
}

// MeasuresLock tells that the storage of the call measures its lock waits.
func (w *Work) MeasuresLock() {
	if w != nil {
		w.measuresLock.Store(true)
	}
}

// MeasuresDependency tells that the call measures its dependency time.
func (w *Work) MeasuresDependency() {
	if w != nil {
		w.measuresDependency.Store(true)
	}
}

// Now returns the start of an interval.
func (w *Work) Now() time.Time {
	if w == nil {
		return time.Time{}
	}
	return time.Now()
}

// LockWait adds the interval from start to now to the lock wait. `defer w.LockWait(w.Now())` measures a function.
func (w *Work) LockWait(start time.Time) {
	if w != nil {
		w.lock.Add(int64(time.Since(start)))
	}
}

// Dependency adds the interval from start to now to the dependency time.
func (w *Work) Dependency(start time.Time) {
	if w != nil {
		w.dependency.Add(int64(time.Since(start)))
	}
}

// Measure writes the times of the call to an outcome.
func (w *Work) Measure(out *Outcome) {
	if w == nil {
		return
	}
	if w.measuresLock.Load() {
		out.LockWait = time.Duration(w.lock.Load())
	}
	if w.measuresDependency.Load() {
		out.Dependency = time.Duration(w.dependency.Load())
	}
}
