package text

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// separatorText has the ranges of CRD-TXT-12, as the document gives them.
//
//go:embed separators.txt
var separatorText string

// separators has the two ends of each range of separatorText, in ascending order.
var separators = func() [][2]rune {
	var out [][2]rune
	for _, part := range strings.Fields(separatorText) {
		first, last, ok := strings.Cut(part, "-")
		if !ok {
			last = first
		}
		var ends [2]rune
		for i, s := range []string{first, last} {
			if _, err := fmt.Sscanf(s, "%X", &ends[i]); err != nil {
				panic(fmt.Sprintf("the separator range %q: %v", part, err))
			}
		}
		out = append(out, ends)
	}
	return out
}()

func isSeparator(r rune) bool {
	_, found := slices.BinarySearchFunc(separators, r, func(ends [2]rune, r rune) int {
		switch {
		case ends[1] < r:
			return -1
		case ends[0] > r:
			return 1
		}
		return 0
	})
	return found
}

// blanked returns the bytes with each byte of a separator sequence replaced by a space (CRD-TXT-11). Each
// offset stays the same, so Words gives the words of the rule `aavanam/text/v2` in the result. If the bytes have
// no separator sequence, the result is `data` and `same` is true: the two word rules give the same words.
func blanked(data []byte) (out []byte, same bool) {
	out, same = data, true
	for i := 0; i < len(data); {
		if data[i] < utf8.RuneSelf {
			i++
			continue
		}
		r, size := utf8.DecodeRune(data[i:]) // size 1 is a byte that is not in a valid encoding: a word byte
		if size > 1 && isSeparator(r) {
			if same {
				out, same = slices.Clone(data), false
			}
			for n := range size {
				out[i+n] = ' '
			}
		}
		i += size
	}
	return out, same
}

// WordsOf returns the words of the bytes under a word rule (CRD-TXT-10).
func WordsOf(rule string, data []byte) []Word {
	if rule == ops.TextV2 {
		data, _ = blanked(data)
	}
	return Words(data)
}

// entry has the tokens of the bytes of one digest under the two word rules. If `same` is true, the rules give
// the same words, and `v2` is nil (CRD-TXT-13, DEV-FTS-7).
type entry struct {
	v1, v2 []string
	same   bool
}

func entryOf(data []byte) entry {
	out := entry{v1: TokensOf(data)}
	var blank []byte
	if blank, out.same = blanked(data); !out.same {
		out.v2 = TokensOf(blank)
	}
	return out
}

// put gives the tokens to the index. A call for a digest that the index has under a rule has no effect for
// that rule.
func (e entry) put(index ops.TextIndex, digest string) {
	index.PutTextTokens(digest, e.v1)
	if words, ok := index.(ops.WordIndex); ok {
		words.PutWordTokens(digest, e.v2, e.same)
	}
}

// ruleOf returns the word rule of a request (CRD-TXT-10).
func ruleOf(request jsontext.Value) string {
	if v, ok := request.Get("word_rule"); ok {
		return v.Str
	}
	return ops.TextV1
}

func isRule(v jsontext.Value) bool {
	return v.Kind == jsontext.String && (v.Str == ops.TextV1 || v.Str == ops.TextV2)
}
