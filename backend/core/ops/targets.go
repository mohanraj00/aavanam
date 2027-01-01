package ops

import "slices"

// ReadBytes is the largest sum of declared payload sizes of one read of a group of payloads.
const ReadBytes = 8 << 20

// targetPart is the largest number of objects whose references one read gives.
const targetPart = 1000

// TargetsUnder returns a function that gives the `refs` of each object that the starts reach. A storage with
// TargetReader gives them for one level of the references at a time, in parts of a fixed size, so the number of
// reads does not grow with the number of the objects of a part. Another storage gives them for one object at a
// time.
func (c *Call) TargetsUnder(starts []string) func(string) []string {
	batch, ok := c.S.(TargetReader)
	if !ok {
		return c.S.Targets
	}
	found := map[string][]string{}
	seen := make(map[string]struct{}, len(starts))
	var level []string
	take := func(refs []string) {
		for _, ref := range refs {
			if _, done := seen[ref]; !done {
				seen[ref] = struct{}{}
				level = append(level, ref)
			}
		}
	}
	take(starts)
	for len(level) > 0 {
		todo := level
		level = nil
		for part := range slices.Chunk(todo, targetPart) {
			if err := c.Ctx.Err(); err != nil {
				Raise(err)
			}
			for ref, targets := range batch.TargetsOf(part) {
				found[ref] = targets
				take(targets)
			}
		}
	}
	return func(ref string) []string { return found[ref] }
}
