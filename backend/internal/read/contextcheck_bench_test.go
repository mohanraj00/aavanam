package read

import (
	"context"
	"testing"
)

// The check of a read context with 3001 members, on a new store and with the descriptors in memory (CTX-CHK-3). A
// benchmark is not a claim for a different machine or storage.
func BenchmarkContextCheck(b *testing.B) {
	c := newChecked(b, 1000)
	b.Run("cold", func(b *testing.B) {
		for b.Loop() {
			b.StopTimer()
			c.open()
			b.StartTimer()
			c.listing(context.Background())
		}
	})
	b.Run("copies in memory", func(b *testing.B) {
		for b.Loop() {
			c.store.DropCheck(c.id)
			c.listing(context.Background())
		}
	})
	b.Run("repeat", func(b *testing.B) {
		for b.Loop() {
			c.listing(context.Background())
		}
	})
}
