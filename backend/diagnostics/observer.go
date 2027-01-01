package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
)

// Sink gets the events of an observer, one at a time, in one goroutine of the observer.
type Sink func(Event) error

// DefaultQueue is the number of events that wait for the sink, if New gets no number.
const DefaultQueue = 1024

// Observer counts each attempt and gives each completed attempt to its sink. A call never waits for the sink. If
// the queue is full, the observer drops the event and counts it. An error or a panic of the sink has an effect on
// the count of the failed events only. A nil Observer is a disabled observer.
type Observer struct {
	counts map[countKey]*counter // the keys do not change after New

	mu     sync.RWMutex // protects the close of queue
	closed bool
	queue  chan Event
	done   chan struct{}

	delivered, dropped, failed atomic.Uint64
}

type countKey struct {
	layer     Layer
	operation string
}

type counter struct {
	started   atomic.Uint64
	completed [len(results)]atomic.Uint64
}

// New returns an observer. A nil sink gives an observer that only counts. queue is the number of events that can
// wait for the sink. A number less than 1 is DefaultQueue.
func New(sink Sink, queue int) *Observer {
	o := &Observer{counts: map[countKey]*counter{}}
	for _, layer := range []Layer{OperationLayer, RequestLayer} {
		for operation := range stages {
			o.counts[countKey{layer, operation}] = &counter{}
		}
		o.counts[countKey{layer, Other}] = &counter{}
	}
	if sink == nil {
		return o
	}
	if queue < 1 {
		queue = DefaultQueue
	}
	o.queue, o.done = make(chan Event, queue), make(chan struct{})
	go func() {
		defer close(o.done)
		for event := range o.queue {
			o.deliver(sink, event)
		}
	}()
	return o
}

func (o *Observer) deliver(sink Sink, event Event) {
	ok := false
	defer func() {
		_ = recover()
		if ok {
			o.delivered.Add(1)
		} else {
			o.failed.Add(1)
		}
	}()
	ok = sink(event) == nil
}

// Close gives the events that wait to the sink, and stops the observer. It stops to wait when ctx ends. A later
// attempt is in the counts, and its event is a dropped event.
func (o *Observer) Close(ctx context.Context) error {
	if o == nil || o.queue == nil {
		return nil
	}
	o.mu.Lock()
	if !o.closed {
		o.closed = true
		close(o.queue)
	}
	o.mu.Unlock()
	select {
	case <-o.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Attempt is one started attempt. The zero Attempt is an attempt of a disabled observer.
type Attempt struct {
	observer  *Observer
	counter   *counter
	layer     Layer
	operation string
	start     time.Time
}

// Start counts a started attempt. A name that is not in an operation table becomes Other. The caller calls End one
// time.
func (o *Observer) Start(layer Layer, operation string) Attempt {
	if o == nil {
		return Attempt{}
	}
	c, known := o.counts[countKey{layer, operation}]
	if !known {
		operation = Other
		c = o.counts[countKey{layer, Other}]
	}
	c.started.Add(1)
	return Attempt{observer: o, counter: c, layer: layer, operation: operation, start: time.Now()}
}

// End counts the completed attempt and gives its event to the queue.
func (a Attempt) End(out Outcome) {
	o := a.observer
	if o == nil {
		return
	}
	elapsed := time.Since(a.start)
	n := len(results) - 1 // a result that is not in the closed set is Failed
	for i, result := range results {
		if out.Result == result {
			n = i
		}
	}
	a.counter.completed[n].Add(1)
	if o.queue == nil {
		return
	}
	code := out.Code
	if code != "" && !ownCodes[code] && !envelope.Known(code) {
		code = codeOther
	}
	event := Event{Layer: a.layer, Operation: a.operation, Stage: StageOf(a.operation), Result: results[n], Code: code,
		Elapsed: elapsed, QueueWait: out.QueueWait, LockWait: out.LockWait, Dependency: out.Dependency,
		RequestBytes: Bytes(out.RequestBytes), ResultBytes: Bytes(out.ResultBytes),
		Items: Count(out.Items), ItemsNotOK: Count(out.ItemsNotOK)}
	o.mu.RLock()
	defer o.mu.RUnlock()
	if o.closed {
		o.dropped.Add(1)
		return
	}
	select {
	case o.queue <- event:
	default:
		o.dropped.Add(1)
	}
}

// OperationCounts has the counts of one operation in one layer.
type OperationCounts struct {
	Layer     Layer             `json:"layer"`
	Operation string            `json:"operation"`
	Started   uint64            `json:"started"`
	Completed map[Result]uint64 `json:"completed"`
	// Unfinished is the number of the started attempts that did not complete before the snapshot.
	Unfinished uint64 `json:"unfinished"`
}

// Snapshot has the counts of an observer. They are complete also if the sink is slow or fails.
type Snapshot struct {
	Schema     string            `json:"schema"`
	Operations []OperationCounts `json:"operations"`
	Delivered  uint64            `json:"delivered"`
	Dropped    uint64            `json:"dropped"`
	Failed     uint64            `json:"failed"`
}

// Snapshot returns the counts of each operation with an attempt, in the order of the layer and of the name.
func (o *Observer) Snapshot() Snapshot {
	out := Snapshot{Schema: Schema, Operations: []OperationCounts{}}
	if o == nil {
		return out
	}
	out.Delivered, out.Dropped, out.Failed = o.delivered.Load(), o.dropped.Load(), o.failed.Load()
	for key, c := range o.counts {
		counts := OperationCounts{Layer: key.layer, Operation: key.operation, Completed: map[Result]uint64{}}
		var completed uint64
		for n := range results { // before the started count, so the difference is never negative
			if count := c.completed[n].Load(); count > 0 {
				counts.Completed[results[n]] = count
				completed += count
			}
		}
		if counts.Started = c.started.Load(); counts.Started == 0 {
			continue
		}
		counts.Unfinished = counts.Started - completed
		out.Operations = append(out.Operations, counts)
	}
	sort.Slice(out.Operations, func(i, j int) bool {
		a, b := out.Operations[i], out.Operations[j]
		if a.Layer != b.Layer {
			return a.Layer < b.Layer
		}
		return a.Operation < b.Operation
	})
	return out
}

// JSONLines returns a sink that writes one JSON object for each event, with a line end. It is the example adapter
// for the backend and for the device store.
func JSONLines(w io.Writer) Sink {
	return func(event Event) error {
		line, err := json.Marshal(event)
		if err != nil {
			return errors.New("the event has no JSON form")
		}
		_, err = w.Write(append(line, '\n'))
		return err
	}
}
