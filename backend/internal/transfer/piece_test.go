package transfer

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"testing/iotest"
)

// The bytes of an entry are in a buffer of the size of the entry. A size that is larger than the input does not make a
// large buffer (BUN-RAW-2, BUN-RAW-4).
func TestReadPiece(t *testing.T) {
	input := bytes.Repeat([]byte("0123456"), 50_000) // 350,000 bytes
	for _, size := range []int64{0, 1, 1 << 16, 1<<16 + 1, 1 << 17, 300_000, int64(len(input))} {
		r := bytes.NewReader(input)
		piece, err := readPiece(r, size)
		if err != nil || !bytes.Equal(piece, input[:size]) || int64(cap(piece)) != size || r.Len() != len(input)-int(size) {
			t.Errorf("size %d: %d bytes, capacity %d, %d bytes not read, %v", size, len(piece), cap(piece), r.Len(), err)
		}
	}
	for _, size := range []int64{int64(len(input)) + 1, 1<<63 - 1} {
		piece, err := readPiece(bytes.NewReader(input), size)
		if err != io.EOF || cap(piece) > 1<<20 {
			t.Errorf("size %d of a short input: capacity %d, %v", size, cap(piece), err)
		}
	}
	if _, err := readPiece(bytes.NewReader(nil), 1); err != io.EOF {
		t.Errorf("an empty input: %v", err)
	}
	failure := errors.New("failure")
	if _, err := readPiece(io.MultiReader(bytes.NewReader(input), iotest.ErrReader(failure)), 1<<20); err != failure {
		t.Errorf("an input that fails: %v", err)
	}
}
