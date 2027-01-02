// Package diagnostics has the optional diagnostic interface of a store. An event tells the result, the time and
// the size of one attempt. Each field is a name of a closed set, a bucket or a time. Thus an event cannot have a
// record value, a reference, a context identity, a query, a URL or an error message.
//
// The backend and the device store give the same events, because the dispatch of package ops makes them. The
// document docs/design/diagnostics.md gives the schema. The package is experimental (docs/COMPATIBILITY.md).
package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
)

// Schema is the identity of the event schema.
const Schema = "aavanam-diagnostics/v1"

// Layer tells which attempt an event describes.
type Layer string

// The layers. A call over the network gives an event of each layer. A call of an embedded store gives an event of
// the operation layer only.
const (
	OperationLayer Layer = "operation" // one call of an operation of the store, until its work ends
	RequestLayer   Layer = "request"   // one network request for an operation, until its response ends
)

// Result is the result of one attempt.
type Result string

// The results.
const (
	OK        Result = "ok"
	Partial   Result = "partial"
	Refused   Result = "refused"   // a typed outcome that is not a success
	TimedOut  Result = "timed_out" // the deadline stopped the attempt
	Cancelled Result = "cancelled" // the caller stopped the attempt
	Failed    Result = "failed"    // a storage fault or a defect
)

var results = [...]Result{OK, Partial, Refused, TimedOut, Cancelled, Failed}

// The codes that are not in a reason table.
const (
	CodeCancelled         = "cancelled"          // the caller stopped the attempt
	CodeNotInBinding      = "not_in_binding"     // NET-SCP-3
	CodeRequestTooLarge   = "request_too_large"  // NET-LIM-1
	CodeRequestIncomplete = "request_incomplete" // the client did not send the body that it declared
	codeOther             = "other"
)

var ownCodes = map[string]bool{CodeCancelled: true, CodeNotInBinding: true, CodeRequestTooLarge: true, CodeRequestIncomplete: true}

// Other is the operation name of an event for a name that no store has.
const Other = "other"

// stages has the stage of each operation of the operation tables.
var stages = map[string]string{
	"open_context": "open", "close_context": "open",

	"list_items": "list", "publications": "list", "removals": "list", "snapshot_changes": "list", "item_history": "list",
	"producer_keys": "list", "producer_logs": "list", "producer_removals": "list",

	"read": "read", "get": "read", "query_data": "read", "context_bundle": "read", "evidence": "read", "coverage": "read",
	"observations": "read", "render": "read", "compare": "read", "impact": "read", "stale_inputs": "read", "stale_inputs_many": "read",
	"active_set": "read", "producer_get": "read", "producer_read": "read",

	"read_many": "read_many",

	"search": "search", "search_text": "search", "semantic_search": "search",

	"export": "export",
	"import": "import",

	"create_snapshot": "publication", "create_candidate": "publication", "publish": "publication",

	"put": "write", "remove": "write", "gc_collect": "write", "activate_set": "write", "execution_inputs": "write",
	"build_inputs": "write", "producer_put": "write", "producer_append": "write", "producer_forget": "write",
	"declare_statement_root": "write", "rotate_statement_keys": "write",
}

// StageOf returns the stage of an operation. A name that is not in an operation table gives Other.
func StageOf(operation string) string {
	if stage, ok := stages[operation]; ok {
		return stage
	}
	return Other
}

// NotMeasured is the value of a time or of a size that the attempt did not measure. It is never zero.
const NotMeasured = -1

// Bucket is the bucket of a size or of a count. The empty bucket is a value that the attempt did not measure.
type Bucket string

type bound struct {
	limit int64
	name  Bucket
}

var byteBounds = []bound{{0, "0"}, {1 << 10, "le_1024"}, {1 << 14, "le_16384"}, {1 << 18, "le_262144"},
	{1 << 22, "le_4194304"}, {1 << 26, "le_67108864"}}

var countBounds = []bound{{0, "0"}, {1, "le_1"}, {10, "le_10"}, {100, "le_100"}, {1000, "le_1000"}, {10000, "le_10000"}}

func bucket(n int64, bounds []bound, more Bucket) Bucket {
	if n < 0 {
		return ""
	}
	for _, b := range bounds {
		if n <= b.limit {
			return b.name
		}
	}
	return more
}

// Bytes returns the bucket of a number of bytes.
func Bytes(n int64) Bucket { return bucket(n, byteBounds, "gt_67108864") }

// Count returns the bucket of a number of items.
func Count(n int64) Bucket { return bucket(n, countBounds, "gt_10000") }

// Outcome is the end of one attempt. Use NewOutcome or OutcomeOf, because a zero size is a measured size.
type Outcome struct {
	Result Result
	Code   string // the first reason code, or "" for no reason

	RequestBytes, ResultBytes       int64
	Items, ItemsNotOK               int64
	QueueWait, LockWait, Dependency time.Duration
}

// NewOutcome returns an outcome that has no measured size and no measured time.
func NewOutcome(result Result, code string) Outcome {
	return Outcome{Result: result, Code: code, RequestBytes: NotMeasured, ResultBytes: NotMeasured, Items: NotMeasured,
		ItemsNotOK: NotMeasured, QueueWait: NotMeasured, LockWait: NotMeasured, Dependency: NotMeasured}
}

// OutcomeOf returns the outcome of an envelope. ctx is the context of the caller: an envelope has no code for a
// call that the caller cancelled, so such a call has `storage_error` in its envelope and Cancelled here.
func OutcomeOf(ctx context.Context, e envelope.Envelope) Outcome {
	code := ""
	if len(e.Reasons) > 0 {
		code = e.Reasons[0].Code
	}
	result := Refused
	switch {
	case e.Status == "ok":
		result = OK
	case e.Status == "partial":
		result = Partial
	case code == "deadline_exceeded":
		result = TimedOut
	case code == "storage_error":
		result = Failed
		if errors.Is(ctx.Err(), context.Canceled) {
			result, code = Cancelled, CodeCancelled
		}
	}
	out := NewOutcome(result, code)
	if e.HasItems {
		out.Items, out.ItemsNotOK = int64(len(e.Items)), 0
		for i := range e.Items {
			if e.Items[i].Status != "ok" {
				out.ItemsNotOK++
			}
		}
	}
	return out
}

// Event is one completed attempt.
type Event struct {
	Layer     Layer
	Operation string
	Stage     string
	Result    Result
	Code      string

	Elapsed time.Duration // the monotonic clock
	// QueueWait is the wait for a place of the read listener. LockWait is the wait for a lock of the storage.
	// Dependency is the time in the database and in a validator. Each one is NotMeasured if the layer or the
	// storage does not measure it.
	QueueWait, LockWait, Dependency time.Duration

	RequestBytes, ResultBytes Bucket
	Items, ItemsNotOK         Bucket
}

func micros(d time.Duration) *int64 {
	if d < 0 {
		return nil
	}
	n := d.Microseconds()
	return &n
}

func label(b Bucket) *Bucket {
	if b == "" {
		return nil
	}
	return &b
}

// MarshalJSON gives the JSON form of the schema. A value that is not measured is null.
func (e Event) MarshalJSON() ([]byte, error) {
	var code *string
	if e.Code != "" {
		code = &e.Code
	}
	return json.Marshal(struct {
		Schema       string  `json:"schema"`
		Layer        Layer   `json:"layer"`
		Operation    string  `json:"operation"`
		Stage        string  `json:"stage"`
		Result       Result  `json:"result"`
		Code         *string `json:"code"`
		Elapsed      *int64  `json:"elapsed_us"`
		QueueWait    *int64  `json:"queue_wait_us"`
		LockWait     *int64  `json:"lock_wait_us"`
		Dependency   *int64  `json:"dependency_us"`
		RequestBytes *Bucket `json:"request_bytes"`
		ResultBytes  *Bucket `json:"result_bytes"`
		Items        *Bucket `json:"items"`
		ItemsNotOK   *Bucket `json:"items_not_ok"`
	}{Schema, e.Layer, e.Operation, e.Stage, e.Result, code, micros(e.Elapsed), micros(e.QueueWait), micros(e.LockWait),
		micros(e.Dependency), label(e.RequestBytes), label(e.ResultBytes), label(e.Items), label(e.ItemsNotOK)})
}
