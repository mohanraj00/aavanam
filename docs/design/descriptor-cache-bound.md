# Descriptor-cache and read-many work bounds

Refs #349 and the storage-read group of #309. This change uses the descriptor check of #341 (CTX-CHK-1) and the result bound of CRD-MANY-4. It changes no result clause.

## Bound and expected work

The cache has two bounds: the number of retained descriptors and the sum of their canonical descriptor byte lengths. A load that does not fit leaves the existing entries in the cache. It can still supply a checked descriptor to the call that needs it. The size is charged one time for each retained reference, also if two calls load that descriptor at the same time. A removal or a cache flush removes its charge.

The canonical size is a defined cache weight. The actual process memory also includes the parsed values, the storage driver and the active calls. The test of the cache weight does not give a peak memory guarantee for the process.

The `read_many` operation checks parts of up to 16 entries. Only the descriptors of new references of the part need a storage read. Each accepted entry counts toward the descriptor and payload limits, also if its reference occurs more than one time. A part that brings the sum above the limit stops the operation before the next part loads. A missing payload or an invalid descriptor has a refused item and does not count as an accepted descriptor. The complete result is still checked against the network limit before the payload load.

## Fixture

Before an implementation run, the test plants 24 different artifact descriptors. Each canonical descriptor has 1048577 bytes and names the same small payload. The context contains all 24 references. The test opens a new store with a cache byte limit of 2097152.

The expected results follow from CRD-MANY-4 and the dimensions:

- The first 16 descriptors have a sum of 16777232 bytes. This is above 16777216.
- The result is `failed`, with `incomplete_result`, and has no items.
- The first part reads 16 descriptors. The remaining eight are not loaded. The old implementation path reads all 24 before it calculates the bound.
- The retained cache weight is 1048577 bytes. Two of these descriptors have 2097154 bytes and cannot both fit.
- A request for descriptors only makes no payload-byte read. A repeated descriptor counts again in the result bound under the existing vectors and test cases.

The tests also give a small cache to complete `search_text` and `list_items` results. The expected count is 24 successful items each. The retained cache weight stays within the declared limit. Concurrent loads of one descriptor charge its canonical size one time. When the store forgets that descriptor, its charge leaves the cache.

These are expected outcomes, not measured results.

## Measurement

After the #348 baseline is recorded and the host slot is available, run the same fixture on the merged #341 base and the corrected source. Record the exact implementation SHA, fixture digest and independent canonical sizes. For each version, open the context with a fresh cache before each call. Count descriptor bytes and descriptor storage reads, including later single reads. Record payload-byte reads, cache weight, allocated bytes, peak memory, operation duration, deadline/refusal count and the number of attempts. Report any later repeat with a warm cache separately.

Use the same complete or refused result checks for both versions. Retain the result of a fault test if a descriptor fails its reference check, or a payload is absent or deferred. No subsequent reference may supply a value in place of the refused entry. Include a positive request at the result bound and the current conformance vectors. The existing batching test checks that a larger valid request uses the list reads of its parts, with no repeated single descriptor reads.

The storage-read group of #309 can use these measurements. The result will give evidence for this declared shape and machine only.
