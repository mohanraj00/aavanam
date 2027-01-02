package read

import (
	"github.com/mohanraj00/aavanam/backend/core/envelope"
	"github.com/mohanraj00/aavanam/backend/core/ops"
)

// CompareShared compares the locks of a request with a limit for the references that they share. It returns the items
// and the largest numbers of references that the call kept between two locks: in the two maps of lists, and in all maps.
func CompareShared(c *ops.Call, limit int) (items []envelope.Item, lists, all int) {
	s := newShared(c, c.Context(), limit)
	for _, lock := range ops.Strings(field(c.Request, "locks")) {
		items = append(items, lockItem(lock, s.compareNext(lock, staleMaxRefs)))
		size := 0
		for _, memo := range []map[string][]string{s.kept, s.same} {
			for _, out := range memo {
				size += 1 + len(out)
			}
		}
		lists, all = max(lists, size), max(all, size+len(s.clear)+len(s.unreached))
	}
	return items, lists, all
}
