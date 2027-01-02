# Inventory of unmeasured work

Refs #309 and #348. The first source examination used commit `723440ffe3a54bcaf3fb35aee47a6845391ebc68`, an ancestor of the 1.4.0 release. On 2026-12-30, each path below was examined again at commit `b6e5f887271ad4f607fef5563055e8417b177c74` of `main`. The current release pin is `v1.4.0` (commit `676be5215d2e276a999b90ba9b4a9f160dec2107`). This examination gives the paths to measure. It gives no measured performance result.

Between the two examinations, three changes merged that touch these paths: the check of the stored descriptors and `read_many` (#331, #337), the expected heads of other collections (#336), and the bound of the descriptor cache (#349). `v1.4.0` does not have the change of #349. The cases below that changed say so. The other paths have the same work as before. Examine the source again before each measure or change on a later commit.

## Retrieval and filters

| Case from #309 | Path and present work | Fixture and measure |
|---|---|---|
| Overlays of a subject from the full store | `backend/internal/filter/filter.go`, `OverlaysOf`, invokes `Call.SourcesOf("overlay", subjects)` before `ReadContext.HasEach`. The storage gives references of overlays from each context, and the filter reads the descriptors of the remaining references only. PostgreSQL `SourcesOf` joins `edges` and `objects` with no context predicate. | Keep one context and its three overlays fixed. Add 0, 100, 1,000 and 10,000 overlays for its subjects outside the context. Compare the exact filtered result and the source-reference count, transferred descriptor bytes, queries, allocations and p95. Include a conflicting overlay in the context that must still give the typed refusal. |
| Full context member list for a hashed-terms search | `backend/internal/read/retrieval.go`, `search.terms`, calls `Call.Closure` and `Preload`, then `ReadContext.Members`. The latter has a memo, but the first read gets the full list, also with no filter. From 1.4.0, `ReadContext.Check` (CTX-CHK-4) also examines the stored descriptor of each member before the first listing or search in a context. The store keeps that outcome for the later calls of the context. | Hold an index and its text fixed. Increase an unrelated root or layer from 100 to 100,000 members without changing the selected text. Check the ordered scores, window and reasons against an independent computation. Measure member rows, descriptor and byte counts, CPU, p95 and retained memory, first and later calls. Give the time of the first check separately. |
| One copy of the base closure for each index | `backend/pg/store.go`, `tx.PutContext`, and `reference/device/device.go`, `tx.PutContext`, store each new root closure. A retrieval index reaches its base snapshot, so the stored index closure repeats base members. The PostgreSQL and SQLite `Members` and `MembersOf` queries join each closure and remove duplicates. | Use one base with 10,000 units, a layer with three units and 0, 1, 4 and 16 index roots on that base. Verify that the context contains each expected object one time, each explicit index and no replaced member. Measure inserted closure rows, storage bytes, database statements, query rows, open and member-check p95. Include a device store with no cached closure rows. |
| Member check makes the set of replaced objects | `backend/core/ops/call.go`, `ReadContext.Has` and `HasEach`, call `Excluded` for a layered context. `Excluded` uses the memo and `Call.unreached` when the memo is absent. The walk already starts from the replaced members, but a check of an explicit index also takes this path. | Keep an explicit index root, then increase the replacement closure from 1 to 10,000 references. Check a root, a retained shared target and a replaced item. Count traversed edges, storage reads, cache entries and p95 for the first member check and subsequent checks. A check of a replaced item must still fail with `unknown_ref` (LYR-ISO-2). |
| Stale index reads the roots | `backend/internal/read/retrieval.go`, `Stale`, copies and sorts `rc.Roots` and compares the collection of each snapshot root. The work can increase with the number of roots even if only one collection matters. | One index and 1, 10, 100 and 1,000 roots of different collections. Use a current index and one stale index. Verify the stale reason and exact root reference. Measure the descriptor lookups, comparisons, allocations and p95. |
| Hashed-terms sets and matches | `Buckets` keeps distinct folded terms and their bucket set. `unitBuckets` keeps the union of bucket sets of the walked objects. `search.terms` keeps the matching scores and absent units. The existing `search.top` bounds the kept candidates for a requested page, so that part of the original case now has a bound. | Vary 100, 1,000 and 10,000 text items, the distinct terms per text, and the fraction of items with score above zero. Compare windows with limits 1 and 100, a large offset and no limit. Generate the expected scores and order separately from the implementation. Include an absent text in a closure. Count term sets, union entries, kept scores, allocated bytes and time. |
| Repeated comparison forms of a filter | `backend/internal/filter/filter.go`, `Prepare`, already makes each request equality and membership canonical form one time. `Prepared.Applied` still parses range bounds for the type checks and again for the matches. `RangeMatches` parses the request values for each candidate. The remaining work of this case is the range path. | Hold one filter fixed, with date and decimal clauses, and vary 100 to 100,000 candidate units. Include nulls, wrong types, lower and upper no-bound values and conflicts. Verify every match, failure reason and page. Measure typed comparisons, `big.Rat` allocations, CPU and p95. |

### Results of 2027-01-01, filters

The measures ran in one process with no other load, on a container with 4 CPUs, with PostgreSQL 17.12 on the same container. The fixtures are synthetic. The times compare the two versions of the code. They give no general threshold.

**Overlays of a subject from the full store: fixed for PostgreSQL.** Only a `semantic_search` with a filter reads the overlays of a list of subjects. `list_items` reads the members of the context, and its time did not increase. The context has 10 units and 3 overlays. The other overlays have the same 10 subjects and are not in the context. Each value is from 40 calls after a first call.

| Overlays outside the context | Before: p50, p95, allocated bytes | After: p50, p95, allocated bytes |
|---|---|---|
| 0 | 1.0 ms, 2.1 ms, 71 KiB | 1.2 ms, 2.1 ms, 69 KiB |
| 100 | 2.6 ms, 3.5 ms, 182 KiB | 1.6 ms, 2.8 ms, 69 KiB |
| 1,000 | 11.4 ms, 12.8 ms, 1.2 MiB | 5.6 ms, 6.6 ms, 69 KiB |
| 10,000 | 91.5 ms, 110.0 ms, 11.2 MiB | 34.7 ms, 48.6 ms, 69 KiB |

- The storage now selects the overlays of the context in one statement (`ops.KindSourceReader`), so the call gets no reference from outside the context. The statement still examines each edge to a subject, so the time still increases.
- The storage in memory keeps the earlier path: 10,000 overlays give 8.6 ms. The section "Device store" has the results of the device store.

**Repeated comparison forms of a filter: fixed.** A range clause made the forms of its request values again for each candidate, and the forms of the bounds of the candidate two times. The request values now have one preparation, and a filter makes each bound one time. `query_data` uses the same preparation. The table gives the time of the filter step for 10,000 units.

| Clauses | Before: time, allocations | After: time, allocations |
|---|---|---|
| no range | 7 ms, 50,000 | 8 ms, 50,000 |
| 1 decimal; 8 decimal | 73 ms, 610,000; 471 ms, 4,180,000 | 45 ms, 310,000; 212 ms, 1,780,000 |
| 1 date; 8 date | 53 ms, 230,000; 271 ms, 1,070,000 | 30 ms, 150,000; 102 ms, 430,000 |

### Results of 2027-01-01, retrieval

The conditions are the same as for the filters. Each p50 and p95 is from the calls after a first call in the same context.

**Hashed-terms sets and matches: fixed.** Each search made the bucket set of each text again. Now the store keeps a list of the items of each bucket for the context, in the limit of `ReadContext.Memo`. Each text has words from a vocabulary of 20,000, and one text in ten matches. The request has `limit` 10. Each value is from 10 calls.

| Texts; words for each text | In memory, before: p50, allocated bytes | In memory, after | PostgreSQL, before: p50, allocated bytes | PostgreSQL, after |
|---|---|---|---|---|
| 100; 50 | 2.5 ms, 1.2 MiB | 0.03 ms, 13 KiB | 10.1 ms, 1.6 MiB | 1.0 ms, 23 KiB |
| 1,000; 50 | 34.6 ms, 12.1 MiB | 0.09 ms, 49 KiB | 51.9 ms, 16.8 MiB | 1.9 ms, 143 KiB |
| 10,000; 50 | 348 ms, 121 MiB | 1.0 ms, 372 KiB | 507 ms, 169 MiB | 7.9 ms, 1.3 MiB |
| 1,000; 500 | 306 ms, 131 MiB | 0.09 ms, 57 KiB | 317 ms, 139 MiB | 1.6 ms, 176 KiB |

- The first search in a context reads the same texts as before, and then makes the list: 496 ms in memory and 720 ms on PostgreSQL for 10,000 texts of 50 words.
- The store does not keep the list if a text is absent, or if the list is larger than the limit of 8 MiB. Each search then has the work of a first search. The search decides this before it makes the list, and then reads the scores from the bucket sets.

With units that share one text, in memory, and a query of one term, each value is the time of the first search and the p50 of 11 later searches:

| Units; words of the shared text | Before | After |
|---|---|---|
| 1,000; 50 | 4.4 ms, 3.4 ms | 5.9 ms, 1.0 ms |
| 5,000; 300 | 20 ms, 15 ms | 52 ms, 3.9 ms |
| 5,000; 8,000 (the list is larger than the limit) | 26 ms, 22 ms | 27 ms, 24 ms |

**Full member list: no change.** Only the first call in a context has this work. With 100 texts and 100, 10,000 and 50,000 unrelated members, the first search takes 6, 39 and 220 ms in memory, and 14, 119 and 609 ms on PostgreSQL. This time includes the check of each member (CTX-CHK-4), which the specification requires. The p50 of a later search did not increase with the number of members.

**One copy of the base closure for each index: no change.** On PostgreSQL, a base of 10,000 units with 0, 1, 4 and 16 indexes gives 10,007, 20,010, 50,019 and 170,055 rows, and 2.0, 3.8, 9.5 and 32.1 MiB. The first open takes 90, 160, 431 and 1,256 ms. A later open with the same roots takes 2 ms. The member list takes 8, 14, 25 and 47 ms, one time for each context. One member check takes less than 0.1 ms in each cell. The cost is thus 1.9 MiB and about 70 ms, one time for each index of a base of this size. The section "Device store" has the results of the device store.

**Set of replaced objects: no change.** With 1 to 10,000 replaced units, a check of an index root after the first check takes less than 0.001 ms in memory and less than 0.1 ms on PostgreSQL. The check of the context makes the set before the first search, so this measure does not give the time of the first walk.

**Stale index: no change.** With 1, 10, 100 and 1,000 roots of different collections, the check takes less than 0.35 ms.

Use one PR for each related part. The first measure for each case uses the same released store code with the existing checks enabled. Do not reuse a context or descriptor cache across cells that declare a first read.

## Storage reads

| Case from #309 | Path and present work | Fixture and measure |
|---|---|---|
| Full list of removed references for a small read | `backend/core/ops/call.go`, `Call.Removed`, reads `RemovedRefs` once for a writer call. `Call.Closure` then subtracts each removed reference. A device store has no removal records. | Keep one root and its closure fixed. Add 0, 100, 1,000 and 10,000 unrelated removed objects on a writer. Verify that the output for the root stays the same. Then remove a member and verify the specified removal result. Count rows and bytes read, set allocations and cold p95 on memory and PostgreSQL. |
| Descriptor cache limit and the reads after it | #349 closed the original case on `main`: the cache now has a limit of 64 MiB of canonical descriptor bytes (`DefaultDescriptorCacheBytes`) in addition to the limit of 65,536 descriptors, and `Call.Preload` reads parts of 64 references. When the cache is full, `Preload` stops and the cache keeps its present entries. A later `Descriptor` call then reads each descriptor that the cache does not have in its own storage read. | Use contexts whose descriptors are below, near and above the byte limit, with valid extension values of different sizes. Compare cold and warm reads and a removed or changed descriptor. Count the storage reads after the cache is full. Measure raw and parsed bytes, peak memory, allocation and page latency. |
| One read for each target, text and deferred record | `backend/internal/read/retrieval.go`, `unitBuckets`, invokes `Targets`, `Descriptor` and `Blob` for individual references. `Call.Blob` also calls `HasDeferred`. The caller preloads descriptors up to the cache limit, and storage has batch methods for descriptor texts and payloads. | Use text closures with 1, 10 and 100 targets per unit, with and without shared targets. Compare complete payloads and deferred absent bytes. Verify each score and missing result. Count target, payload and deferred lookups and transferred bytes on PostgreSQL and a device, then compare a first read and a later read. |

### Results of 2027-01-01, storage reads

The conditions are the same as for the filters. The section "Device store" has the results of the device store.

**Full list of removed references: fixed for small reads.** `open_context` and each result with the reason `unknown_ref` or `not_in_context` read the full list of removed references. Now they ask the storage only for the references of the result, or if there is a removed object (`ops.RemovedReader`). The context has 10 units and no removed object. Each value is the p50 of 40 calls and the allocated bytes of one call.

| Unrelated removals | In memory, `open_context`: before; after | PostgreSQL, `open_context`: before; after | PostgreSQL, `read` of an unknown reference: before; after |
|---|---|---|---|
| 0 | 0.007 ms, 4 KiB; 0.007 ms, 4 KiB | 0.7 ms, 5 KiB; 0.7 ms, 6 KiB | 0.3 ms, 4 KiB; 0.3 ms, 5 KiB |
| 1,000 | 0.6 ms, 305 KiB; 0.05 ms, 7 KiB | 1.8 ms, 376 KiB; 1.1 ms, 15 KiB | 1.0 ms, 368 KiB; 0.4 ms, 5 KiB |
| 10,000 | 8.0 ms, 2.4 MiB; 0.3 ms, 7 KiB | 7.7 ms, 3.7 MiB; 0.9 ms, 15 KiB | 6.3 ms, 3.7 MiB; 0.4 ms, 5 KiB |

`Call.Closure` still reads the full list. Exports, locks, publications and the first search of a context use it, and each of them also reads a full closure.

**Descriptor cache limit and the reads after it: fixed for PostgreSQL.** When the cache had no room, each descriptor that it did not have was a separate read. Now an operation that needs each descriptor of a list reads them in parts of 64 (`Call.EachDescriptor`), and it uses the values also if the cache does not keep them. The context has 5,002 descriptors with 8.5 MiB of canonical bytes. The limits are smaller than the default limit of 64 MiB, so that a small context is larger than the cache. The first search includes `open_context` and the check of the context, and it is one run.

| Limit of the cache | `list_items`, p50 of 10 calls: before; after | First `search_text`: before; after |
|---|---|---|
| 64 MiB | 8.1 ms; 9.7 ms | 14 ms; 16 ms |
| 8 MiB | 32 ms; 21 ms | 65 ms; 30 ms |
| 2 MiB | 322 ms; 88 ms | 641 ms; 176 ms |

- With the limit of 64 MiB, each descriptor is in the cache. Repeated runs of one version gave 7 to 10 ms, so these small differences are not a result.
- The storage in memory has no read in parts, so its time does not change. The filter still reads the descriptors that the cache does not have one at a time.

**One read for each target, text and deferred record: fixed before this measure.** `unitBuckets` already reads the references, the texts and the deferred records in lists, and `TestHashedTermsReadsInLists` checks that the number of reads does not increase with the units. The first search of a context with 100 units and 1, 10 and 100 texts for each unit takes 11, 21 and 170 ms on PostgreSQL. With texts that all units share, it takes 7, 9 and 26 ms. From the second search, the store can use the list of the buckets.

## Stop checks

| Case from #309 | Path and present work | Fixture and measure |
|---|---|---|
| Parse, summary and JSON encoding after a deadline | `backend/api/api.go`, `ServeHTTP`, reads the request body, then makes the operation deadline. `backend/core/ops/store.go`, `once`, parses the request. `backend/core/envelope/envelope.go`, `Summary` and `JSON`, build the result and serialize the canonical form with no context argument. The handler can time out while the worker still has its read place. The result byte budget and existing inner-loop stop checks stay in use. | Use bounded synthetic requests and many result items, from 1 KiB to the declared request/result limits. Interrupt before parse completion, during summary and during encoding. Record the response, actual worker-end time, occupied read places, CPU and allocations. A timeout or incomplete read must keep its typed outcome, with no value from the stopped operation (NET-LIM-2, NET-LIM-3). |
| Memory store lock after the call ends | `backend/core/memstore/memstore.go`, `Store.Session`, discards its context. `session.read` and `session.Update` use an RWMutex. A call that waits for a lock does not check the context at the lock. #348 has a separate change for the time of an update; it does not change this wait. | Deliberately hold one update, issue a read with a short deadline, and release the lock at a fixed later point. Count the deadline outcome, wait, time to worker completion and concurrent places held. Run a positive read with the same timeout after immediate release. Verify the state and the result after the wait. |

### Results of 2027-01-01

**Memory store lock after the call ends: fixed.** The examination found a fault. A write on the storage in memory that waited for the lock until its deadline passed still changed the store. PostgreSQL stops such a write. A call now checks its context after the wait for the lock, and an update checks it again before the commit. The stopped write changes nothing, and the next write is complete. The tests in `backend/core/memstore/deadline_test.go` hold the lock for a fixed time and check the outcome and the state. They failed before the fix.

**Parse, summary and JSON encoding after a deadline: measured. The results below give the changes.** The table gives the median of 7 runs of each step alone, in one process with no other load, on a container with 4 CPUs. The bodies are synthetic and have 16 MiB, which was then the default limit of a read request (`DefaultMaxBodyBytes`).

| Step | Input | Time |
|---|---|---|
| Parse | one string; many references; many escapes | 75 ms; 92 ms; 192 ms |
| Parse | empty arrays; distinct keys; small objects | 773 ms; 1.07 s; 1.16 s |
| Parse | arrays at the largest depth; numbers | 1.88 s; 2.37 s |
| `Summary` | 1,000; 100,000; 1,000,000 items | 17 µs; 4.5 ms; 59 ms |
| `JSON` | 1,000 items; 13 MiB; 135 MiB | 3 ms; 234 ms; 2.57 s |

- The body limit bounds the parse. In these inputs, a worker can keep its read place for 2.4 seconds more than the deadline because of the parse.
- `--max-result-bytes` has no default limit. The encoding has a bound only if the operator sets this limit.
- The parse of the body with the largest depth allocated 4.5 GiB in total, and of the empty arrays 2.4 GiB. These values are the sum of the allocations, not the peak of the memory. A limit of the depth needs a change of the specification.

**Occupied read places and many requests at the same time: fixed for the parse.** A call now stops its parse at the deadline. The handler has a deadline of 200 ms and 4 read places. The requests start at the same time, and each has a body of 16 MiB. The table gives the time from the start until the last worker ended.

| Body | 1 request | 4 requests | 8 requests |
|---|---|---|---|
| One string | 122 ms | 141 ms | 236 ms |
| Small objects | 527 ms | 847 ms | 1,148 ms |

The times have the read of the bodies and the check of their form. A small `read` in this time gets a place or the reason `deadline_exceeded`. After the last worker ended, no place is in use.

**Peak of the memory of a large request: fixed by a smaller default limit.** The memory of the parsed request increases with the size of the body. The default limit of a body of the read listener is now 1 MiB (`DefaultMaxBodyBytes`), and it was 16 MiB. An operator can set a larger limit.

**Encoding of a large result: no change.** A server must not declare a limit for the size of a result unless its operator sets it (NET-LIM-3). The operator has `--max-result-bytes` for this.

## Writes

| Case from #309 | Path and present work | Fixture and measure |
|---|---|---|
| Repeated reads of stored vector bytes | `backend/internal/write/batch.go`, `Batch.Check`, makes separate calls to `Env.Payloads`, `Env.Content` and `Env.Vectors`. The environment looks into the batch first, then the store. `backend/core/check/vectors.go`, `Env.Vectors`, calls `Data` again to check the stored vector form. | Supply a stored vectors payload in 1, 8, 32 and 64 MiB sizes and a matching index descriptor. Count accesses and bytes, digest/form checks, allocations, and put/import latency. Include a wrong vector key, different size and missing payload. Each must retain the reason of its first failing check. |
| Payload bytes kept before the descriptor checks | `backend/internal/write/put.go` decodes each base64 payload into `Batch.Data` before `Batch.Check`. `backend/internal/transfer/bundle.go`, `Import`, also makes the map for base64 payloads. The raw import path calls `rawParts`, which returns a map of the bytes. | Vary total payload bytes and number of descriptors independently, for valid content and for a descriptor that fails before the payload checks. Record peak heap, resident bytes, allocations, direct request and response bytes, duration and final store fingerprint. The refused batch must leave no new descriptors or payloads. Keep the signed and raw import behavior. |

### Results of 2027-01-01, writes

**Repeated reads of stored vector bytes: fixed.** The checks of a `put` of an index read stored vectors two times from the storage. Now the checks of a batch keep the stored bytes that they read, up to 64 MiB, the limit of one vectors payload. Each value is from 6 calls of `put` with one index descriptor. The store has the vectors before the first call.

| Stored vectors | PostgreSQL, before: p50, allocated bytes | PostgreSQL, after: p50, allocated bytes |
|---|---|---|
| 1 MiB | 7.2 ms, 2.4 MiB | 4.0 ms, 1.4 MiB |
| 8 MiB | 42 ms, 21 MiB | 31 ms, 16 MiB |
| 32 MiB | 191 ms, 128 MiB | 120 ms, 64 MiB |
| 64 MiB | 364 ms, 256 MiB | 227 ms, 128 MiB |

The storage in memory gives its bytes with no copy, so its time does not change: 56 ms for 64 MiB. This time is the digest and the form check.

**Payload bytes kept before the descriptor checks: no change.** One `put` on the storage in memory has one payload as base64 text and one descriptor. The refused descriptor has an unknown field.

| Payload; request | Refused: time, peak of the heap above the request | Good: time, peak of the heap above the request |
|---|---|---|
| 1 MiB; 1 MiB | 11 ms, 2 MiB | 8 ms, 2 MiB |
| 16 MiB; 21 MiB | 139 ms, 37 MiB | 145 ms, 53 MiB |
| 64 MiB; 85 MiB | 615 ms, 149 MiB | 620 ms, 213 MiB |

- The limit of the request body bounds these values. A refused `put` needs less memory than a good one.
- The implementation checks the form of the payloads before the descriptors. A later decode thus needs one more examination of the same text, and it helps only refused requests.

**Raw bundle import: fixed.** The buffer of each entry grew in steps of two, also when it was larger than the `size` of the entry, and the import kept this larger buffer. Now the last buffer has the size of the entry. It still grows only with the bytes that the input has. Each import reads from a file into a new device store, and has one descriptor for each payload.

| Payloads | Before: peak of the heap | After: peak of the heap |
|---|---|---|
| 1 of 16 MiB | 56 MiB | 28 MiB |
| 1 of 64 MiB | 224 MiB | 112 MiB |
| 1 of 65 MiB | 224 MiB | 161 MiB |
| 64 of 1 MiB | 163 MiB | 73 MiB |
| 1,024 of 64 KiB | 179 MiB | 81 MiB |

- An import with a refused descriptor has the same peak. The import keeps the payloads in memory until the checks of the descriptors, so the memory increases with the size of the raw bundle. BUN-RAW-4 puts the checks of the payloads first.
- The time did not increase: 781 ms before and 518 ms after for 64 MiB.

## Device store

The device store is the SQLite storage of `reference/device`. These results are of 2027-01-01, in one process, with the fixtures of the other storages. An import writes the content. A value with no other text is the p50 of the calls after a first call.

**Overlays of a subject from the full store: fixed.** The device store now has `ops.KindSourceReader`. A `semantic_search` with a filter on 10 units takes these times:

| Overlays outside the context | Before | After |
|---|---|---|
| 0 | 0.4 ms, 40 KiB | 0.7 ms, 37 KiB |
| 1,000 | 4.5 ms, 1.4 MiB | 1.5 ms, 37 KiB |
| 10,000 | 50 ms, 13.6 MiB | 5.2 ms, 37 KiB |

**One copy of the base closure for each index: first open fixed, no change of the form.** The walk of a closure made one query for each object, and one statement for each row. Now one query reads the references of a part of a level, and one statement adds 4,096 rows. The base has 10,000 units. Each first open is one run.

| Indexes | Rows; growth of the file | First open, before | First open, after |
|---|---|---|---|
| 0 | 10,002; 0.8 MiB | 195 ms | 69 ms |
| 1 | 20,005; 1.5 MiB | 402 ms | 131 ms |
| 4 | 50,014; 3.8 MiB | 967 ms | 374 ms |
| 16 | 170,050; 12.9 MiB | 3.35 s | 1.55 s |

A later open takes less than 0.6 ms, and a member check less than 0.15 ms. The member list takes 9 to 110 ms, one time for each context.

**One read for each target: fixed.** The device store now has `ops.TargetReader`. The first search of a context with 100 units and 1, 10 and 100 texts for each unit took 13, 61 and 634 ms. Now it takes 10, 49 and 356 ms. This time includes the check of the context. A later search takes less than 1 ms.

**Descriptor cache limit: no change of the device store.** With 5,002 descriptors of 8.5 MiB and a limit of 64, 8 and 2 MiB, `list_items` takes 6, 14 and 105 ms, and the first `search_text` takes 227, 155 and 269 ms. These calls already use the reads in parts.

**Removed references: no work.** A device store has no removal records (REL-RMV-1), so its list is always empty.

## Record for each group

Before a run, keep the seed, fixture digest and independent expected keys, values and outcomes with the exact implementation SHA, storage versions, machine, limits and the requested operation shape. Reuse the format and the rate measurement of #348 where they apply. The evidence gives the attempt count, deadline, refused, cancelled and incorrect counts, duration, p50/p95/p99, bytes, allocation or retained memory, lock wait when measured and storage round trips. A first measurement with a small sample does not give a general timing threshold.

Each case is open until it has a measure and a fix, or a measured reason that no change is necessary. The correction of the memory store deadline is a fix of a fault, not an optimization. The changes of the filters, of the hashed-terms search, of the storage reads, of the vectors checks, of the raw import and of the device store are the first optimizations from this inventory. #349 and the publication change of #348 started from their own issues. The #348 baseline and a comparison on the current release precede a performance change. Keep the fixture run and the integrated run as distinct records.
