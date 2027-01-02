package text

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// The list of this package is the list of the document (CRD-TXT-12).
func TestSeparatorsAgreeWithTheSpec(t *testing.T) {
	document, err := os.ReadFile("../../../docs/contracts/20-content-reads-and-text-search.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(document), "**CRD-TXT-12.**")
	_, rest, _ = strings.Cut(rest, "```text\n")
	block, _, ok := strings.Cut(rest, "```")
	if !ok || block != separatorText {
		t.Fatal("separators.txt is not the list of CRD-TXT-12")
	}
	for i := 1; i < len(separators); i++ {
		if separators[i-1][1]+1 >= separators[i][0] {
			t.Errorf("the ranges %X and %X are not in order, or they touch", separators[i-1], separators[i])
		}
	}
}

// The list has the code points of the general categories that CRD-TXT-12 names.
func TestSeparatorsAgreeWithUnicode(t *testing.T) {
	if unicode.Version != "17.0.0" {
		t.Skipf("this Go version has the tables of Unicode %s", unicode.Version)
	}
	for r := rune(utf8.RuneSelf); r <= unicode.MaxRune; r++ {
		if want := unicode.In(r, unicode.P, unicode.S, unicode.Z, unicode.Cc, unicode.Cf); isSeparator(r) != want {
			t.Fatalf("U+%04X: in the list %t, by category %t", r, !want, want)
		}
	}
}

// The rule compares bytes, so a sequence that is not complete stays a part of a word (CRD-TXT-11 rule 1).
func TestWordsOfRuleTwo(t *testing.T) {
	folded := func(data string) []string {
		out := []string{}
		for _, w := range WordsOf(ops.TextV2, []byte(data)) {
			if got := strings.ToLower(data[w.Start:w.End]); utf8.ValidString(data) && got != w.Folded {
				t.Errorf("%q: the offsets give %q, and the word is %q", data, got, w.Folded)
			}
			out = append(out, w.Folded)
		}
		return out
	}
	for data, want := range map[string][]string{
		"\u201cBoat\u201d":               {"boat"},
		"\u201c \u2014":                  {},
		"a\u2014b\u00a0c":                {"a", "b", "c"},
		"a\xe2\x80 b\x94\x9d":            {"a\xe2\x80", "b\x94\x9d"},
		"\xe2\xe2\x80\x94a":              {"\xe2", "a"},
		"\xe2\x80\x94\x94a\xe2\x80":      {"\x94a\xe2\x80"},
		"caf\u00e9\u2019s":               {"caf\u00e9", "s"},
		"\u6f22\u5b57\u3002\u6f22\u5b57": {"\u6f22\u5b57", "\u6f22\u5b57"},
	} {
		if got := folded(data); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: the words %q, want %q", data, got, want)
		}
	}
}

// The index has one entry for the two rules only if the rules give the same words (CRD-TXT-13). blanked does not
// change its input.
func TestEntryOf(t *testing.T) {
	if e := entryOf([]byte("a caf\u00e9 b")); !e.same || e.v2 != nil || len(e.v1) != 3 {
		t.Errorf("no separator sequence: %+v", e)
	}
	data := []byte("a\u2014b")
	if e := entryOf(data); e.same || len(e.v1) != 1 || !reflect.DeepEqual(e.v2, []string{Token("a"), Token("b")}) {
		t.Errorf("a separator sequence: %+v", e)
	}
	if string(data) != "a\u2014b" {
		t.Errorf("the input is now %q", data)
	}
}
