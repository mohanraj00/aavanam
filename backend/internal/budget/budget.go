// Package budget counts the bytes of a read result (NET-LIM-3).
package budget

import (
	"context"

	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/jsontext"
)

type resultLimitKey struct{}

// With sets the byte limit of a network read (NET-LIM-3).
func With(ctx context.Context, bytes int64) context.Context {
	return context.WithValue(ctx, resultLimitKey{}, bytes)
}

// Budget counts parts of a result. A nil budget has no limit.
type Budget struct {
	left int64
}

// Of starts a count for a call. It returns nil if the call has no limit.
func Of(ctx context.Context) *Budget {
	if ctx == nil {
		return nil
	}
	bytes, _ := ctx.Value(resultLimitKey{}).(int64)
	if bytes <= 0 {
		return nil
	}
	return &Budget{left: bytes}
}

// RepeatedReasons counts the JSON of reasons with one reference each. It uses the shorter code if
// the store can change a code to "removed" (REL-RMV-7). Escapes can only increase the byte length.
func (b *Budget) RepeatedReasons(code, ref string, count int) {
	if b == nil || count == 0 {
		return
	}
	b.Add(int64(len(`{"capabilities":[],"code":"","refs":[""]}`)+len(reasonCode(code, true))), count)
	b.Add(int64(len(ref)), count)
	b.Add(1, count-1)
}

func reasonCode(code string, hasRefs bool) string {
	if hasRefs && (code == "unknown_ref" || code == "not_in_context") {
		return "removed" // REL-RMV-7
	}
	return code
}

// Item counts a finished item. The envelope can have more bytes than this lower bound.
func (b *Budget) Item(item envelope.Item) {
	b.Add(int64(len(`{"reasons":[],"status":}`)), 1)
	b.String(item.Status)
	b.Add(1, max(0, len(item.Reasons)-1))
	for _, reason := range item.Reasons {
		b.Add(int64(len(`{"capabilities":[],"code":,"refs":[]}`)), 1)
		b.String(reasonCode(reason.Code, len(reason.Refs) > 0))
		b.strings(reason.Refs)
		b.strings(reason.Capabilities)
	}
	for _, field := range item.Fields {
		b.Add(2, 1) // comma and colon
		b.String(field.Key)
		b.Value(field.Val)
	}
}

// strings counts the contents of an array of strings. The caller counts the brackets.
func (b *Budget) strings(values []string) {
	b.Add(1, max(0, len(values)-1))
	for _, value := range values {
		b.String(value)
	}
}

// Add counts copies of bytes that the result will have. The division avoids overflow.
func (b *Budget) Add(bytes int64, copies int) {
	if b == nil || bytes == 0 {
		return
	}
	if int64(copies) > b.left/bytes {
		panic(envelope.Fail("incomplete_result")) // NET-LIM-3, STS-ENV-3 rule 3
	}
	b.left -= bytes * int64(copies)
}

// String counts a JSON string. JSON escapes can only increase its byte length.
func (b *Budget) String(s string) {
	b.Add(2, 1) // quotation marks
	b.Add(int64(len(s)), 1)
}

// Value counts a JSON value. It counts the text of each member and the fixed JSON syntax.
// The count is a lower bound because it uses the unescaped length of each string.
func (b *Budget) Value(v jsontext.Value) {
	switch v.Kind {
	case jsontext.String:
		b.String(v.Str)
	case jsontext.Number:
		b.Add(int64(len(jsontext.ESNumber(v.Num))), 1)
	case jsontext.Bool:
		if v.Bool {
			b.Add(4, 1)
		} else {
			b.Add(5, 1)
		}
	case jsontext.Array:
		b.Add(2, 1)
		b.Add(1, max(0, len(v.Arr)-1))
		for _, value := range v.Arr {
			b.Value(value)
		}
	case jsontext.Object:
		b.Add(2, 1)
		b.Add(1, max(0, len(v.Obj)-1))
		for _, member := range v.Obj {
			b.String(member.Key)
			b.Add(1, 1)
			b.Value(member.Val)
		}
	default:
		b.Add(4, 1) // null
	}
}
