# Operation diagnostics

Refs #347. A store can give a diagnostic event for each call, and the network handler can give one for each request. The interface is optional and off by default. It is not a part of the specification, because it changes no result. The Go package is `backend/diagnostics`. The backend and the device store use the same dispatch, so they give the same events.

The Python reference, the user store and the browser reader have no diagnostic interface.

## Use

```go
observer := diagnostics.New(diagnostics.JSONLines(file), 0)
store.Observer = observer // before the first call
defer observer.Close(ctx)
```

- `ops.Store.Observer` is the observer of one store. A device store and its local output store each have this field. Nil is no diagnostics.
- A handler of `backend/api` uses the observer of its store.
- `aavanam-server --diagnostics` writes the events to the standard error output as JSON lines. When the service stops, it writes one more line with the counts.
- `diagnostics.JSONLines` is the example adapter. An application can give its own `diagnostics.Sink`, a function that gets one event at a time.
- `Observer.Snapshot` gives the counts at each time. With a nil sink, the observer only counts.

## Event

The schema is `aavanam-diagnostics/v1`. Each field is a name of a closed set, a bucket or a time. `null` is a value that the attempt did not measure. It is never the same as zero.

| Field | Value |
|---|---|
| `schema` | `aavanam-diagnostics/v1` |
| `layer` | `operation`: one call of the store, until its work ends. `request`: one network request for an operation, until its response ends |
| `operation` | A name of an operation table (document 03 and the profiles). Each other name becomes `other` |
| `stage` | `open`, `list`, `read`, `read_many`, `search`, `export`, `import`, `publication`, `write` or `other` |
| `result` | `ok`, `partial`, `refused`, `timed_out`, `cancelled` or `failed` |
| `code` | The first reason code, or `null` |
| `elapsed_us` | The time of the attempt from the monotonic clock, in microseconds |
| `queue_wait_us` | The wait for a place of the read listener. Only the layer `request` has it |
| `lock_wait_us` | The wait for the locks of the storage. Only the layer `operation` has it |
| `dependency_us` | The time in the database and in a validator. Only the layer `operation` has it |
| `request_bytes`, `result_bytes` | The bucket of the size of the JSON text: `0`, `le_1024`, `le_16384`, `le_262144`, `le_4194304`, `le_67108864` or `gt_67108864`. Only the layer `request` has `result_bytes` |
| `items`, `items_not_ok` | The bucket of the number of items, and of the items with a different status than `ok`: `0`, `le_1`, `le_10`, `le_100`, `le_1000`, `le_10000` or `gt_10000` |

A bucket `le_N` has the values that are larger than the limit of the bucket before it, and not larger than N.

An event has no time of day, no identity of a call and no identity of a caller. Two events of one request have no field that connects them.

### Results

| `result` | When |
|---|---|
| `ok`, `partial` | The envelope has this status |
| `refused` | The envelope has a different status and its own reason, for example `unknown_ref`, `descriptor_mismatch` or `incomplete_result`. A response with HTTP 200 can have this result |
| `timed_out` | The deadline stopped the attempt: `deadline_exceeded` |
| `cancelled` | The caller stopped the attempt. The code is `cancelled`. The envelope of such a call has `storage_error`, because no reason code of the specification tells a cancel. In the layer `request`, this is also a client that did not take the response |
| `failed` | A storage fault or a defect: `storage_error` |

The codes are the reason codes of the specification, and these codes of the diagnostics: `cancelled`, `not_in_binding` (NET-SCP-3), `request_too_large` (NET-LIM-1), `request_incomplete` (the client did not send the body that it declared) and `other`.

### Times

| Storage | Lock wait | Dependency time |
|---|---|---|
| In memory | The wait for the lock of the store | `null`. Only `publish` with a validator has a value |
| PostgreSQL | The statements that take a collection, digest, producer or removal lock, with their round trip | Each other statement, the start and the end of a transaction, and the wait for a connection |
| Device store | The start of a transaction, which waits for the write lock of the file | Each other statement. A wait of a read for a lock is in this time |

A call that waits for the check of a read context by a different call (CTX-CHK-5) has this wait in its lock wait. The two times do not overlap, and their sum is not larger than `elapsed_us`. A storage of a different module has `null` for a time that it does not report. It can report with `diagnostics.WorkOf`.

## Counts

The observer counts each started attempt and each completed attempt by layer, operation and result. `unfinished` is the difference. Thus an operation that continues after the deadline of its request is visible: its request is `timed_out`, and the operation is unfinished until its work ends. Then the operation has its own result. A request that reaches its deadline in the wait for a place has no operation.

A dispatch that runs again after a removal (`ErrRemoved`) is one attempt. A network request that is not a call of an operation, for example `GET /v1/about`, is no attempt.

If the process stops, the counts in memory are lost. An observer does not replace the integrity check.

## Failure of an observer

A call never waits for a sink. The events go to a queue with a fixed size, 1,024 events by default. One goroutine gives them to the sink. If the queue is full, the observer drops the event and counts it in `dropped`. An error or a panic of a sink counts in `failed`. The counts of the attempts stay complete in each case. The check of the descriptors (#331) and the limits of `read_many` (#337) do not depend on the observer.

## Tests

- `reference/internal/devicetest/diagnostics_test.go` runs one list of 17 calls on the backend and on the device store. The list has positive, partial, refused, timed-out, cancelled and failed calls, a failed export and a damaged descriptor. Both stores must give the events of one expected list. The one exception is the reason of a write that a device store refuses.
- The same tests put a marker in a payload, a query, a context identity, an operation name, a collection, a URL and a storage message. No sink can have the marker, a digest or a context identity.
- The same list must give the same envelopes with no observer, and with an observer that counts, is slow, fails or has a panic.
- `backend/api/diagnostics_test.go` tests the requests: a refused request, a wait for a place, an operation that ends after its deadline, a closed connection and a panic.
- `backend/pg/diagnostics_test.go` and the tests of the other storages check the lock wait and the dependency time.

## Overhead

The target is a p95 with the observer that is not more than 5% larger than the p95 without it, for each operation of the workload. The bench uses the store `S0` of the [budget bench](../bench.md), seed 1 and one client. Three stores use one storage: `off` and `control` have no observer, and `on` writes JSON lines to a file. Each step calls the three stores with the same request, in a random order of a fixed seed. The ratio of `control` to `off` shows the noise of the measure.

```sh
cd backend && go run ./bench/observer/server -out "$BENCH_WORK/observer-mem"
cd backend && AAVANAM_PG_DSN="$TEST_DSN" go run ./bench/observer/server -out "$BENCH_WORK/observer-pg"
cd reference && go run ./bench/observer -out "$BENCH_WORK/observer-device"
```

CAUTION: The run with `AAVANAM_PG_DSN` removes each row of that database.

The requests to the backend go over HTTP on the loopback address, so each request has two events. The calls of the device store are in the process.

### Measured result

One run for each store on 2027-01-01: commit `79fc7e6601629a6587c228aebad8b205c5d61809`, a cloud container with 4 vCPU, PostgreSQL 17.12, and 3 rounds of 9 operations. A round has 1,000 calls of each operation and 100 exports. [Issue #347](https://github.com/mohanraj00/aavanam/issues/347) has the plan and the full result.

| Store | Comparisons | Met the target | Missed |
|---|---:|---:|---:|
| Device store, in the process | 27 | 19 | 8 |
| Backend, in memory, over HTTP | 27 | 26 | 1 |
| Backend, PostgreSQL, over HTTP | 27 | 25 | 2 |

Each call gave its expected result, and no event was lost. These are the misses, with the p95 in microseconds:

| Store | Round | Operation | `off` | `on` | `on` / `off` | `control` / `off` |
|---|---:|---|---:|---:|---:|---:|
| Device | 1 | `open_context` | 496.4 | 548.9 | 1.106 | 0.967 |
| Device | 1 | `read_row` | 252.5 | 306.2 | 1.213 | 1.087 |
| Device | 1 | `read_refused` | 159.0 | 178.1 | 1.120 | 1.024 |
| Device | 2 | `open_context` | 375.6 | 394.7 | 1.051 | 0.999 |
| Device | 2 | `read_64KiB` | 801.0 | 884.7 | 1.104 | 1.004 |
| Device | 2 | `read_refused` | 156.1 | 172.8 | 1.106 | 1.001 |
| Device | 3 | `read_64KiB` | 836.7 | 931.0 | 1.113 | 1.047 |
| Device | 3 | `read_refused` | 148.6 | 164.9 | 1.109 | 1.007 |
| In memory | 1 | `query_data` | 21789.8 | 22982.0 | 1.055 | 1.054 |
| PostgreSQL | 2 | `open_context` | 2514.1 | 2644.0 | 1.052 | 1.047 |
| PostgreSQL | 2 | `read_row` | 1048.7 | 1126.5 | 1.074 | 1.025 |

Thus the target is not met for the short calls of the device store. The observer adds about 10 to 50 microseconds to the median of these calls. The device calls of some milliseconds or more met the target. A different test ran on the machine for some seconds during the device run, and its effect is not known.

A second trial sent requests to the backend at a fixed rate of 10/s, 100/s and 300/s. Two lanes with no observer differed by more than 5% in 5 of 15 comparisons. So that trial cannot show an effect of 5%.
