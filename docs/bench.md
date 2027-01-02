# Budget bench

The budget bench measures the backend and the device store against the size and time budget of [the design](design/backend.md#7-size-and-time-budget), section 7. Issue #105 added it.

Each number in this document and in the result files is for the machine of its run only. It is not a claim for a different machine, a different load or a production deployment.

## Commands

| Command | What it runs |
|---|---|
| `make check-bench` | `S0` on the storage in memory, on PostgreSQL if `AAVANAM_PG_DSN` is set, and on the device store. It checks the budget. CI runs it in the `backend` job |
| `make bench-s1` | `S1` on PostgreSQL, with one client and with 16 concurrent clients. It needs `AAVANAM_PG_DSN`. CI does not run it |
| `make bench-s2` | `S2` on PostgreSQL, with 1, 16, 100 and 1 000 concurrent clients. It needs `AAVANAM_PG_DSN`. CI does not run it |
| `make bench-s3` | `S3` on the storage in memory and on PostgreSQL, with one client. It needs `AAVANAM_PG_DSN`. CI does not run it |
| `cd backend && go run ./bench -help` | The flags of the backend bench |
| `cd reference && go run ./bench -help` | The flags of the device bench |

CAUTION: Give the PostgreSQL run a database for tests only. The bench removes each row of the database of `AAVANAM_PG_DSN` before it makes the store, as the conformance driver does.

Write a result file outside the checkout with `-out`, unless the file is a recorded result in `docs/bench/`.

If PostgreSQL is in a container of a VM, each PostgreSQL time includes the port forward of the VM. To measure with no port forward, build the bench for the OS of the container and run it in the container of PostgreSQL:

```sh
cd backend && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o "$TMPDIR/aavanam-bench" ./bench
docker cp "$TMPDIR/aavanam-bench" <container>:/tmp/aavanam-bench
docker exec -e AAVANAM_PG_DSN=<DSN on the port of the container> <container> \
    /tmp/aavanam-bench -shape S1 -storage pg -clients 16 -max-time 120s -out /tmp/s1.json
```

In this setup the bench and PostgreSQL use the same CPUs of the VM.

## Layout

- `backend/bench/synth`: the generator of the synthetic store.
- `backend/bench/measure`: the timer, the percentiles, the machine description, the result file and the budget check.
- `backend/bench/suite`: the read measures and the measures of `semantic_search`. The backend and the device bench use the same requests.
- `backend/bench`: the backend bench, for the storage in memory and for PostgreSQL.
- `reference/bench`: the device bench. It is in the `reference` module, because the device store is in that module and the `backend` module does not import it.

## The synthetic store

The generator makes the store from a shape and a seed. The bytes of each payload come from the seed and the index of the payload only. Thus two runs with one shape and one seed send the same requests in the same order. The result file gives the SHA-256 digest of these requests (`request_digest`). A test makes the small shape two times and compares the store fingerprints.

The data is neutral: pseudo-words of two or three syllables from a fixed set, numbers and random bytes.

Each collection is a `serving` collection with a head. A knowledge unit binds 20 artifacts, and an overlay gives it the metadata keys `region` and `band`. The key `band` has the value `b0` for the first 500 units of the store, in the order of the collections, and `b1` for each other unit. Issue #128 added this key, so the store of a later run has different overlay descriptors than the store of the first run. The shape and the payload bytes are the same. The main collection, `c000`, has the measured read context:

- 2 000 text artifacts (`text/plain`). The phrase `amber harbor` is in each 100th text artifact. The syllable set cannot make these two words.
- An artifact of exactly 64 KiB at each 50th artifact.
- The largest table, with the columns `key`, `value`, `group` and `note`. The column `group` has 100 values, so a `where` filter on one value selects 1% of the rows.
- For `S1`, random bytes (`application/octet-stream`) in the other artifacts of the main context.

The other collections hold the rest of the declared descriptors and bytes, in text artifacts.

| Value | `S0` declared | `S0` made | `S1` declared | `S1` made |
|---|---|---|---|---|
| Descriptors | 20 000 | 20 000 | 200 000 | 200 000 |
| Payload bytes | 200 MiB | 200 MiB | 2 GiB | 2 GiB |
| Collections, each with a head | 10 | 10 | 50 | 50 |
| Members of the main context | 2 000 | 2 304 | 20 000 | 19 991 |
| Text artifacts of the main context | 2 000 | 2 000 | 2 000 | 2 000 |
| Rows and bytes of the largest table | 10 000, 2 MiB | 10 000, 2 MiB | 100 000, 20 MiB | 100 000, 20 MiB |

The main context of `S0` has more members than the design states. Reason: it must have 2 000 text artifacts, and each unit of 20 artifacts adds a binding set, a knowledge unit and an overlay.

### The vector index of `S0`

Issue #287 added an index with the method `aavanam/supplied-vectors/v1` to the `S0` run (document 24). Its content is outside the declared size in the table above:

- A snapshot of `c000` with 2 000 small units, one for each text artifact. Each unit has a binding set with that artifact, and an overlay with the key `region`. The head of `c000` has 100 units, which is too few for a useful measure. Thus the index does not use the head. The bench does not publish the new snapshot, so no head changes.
- One vector for each unit, with 384 dimensions and int8 elements. The payload `vectors` has 2 000 × (32 + 384) = 832 000 bytes (IDX-VEC-3).
- 50 query vectors.

The elements of each vector come from the seed and the number of the vector only. They are random integers from -127 to 127. No model made them, so the measures say nothing about the quality of a search. The generator calculates the expected units of each query from the vectors.

The result file describes the index in the field `index`, with its own `request_digest`. The index does not change the `request_digest`, the descriptor count, the payload bytes or the PostgreSQL size of `S0` in the result file. It also does not change the requests of the other measures:

- The backend bench writes the index after all other measures. It uses new stores on the same storage, and only these stores declare the retrieval index profile.
- The device bench writes the index to its writer store before the first export. No other bundle contains the index. The bench imports the index into a new device store after all other measures.

`S1` and `S2` have no index and no measure of `semantic_search`.

## Measures

The read measures call the backend over the network read binding on the loopback address (document 22), with PostgreSQL on the same host. They call the device store in the process, as an application on a device does. Each measure makes 1 000 calls with one client by default, and gives the count, p50, p95 and the maximum. The percentiles use the nearest rank.

| Measure | Request |
|---|---|
| `open_context` | `open_context` with the head of `c000`. The device has no heads, so it uses the snapshot root |
| `read_row` | `read` of one row of the largest table (`aavanam/row/v1`), a different row for each call |
| `read_artifact_64k` | `read` of a 64 KiB text artifact |
| `search_text` | `search_text` for `amber harbor` in the main context |
| `query_data_where` | `query_data` of the largest table with `where` on `group` |
| `publish_1000:<step>` | 40 new units in `c000`, 1 000 new descriptors, then a new head: the `put` calls, `create_snapshot`, `create_candidate` and `publish`, in the process. Five publications |

The device bench also measures the device bundle on `S0`:

- the bundle of the heads of all collections: its size, and the size as a ratio to its payload bytes;
- the time of the first import;
- the time of a bundle update that changes 1% of the artifacts (each changed unit gets a new binding set, a new knowledge unit with the same logical ID and a new overlay);
- the size of the device file after the import and after the update. The bench closes the store before it reads a size, so the write-ahead log is in the file;
- `open_context` and `search_text` on a filtered bundle (BUN-FLT-3): the export of `c000` with the filter `region = r0`, whose roots are 25 knowledge units;
- each read measure on a second filtered bundle: the export of each head with the filter `band = b0`, whose roots are 500 knowledge units (`band:<measure>`). Its context has 10 000 text artifacts, the largest table and the 64 KiB artifacts of `c000`.

With `-clients 16`, each read measure also runs with 16 concurrent clients. Each client makes its next call when its last call ends.

A call with a status other than `ok` is a failed call, for example `failed` with `deadline_exceeded` after the deadline of the read binding (NET-LIM-2, 30 s by default). The measure counts the failed calls and continues. The time of a failed call stays in the percentiles. Thus a p95 with failed calls is a lower bound. The result gives the count of failed calls and the first status. Each other error stops the bench.

### The vector search measures

On `S0`, the bench measures `semantic_search` with the index of "The vector index of `S0`", on the storage in memory, on PostgreSQL and on the device store. Each measure uses one client and a `limit` of 10. The backend gets each call over the network read binding, and the device store gets it in the process.

| Measure | Request | Source of the vectors |
|---|---|---|
| `semantic_search_first` | The first search of a new store, with no filter. 20 calls or fewer, each on a new store | The storage. All caches of the store are empty |
| `semantic_search` | A search with no filter | The vectors cache |
| `semantic_search_filter` | The same search with the filter `region = r0`, which selects one unit in four | The vectors cache |

`semantic_search_first` does not measure the vectors cache alone. A new store also has no descriptors in memory, so it reads them from the storage again. The caches of PostgreSQL, of SQLite and of the operating system are not empty.

More units match than `limit`, so the correct status is `partial` with `bounds_reached`. The bench compares the units of each result, and their order, with the expected units. A different list stops the bench. A different status is a failed call.

The bench also records these values:

- `index_build`: the time to write the snapshot and the index on the backend, with the 2 000 units;
- `index_bundle_bytes`: the size of the bundle with the index as its root;
- `index_import`: the time to import this bundle into an empty device store.

The design has no target for these measures. Thus they have no pass rule for the time, and `make check-bench` only prints the times. A failed call or a wrong result fails the job. The first run, the second run and the release run came before these measures, so they have no value for them.

## Shape S2

S2 makes a history in one base collection and 1 000 gated overlay collections (#285). Each overlay scope has a collection with a head and a layer object for each publication. The layer has the member fields of the published snapshot. Its `base` is the name of the base collection. Its `scope` is the name of the overlay scope. The gated publication has an activation with a build lock (PUB-ACT-3). A layer has no head, and `publish` takes a candidate for the snapshot (LYR-DEF-3).

| Value | S2 declared | Flag |
|---|---:|---|
| Overlay scopes | 1 000 | `-overlays` |
| Units of the base | 100 | `-base-units` |
| Units in each overlay | 3 | `-overlay-units` |
| Base publications | 365 | `-base-publications` |
| Base publications between overlay publications | 10 | `-interval` |
| Overlay publications per scope | 36 | |
| Snapshot and publication records, of each kind | 36 365 | |
| Layers and activations, of each kind | 36 000 | |
| Unit revisions | 72 464 | |
| Descriptors | 507 955 | |
| Payload bytes | 19 807 856 | |

The first base publication sets the initial units. Each later base publication changes 1% of the units. The base unit count is a positive multiple of 100. After each full interval, the bench publishes each overlay once. The bench does not call `gc_collect`. The generator keeps the current units, heads and layers in memory during the build.

Each overlay keeps one base unit, replaces one base unit and adds at least one unit. A metadata overlay for each unit gives the filter key `band` (DSC-FLT-8 and DSC-FLT-9). The bound artifacts and tables have no logical IDs that can give binding skew (CTX-SKW-1 to CTX-SKW-4).

The declared counts cover the history before the write measures. Each of the 72 464 unit revisions has one 256-byte text artifact, one binding set, one knowledge unit and one metadata overlay. Each publication has a snapshot, an overlay set and a receipt. An overlay publication adds a layer, a build lock and an activation. The history also has 1 001 tables of 167 bytes each, one schema and two shared receipts. The payload byte count includes the publication receipts. These dimensions limit the work for a runner with 4 CPUs, 16 GB of memory and 14 GB of disk. "The hosted run, with `S2`" gives the runtime and the PostgreSQL size of one run.

### S2 measures

The two read shapes use the same scope order from the seed. Each measure starts at the first scope in that order. A client step visits each scope at most once if there are enough scopes. If a step has more clients than scopes, it repeats the order to give each client a call. The time limit takes effect after at least one call per client and 20 calls in total, or after all planned calls if the step has fewer than 20.

- `heads` opens a context with the head of the base and the head of the overlay collection. The replaced base unit stays in the context.
- `layer` opens a context with only the base head and the layer for the overlay head (LYR-OPN-1). The layer replaces the base unit.

| Name after `heads/` or `layer/` | Request and result check |
|---|---|
| `open_context` | Open the context and check its two result items and context ID |
| `search_text` | Search for `amber harbor` with `band = b0` (CRD-TXT-9). Check four matches for `heads` and three for `layer` in the declared shape, with the correct artifact references and offsets |
| `query_data` | Use `where` on `group = g0`. Check the first matching row of each table and its next offset. There are two tables for `heads` and one for `layer`. Each table has two matches, so the limit of one row gives `partial` with `bounds_reached` |
| `read` | Read an artifact of the overlay and check its reference and bytes |

The bench prepares the read contexts before it times the network calls. It then uses the read binding on the loopback address. Each read measure reports the client count, call count, p50, p95 and failed call count. It also reports counts by status and reason or by transport fault. These include `deadline_exceeded` and HTTP errors. A result with the requested bound is a completed call. A wrong result stops the bench. S2 has no time targets. The result records the first client step with a failed call, if there is one. The record of a run states this step.

After the full history, the bench reads the PostgreSQL relation size with indexes. It then makes the read measures and one `publish_gated_overlay` measure in the process. This write includes the new objects, the snapshot, the candidate, the activation, the layer and the `publish` call. The `layer/export` measure exports the updated layered context with `band = b0` and checks the bundle roots (LYR-EXP-2). A write failure stops the bench.

### S2 commands

The bench refuses `-check` with S2 because S2 has no time targets.

```sh
make bench-s2 BENCH_OUT=/path/to/s2.json S2_MAX_TIME=120s S2_CLIENT_STEPS=1,16,100,1000
```

For a small run on the storage in memory:

```sh
cd backend && go run ./bench -shape S2 -storage mem -seed 1 -overlays 10 \
    -base-publications 20 -client-steps 1,16 -out "${TMPDIR:-/tmp}/s2-small.json"
```

The result file gives the machine, seed, actual dimensions and publication counts. The field `full_s2` is false if the dimensions differ from the declared shape. The field `request_digest` gives the digest of the build requests in their order.

## Shape S3

S3 has 10 000 saved plans with one `build-lock` each (#317). The flag `-plans` changes this count. One collection has 40 fee tables. The lock of plan `n` has the tables `n`, `n + 10`, `n + 20` and `n + 30`, modulo 40. The first snapshot has the first revision of each table, and the locks name these revisions. The second snapshot has a new revision of the tables 0 and 1. Thus 2 of each 10 locks have one changed input: 2 000 locks are changed and 8 000 are not changed.

The bench opens a context of the second snapshot and makes two passes over all the locks, over the network read binding on the loopback address, with one client. Each pass starts with a new store object, so it has no descriptor in the cache of the store. The caches of PostgreSQL stay.

- `stale_inputs_many`: 10 requests with 1 000 locks each.
- `stale_inputs`: 10 000 requests with one lock each.

The bench checks the item of each lock against the definition of the shape. A wrong item stops the bench. The time `<operation>_total` is the sum of the times of the calls of one pass. S3 has no time targets, so the bench refuses `-check`.

## The CI rule

A shared CI runner is slow, and its time varies. Thus `make check-bench` fails only on a clear miss:

1. A clear miss is a p95 that is more than 3 times its target (`BENCH_FACTOR`).
2. The `S0` column of the design is the target of each `S0` run: on the storage in memory, on PostgreSQL and on the device store.
3. A known miss does not fail the job. `BENCH_KNOWN` in the [Makefile](../Makefile) lists each target that a recorded run missed, with the issue of its cause. The list is empty after #128. The job still prints each value and marks each known miss.
4. A failed call is a clear miss. A known miss does not excuse it. This rule also applies to a measure with no target.
5. Each read measure stops after 10 s (`BENCH_MAX_TIME`), but it makes 20 calls or more. Thus a slow measure has a smaller count in CI. The count is in the output.

When a change makes a measure meet its target, remove the measure from `BENCH_KNOWN` in the same change.

## The first run

The first run was on 2026-11-25 (UTC), with `-seed 1`. The result files are [`docs/bench/s0-backend.json`](bench/s0-backend.json), [`docs/bench/s0-device.json`](bench/s0-device.json) and [`docs/bench/s1-pg.json`](bench/s1-pg.json).

The machine:

- CPU: Apple M4, 10 CPUs, 24 GiB of memory.
- OS: Darwin 27.0.0 arm64. Go: go1.27.2.
- PostgreSQL: 17.12, the image `postgres:17` at the digest of CI. It ran in a container on the same host, in a Linux VM of Colima with 4 CPUs and 7.7 GiB of memory. Thus the PostgreSQL times include the port forward of the VM. An earlier text of this record named Docker Desktop. That was an error.
- SQLite of the device store: 3.54.1 (`modernc.org/sqlite`).

Each number in this section is for this machine only. Each measure of `S0` made 1 000 calls with one client. A time is in ms. Each value is from the result files.

### `S0`, the read measures

| Measure | Target p95 | Memory p50 | Memory p95 | PostgreSQL p50 | PostgreSQL p95 | Device p50 | Device p95 |
|---|---|---|---|---|---|---|---|
| `open_context` | 25 | 3.7 | 6.3 | 988 | **1 555** | 32.8 | **40.4** |
| `read_row` | 5 | 8.5 | **10.5** | 17.0 | **20.4** | 9.1 | **10.6** |
| `read_artifact_64k` | 5 | 0.18 | 0.23 | 1.6 | 3.2 | 0.20 | 0.22 |
| `search_text` | 100 | 103 | **144** | 1 414 | **1 962** | 133 | **145** |
| `query_data_where` | none | 10.3 | 12.2 | 22.1 | 31.6 | 10.9 | 12.1 |

A value in bold misses its target. At the time of the first run, each miss was in `BENCH_KNOWN`, with #128. On PostgreSQL, `open_context` is 62 times its target and `search_text` is 20 times its target.

### `S0`, the publication of 1 000 descriptors

Five publications, in the process. Each one adds 40 units to `c000` and publishes a new head.

| Step | Memory p50 | Memory p95 | PostgreSQL p50 | PostgreSQL p95 |
|---|---|---|---|---|
| The `put` calls | 46.4 | 51.6 | 1 779 | 2 172 |
| `create_snapshot` | 15.0 | 21.1 | 1 253 | 1 699 |
| `create_candidate` | 4.4 | 5.2 | 1 275 | 1 619 |
| `publish` | 3.3 | 3.4 | 3.0 | 4.0 |

The build of the store took 1.9 s in memory and 47.5 s on PostgreSQL.

### `S0`, the PostgreSQL size

The PostgreSQL relations of `S0` took 140 296 192 bytes, with all indexes. The formula of the size target gives 355 532 800 bytes for `S0`. The design states the size target for `S1` only. The relations are smaller than the payload bytes, because PostgreSQL compresses the text payloads (TOAST).

### `S0`, the device bundle

| Value | Result |
|---|---|
| The bundle of all heads | 287 479 190 bytes |
| Its payload bytes | 209 714 930 bytes |
| The bundle size as a ratio to the payload bytes | 1.370 |
| `export` of the bundle | 1 396 ms |
| The first import | 18 082 ms |
| The device file after the first import | 382 717 952 bytes |
| The update bundle, 1% of the artifacts changed | 287 479 190 bytes, 726 new descriptors |
| The import of the update | 3 610 ms |
| The device file after the update | 389 545 984 bytes |
| The filtered bundle (`region = r0`, 25 knowledge-unit roots) | 10 985 668 bytes, import 314 ms |

The write-ahead log was 0 bytes at each size. The design gives no target for these values.

The update bundle has the same size as the first bundle. Reason: an `export` holds the full closure of its roots (BUN-EXP-2), so an update sends each byte again. The ratio of 1.370 comes from the base64 text of the payloads in the bundle. #129 is the issue for a delta bundle and a raw byte form.

| Device read | p50 | p95 |
|---|---|---|
| `open_context` with the snapshot root | 32.8 | 40.4 |
| `open_context` of the filtered bundle, 25 roots | 3.8 | 4.0 |
| `search_text` of the filtered bundle | 18.8 | 21.2 |

### `S1` on PostgreSQL

`make bench-s1` ran `S1` with one client and with 16 clients, with a time limit of 120 s for each measure (`S1_MAX_TIME`). The build of the store took 474 s. The main context has 19 991 members.

| Measure | Target p95, one client | 1 client: count | p50 | p95 | 16 clients: count | p50 | p95 |
|---|---|---|---|---|---|---|---|
| `open_context` | 25 | 20 | 8 024 | **11 378** | 64 | 30 000 | **30 002**, 64 failed |
| `read_row` | 10 | 608 | 189 | **255** | 907 | 2 011 | 2 903 |
| `read_artifact_64k` | 10 | 1 000 | 1.4 | 1.9 | 1 000 | 10.0 | 14.4 |
| `search_text` | 100 | 21 | 5 527 | **6 545** | 80 | 27 548 | 29 164 |
| `query_data_where` | none | 515 | 219 | 305 | 910 | 2 005 | 2 780 |

The design gives no target for 16 clients. With 16 clients, each `open_context` call failed with `deadline_exceeded` after the 30 s deadline of the read binding. Thus the p95 of 30 002 ms is a lower bound. A count of less than 1 000 shows that the time limit stopped the measure.

| `publish_1000` step, `S1` | p50 | p95 |
|---|---|---|
| The `put` calls | 1 428 | 1 991 |
| `create_snapshot` | 4 188 | 4 635 |
| `create_candidate` | 4 267 | 4 787 |
| `publish` | 2.5 | 4.5 |

The PostgreSQL relations of `S1` took 1 501 536 256 bytes, with all indexes. The size target is 3 630 825 472 bytes. Thus `S1` meets the size target on this machine. Most payloads of `S1` are text, and PostgreSQL compresses them.

## The second run, after #128

The second run was on 2026-11-25 (UTC), with `-seed 1`, on the change of #128. The result files are [`docs/bench/128-s0-backend.json`](bench/128-s0-backend.json), [`docs/bench/128-s0-device.json`](bench/128-s0-device.json), [`docs/bench/128-s1-pg-a.json`](bench/128-s1-pg-a.json), [`docs/bench/128-s1-pg-b.json`](bench/128-s1-pg-b.json) and [`docs/bench/128-s1-pg-local.json`](bench/128-s1-pg-local.json).

The machine is the machine of the first run, with the same OS, Go, PostgreSQL and SQLite. PostgreSQL ran in a container in the Linux VM of Colima 0.10.3, with 4 CPUs and 7.7 GiB of memory. The run has two setups:

- Through the port forward: the bench ran on the host and connected to the port that the VM forwards to the loopback address. This is the setup of the first run.
- In the container: the bench ran in the container of PostgreSQL, with no port forward. The bench and PostgreSQL used the same 4 CPUs of the VM. Its result file gives Linux and 4 CPUs as the machine.

The host was not idle: sessions of other projects ran on it. The table gives the load average of 1 minute of the host. It includes the load of the bench.

| Part | Start (UTC) | Load at the start | Load at the end |
|---|---|---|---|
| `S0`, memory and PostgreSQL, through the port forward | 09:35 | 4.5 | 5.4 |
| `S0`, device store | 09:38 | 5.4 | 3.7 |
| `S1`, through the port forward, run A | 09:39 | 3.7 | 11.9 |
| `S1`, in the container | 09:54 | 11.9 | 5.5 |
| `S1`, through the port forward, run B | 10:02 | 3.6 | 10.0 |

Each number in this section is for this machine and this load only. A time is in ms. "Before" is the value of the first run. Each measure of `S0` made 1 000 calls with one client.

### `S0`, the read measures

| Measure | Target p95 | Memory p50 | Memory p95 | PostgreSQL p50 | PostgreSQL p95 | Device p50 | Device p95 |
|---|---|---|---|---|---|---|---|
| `open_context` | 25 | 3.1 | 4.2 | 0.86 | 1.2 | 0.058 | 0.092 |
| `read_row` | 5 | 0.049 | 0.083 | 1.0 | 1.2 | 0.043 | 0.050 |
| `read_artifact_64k` | 5 | 0.17 | 0.19 | 1.2 | 1.5 | 0.26 | 0.31 |
| `search_text` | 100 | 5.4 | 7.5 | 17.0 | 22.3 | 11.2 | 13.1 |
| `query_data_where` | none | 7.8 | 8.6 | 16.7 | 21.7 | 11.6 | 13.8 |

Each measure meets its target on each storage. The p95 before and after:

| Measure | Target p95 | Memory before | Memory after | PostgreSQL before | PostgreSQL after | Device before | Device after |
|---|---|---|---|---|---|---|---|
| `open_context` | 25 | 6.3 | 4.2 | 1 555 | 1.2 | 40.4 | 0.092 |
| `read_row` | 5 | 10.5 | 0.083 | 20.4 | 1.2 | 10.6 | 0.050 |
| `read_artifact_64k` | 5 | 0.23 | 0.19 | 3.2 | 1.5 | 0.22 | 0.31 |
| `search_text` | 100 | 144 | 7.5 | 1 962 | 22.3 | 145 | 13.1 |
| `query_data_where` | none | 12.2 | 8.6 | 31.6 | 21.7 | 12.1 | 13.8 |

### `S0`, the filtered bundles on the device

| Device read | Target p95 | p50 | p95 |
|---|---|---|---|
| `open_context` with the snapshot root | 25 | 0.058 | 0.092 |
| `open_context` of the bundle with 25 roots (`region = r0`) | 25 | 0.10 | 0.15 |
| `search_text` of the bundle with 25 roots | 100 | 2.5 | 3.3 |
| `open_context` of the bundle with 500 roots (`band = b0`) | 25 | 1.1 | 1.5 |
| `read_row` of the bundle with 500 roots | 5 | 0.47 | 0.65 |
| `read_artifact_64k` of the bundle with 500 roots | 5 | 0.51 | 0.77 |
| `search_text` of the bundle with 500 roots | 100 | 32.2 | 36.7 |
| `query_data_where` of the bundle with 500 roots | none | 11.0 | 12.0 |

The bundle with 500 knowledge-unit roots is 166 566 216 bytes, and its import took 6 944 ms. Each device read meets its target for the snapshot root and for both filtered bundles (BUN-FLT-3). Before, `open_context` of the bundle with 25 roots had a p95 of 4.0 ms and its `search_text` 21.2 ms. The first run has no bundle with 500 roots.

### `S0`, the publication of 1 000 descriptors

| Step | Memory p50 | Memory p95 | PostgreSQL p50 | PostgreSQL p95 |
|---|---|---|---|---|
| The `put` calls | 72.4 | 82.7 | 1 554 | 1 686 |
| `create_snapshot` | 13.5 | 19.2 | 1 086 | 1 522 |
| `create_candidate` | 3.9 | 5.7 | 10.1 | 11.3 |
| `publish` | 3.2 | 3.7 | 2.7 | 3.6 |

The build of the store took 5.9 s in memory and 43.0 s on PostgreSQL. Before, it took 1.9 s and 47.5 s.

The write to the storage in memory is slower than before: the p50 of the `put` calls was 46.4 ms. Reason: the storage in memory now makes the token set of each text payload at the write. On PostgreSQL, the p50 of `create_candidate` was 1 275 ms before. It walked the closure of the snapshot through `edges`. Now it reads the stored closure of the snapshot. The other PostgreSQL steps did not change by more than 15%.

### `S0`, the size and the device bundle

The PostgreSQL relations of `S0` took 216 137 728 bytes, with all indexes and the derived tables. Before, they took 140 296 192 bytes. The formula of the size target gives 355 532 800 bytes.

| Value | Before | After |
|---|---|---|
| The bundle of all heads | 287 479 190 bytes | 287 493 078 bytes |
| The bundle size as a ratio to the payload bytes | 1.370 | 1.370 |
| `export` of the bundle | 1 396 ms | 1 277 ms |
| The first import | 18 082 ms | 13 967 ms |
| The device file after the first import | 382 717 952 bytes | 382 730 240 bytes |
| The import of the update, 726 new descriptors | 3 610 ms | 4 855 ms |
| The device file after the update | 389 545 984 bytes | 392 482 816 bytes |
| The filtered bundle with 25 roots | 10 985 668 bytes, import 314 ms | 10 985 668 bytes, import 282 ms |

The write-ahead log was 0 bytes at each size. The bundle is larger than before because each overlay has the new key `band`. The device file after the update is 2.9 MB larger than before. A possible cause is the `table_rows` rows of the largest table (2 MiB), which the row read of the bench now writes. The import of the update was slower than before. This record does not give the cause.

### `S1` on PostgreSQL, one client

`make bench-s1` ran `S1` with one client and with 16 clients, with a time limit of 120 s for each measure. Each cell is p50 / p95.

| Measure | Target p95 | Before | Port forward, run A | Port forward, run B | In the container |
|---|---|---|---|---|---|
| `open_context` | 25 | 8 024 / 11 378 | 1.0 / 1.4 | 1.6 / 3.7 | 0.31 / 0.45 |
| `read_row` | 10 | 189 / 255 | 1.1 / 1.6 | 1.6 / 3.7 | 0.31 / 0.36 |
| `read_artifact_64k` | 10 | 1.4 / 1.9 | 1.5 / 2.3 | 2.2 / 3.8 | 0.52 / 0.66 |
| `search_text` | 100 | 5 527 / 6 545 | 20.1 / 26.0 | 25.1 / 35.4 | 17.1 / 21.6 |
| `query_data_where` | none | 219 / 305 | 186 / 253 | 165 / 210 | 111 / 165 |

Each measure with a target meets it in each setup and in each run. The time limit stopped `query_data_where` at 624 calls in run A and at 691 calls in run B. Each other measure made 1 000 calls.

### `S1` on PostgreSQL, 16 clients

The design gives no target for 16 clients. The limit of this record is 2 times the target of one client, with no failed call. Each cell is p50 / p95.

| Measure | Limit p95 | Before | Port forward, run A | Port forward, run B | In the container |
|---|---|---|---|---|---|
| `open_context` | 50 | 30 000 / 30 002, 64 failed | 5.9 / 7.5 | 4.7 / 7.0 | 1.4 / 1.6 |
| `read_row` | 20 | 2 011 / 2 903 | 5.7 / **23.1** | 4.4 / 6.3 | 0.89 / 1.2 |
| `read_artifact_64k` | 20 | 10.0 / 14.4 | 10.0 / **27.9** | 7.7 / 11.4 | 2.8 / 5.3 |
| `search_text` | 200 | 27 548 / 29 164 | 190 / **423** | 144 / 179 | 124 / 164 |
| `query_data_where` | none | 2 005 / 2 780 | 1 807 / 2 257 | 1 644 / 1 856 | 937 / 1 252 |

A value in bold is more than the limit. No call failed in run A, in run B or in the container. Each measure made 1 000 calls.

Through the port forward, the result is not stable. Run A is more than the limit for three measures, and run B is not more than the limit for each measure. The two runs have the same code and the same store. Thus this record does not show that the backend meets the limit for 16 clients through the port forward of this host.

In the container, each measure is not more than its limit. `search_text` has a p95 of 164 ms against the limit of 200 ms. This is the only setup of this record that shows the limit for 16 clients, and it has one run.

A profile of `search_text` with 16 clients on the host gave these values. The profile has no result file:

- The process that forwards the port of the VM used more than one CPU.
- PostgreSQL used about 1.3 of its 4 CPUs, and most of its connections were idle.
- A pool of 32 connections, in place of the default of 10, gave the same times.
- One search of one client took about 17 ms: about 6 ms for the scan of the candidate bytes, about 6 ms for the statement that reads the bit sets of the 2 000 text digests, and the rest for the other statements.

The profile shows no wait for a connection and no wait in PostgreSQL. This points to the CPUs of the host and to the port forward as the limit for 16 clients: the bench, the port forward and the VM of PostgreSQL use the same 10 CPUs, with the load of other sessions. The run in the container agrees with this, but this record has no measure that proves it.

### `S1`, the publication of 1 000 descriptors

Each cell is p50 / p95.

| Step | Before | Port forward, run A | Port forward, run B | In the container |
|---|---|---|---|---|
| The `put` calls | 1 428 / 1 991 | 3 173 / 3 664 | 1 715 / 2 221 | 404 / 566 |
| `create_snapshot` | 4 188 / 4 635 | 10 239 / 12 503 | 5 535 / 5 831 | 982 / 1 037 |
| `create_candidate` | 4 267 / 4 787 | 77 / 102 | 46 / 70 | 32 / 69 |
| `publish` | 2.5 / 4.5 | 4.2 / 16.8 | 3.1 / 4.2 | 0.86 / 2.1 |
| The build of the store | 474 s | 513 s | 484 s | 218 s |

`create_candidate` reads the stored closure of the snapshot now. Through the port forward, the `put` calls and `create_snapshot` were slower than before in both runs: the p50 of `create_snapshot` is 1.3 times the value of the first run in run B and 2.4 times in run A. Possible causes are the derived rows that a write now makes (the `closures` rows of a new snapshot and the token sets) and the host load. This record does not separate them. The sum of the p50 of the four steps was 9 886 ms before. It is 7 300 ms in run B and 13 493 ms in run A.

The PostgreSQL relations of `S1` took 2 191 810 560 bytes in run A and in the container, and 2 191 851 520 bytes in run B, with all indexes and the derived tables. Before, they took 1 501 536 256 bytes. The size target is 3 630 825 472 bytes. Thus `S1` meets the size target on this machine.

## The release run, on 0.5.0

The release run was on 2026-11-26 (UTC), with `-seed 1`, on the commit of the 0.5.0 release preparation (#141, `706a4e5`). It has only the setup in the container, with 3 runs of `make bench-s1` and a time limit of 120 s for each measure. The result files are [`docs/bench/050-s1-container-1.json`](bench/050-s1-container-1.json), [`docs/bench/050-s1-container-2.json`](bench/050-s1-container-2.json) and [`docs/bench/050-s1-container-3.json`](bench/050-s1-container-3.json).

The machine and the container are the same as in the second run. Each run started only when the load average of 1 minute of the host was less than 2. The load includes the load of the bench.

| Run | Start (UTC) | Load at the start | Load at the end |
|---|---|---|---|
| 1 | 02:33 | 1.50 | 4.25 |
| 2 | 02:42 | 1.76 | 3.90 |
| 3 | 02:51 | 1.94 | 4.01 |

Each number in this section is for this machine and this load only. A time is in ms. Each measure made 1 000 calls. Each cell is p50 / p95.

### `S1` on PostgreSQL, one client

| Measure | Target p95 | Run 1 | Run 2 | Run 3 |
|---|---|---|---|---|
| `open_context` | 25 | 0.28 / 0.42 | 0.29 / 0.33 | 0.28 / 0.39 |
| `read_row` | 10 | 0.30 / 0.33 | 0.30 / 0.34 | 0.30 / 0.42 |
| `read_artifact_64k` | 10 | 0.48 / 0.71 | 0.49 / 0.83 | 0.48 / 0.61 |
| `search_text` | 100 | 13.8 / 16.4 | 14.0 / 16.3 | 13.8 / 16.0 |
| `query_data_where` | none | 100 / 118 | 101 / 107 | 100 / 107 |

### `S1` on PostgreSQL, 16 clients

The limit is 2 times the target of one client, with no failed call, as in the second run.

| Measure | Limit p95 | Run 1 | Run 2 | Run 3 |
|---|---|---|---|---|
| `open_context` | 50 | 1.4 / 1.6 | 1.4 / 2.2 | 1.4 / 3.1 |
| `read_row` | 20 | 0.91 / 1.6 | 0.90 / 1.2 | 0.87 / 1.1 |
| `read_artifact_64k` | 20 | 2.3 / 5.1 | 2.5 / 5.4 | 2.2 / 4.7 |
| `search_text` | 200 | 85 / 110 | 90 / 118 | 86 / 112 |
| `query_data_where` | none | 679 / 994 | 647 / 881 | 657 / 871 |

No call failed. In each of the 3 runs, each measure is not more than its limit.

### `S1`, the publication of 1 000 descriptors

| Step | Run 1 | Run 2 | Run 3 |
|---|---|---|---|
| The `put` calls | 424 / 484 | 388 / 424 | 393 / 436 |
| `create_snapshot` | 1 032 / 1 083 | 977 / 1 074 | 962 / 1 072 |
| `create_candidate` | 33 / 65 | 32 / 66 | 33 / 62 |
| `publish` | 1.1 / 3.3 | 0.79 / 3.1 | 0.77 / 1.9 |
| The build of the store | 167 s | 157 s | 157 s |

The PostgreSQL relations of `S1` took from 2 191 810 560 to 2 191 843 328 bytes, with all indexes and the derived tables. The size target is 3 630 825 472 bytes.

### An earlier attempt

An earlier set of 3 runs in the container, on the commit of #128 (`31982de`), had one run that was more than the limit. In that run, the p95 of `search_text` with 16 clients was 255 ms against the limit of 200 ms. That run started at a load of 1.99, and the load was 12.5 at its end. In that run, the p95 of `open_context`, `read_row` and `read_artifact_64k` was 3 to 9 times the value of the other two runs, and the p95 of `search_text` was about 2 times. The other two runs were not more than the limit. No call failed. This record does not include the result files of that attempt. The release run above replaces it.

## The hosted run, with `S2`

The hosted run was on 2026-12-08 (UTC), with `-seed 1`, on the commit of #310 (`10a7c72`). This commit is after release 1.2.0. Each job ran on one standard GitHub runner with 4 CPUs and 16 GB of memory. The bench clients, the server and PostgreSQL 17.12 used the same 4 CPUs. Thus a step with many clients also measures the CPU time of the clients. Each read measure had a time limit of 120 s.

Hosted runners have different processors. Thus one job ran the commits that this record compares, one after the other, each with its own empty database. The jobs used a temporary copy of [`bench.yml`](../.github/workflows/bench.yml) that accepts a list of commits. It built `./bench` of each commit and ran it with the options of that workflow.

| Job | Processor | Commits, in the order of the runs |
|---|---|---|
| `S0` | AMD EPYC 9V74 80-Core Processor | 0.5.0, `10a7c72`, 0.5.0, `10a7c72` |
| `S1` | INTEL(R) XEON(R) PLATINUM 8573C | 0.5.0, `10a7c72`, 0.5.0, `10a7c72` |
| `S2` | AMD EPYC 9V45 96-Core Processor | `fc62d7b` (before #308), `10a7c72` (after #308) |

Release 0.5.0 is the commit `6c3df6e`. It has no `S2` shape. The result files are:

- `S0` on 0.5.0: [`docs/bench/285-s0-050-1.json`](bench/285-s0-050-1.json) and [`docs/bench/285-s0-050-2.json`](bench/285-s0-050-2.json);
- `S0` on `10a7c72`: [`docs/bench/285-s0-new-1.json`](bench/285-s0-new-1.json) and [`docs/bench/285-s0-new-2.json`](bench/285-s0-new-2.json);
- `S1` on 0.5.0: [`docs/bench/285-s1-050-1.json`](bench/285-s1-050-1.json) and [`docs/bench/285-s1-050-2.json`](bench/285-s1-050-2.json);
- `S1` on `10a7c72`: [`docs/bench/285-s1-new-1.json`](bench/285-s1-new-1.json) and [`docs/bench/285-s1-new-2.json`](bench/285-s1-new-2.json);
- `S2`: [`docs/bench/285-s2-before-308.json`](bench/285-s2-before-308.json) and [`docs/bench/285-s2-after-308.json`](bench/285-s2-after-308.json).

Each number in this section is for the runner of its job only. Do not compare the values of two jobs. A time is in ms, and each cell is p50 / p95. Each read measure made 1 000 calls, unless the cell gives a different count. No call failed, unless the cell gives a count of failed calls.

### `S0`, one client

| Measure | Target p95 | 0.5.0, run 1 | 0.5.0, run 2 | `10a7c72`, run 1 | `10a7c72`, run 2 |
|---|---|---|---|---|---|
| `open_context` | 25 | 0.98 / 7.57 | 1.01 / 6.97 | 1.47 / 2.78 | 1.49 / 4.28 |
| `read_row` | 5 | 0.88 / 0.94 | 0.89 / 0.95 | 0.99 / 1.06 | 0.99 / 1.09 |
| `read_artifact_64k` | 5 | 1.15 / 1.73 | 1.16 / 1.72 | 1.27 / 1.83 | 1.27 / 1.76 |
| `search_text` | 100 | 24.3 / 26.4 | 24.9 / 27.0 | 25.1 / 27.9 | 24.5 / 26.9 |
| `query_data_where` | none | 21.1 / 25.8 | 21.4 / 26.3 | 21.1 / 26.3 | 21.2 / 26.3 |

### `S0`, 16 clients

| Measure | 0.5.0, run 1 | 0.5.0, run 2 | `10a7c72`, run 1 | `10a7c72`, run 2 |
|---|---|---|---|---|
| `open_context` | 5.76 / 85.2 | 6.08 / 43.7 | 9.37 / 37.6 | 9.09 / 115 |
| `read_row` | 4.37 / 5.18 | 4.45 / 5.57 | 5.14 / 5.97 | 5.14 / 6.01 |
| `read_artifact_64k` | 8.65 / 12.6 | 9.34 / 14.1 | 9.56 / 13.7 | 9.59 / 13.7 |
| `search_text` | 185 / 235 | 191 / 241 | 194 / 237 | 188 / 237 |
| `query_data_where` | 195 / 258 | 196 / 255 | 197 / 262 | 195 / 257 |

### `S0`, the publication of 1 000 descriptors and the size

Each publication step made 5 calls.

| Measure | 0.5.0, run 1 | 0.5.0, run 2 | `10a7c72`, run 1 | `10a7c72`, run 2 |
|---|---|---|---|---|
| The `put` calls | 905 / 998 | 939 / 1 007 | 826 / 894 | 852 / 1 273 |
| `create_snapshot` | 554 / 766 | 559 / 776 | 559 / 776 | 547 / 830 |
| `create_candidate` | 13.5 / 26.2 | 11.6 / 19.1 | 12.6 / 16.1 | 12.5 / 71.5 |
| `publish` | 1.90 / 7.98 | 1.71 / 2.79 | 2.08 / 2.56 | 2.32 / 140 |
| The build of the store | 38 s | 35 s | 34 s | 34 s |
| The PostgreSQL relations, in bytes | 216 195 072 | 216 195 072 | 216 227 840 | 216 227 840 |

The size target is 355 532 800 bytes.

### `S1`, one client

| Measure | Target p95 | 0.5.0, run 1 | 0.5.0, run 2 | `10a7c72`, run 1 | `10a7c72`, run 2 |
|---|---|---|---|---|---|
| `open_context` | 25 | 1.23 / 1.36 | 1.23 / 1.34 | 1.65 / 1.80 | 1.64 / 1.81 |
| `read_row` | 10 | 0.79 / 0.98 | 0.86 / 0.97 | 0.98 / 1.13 | 0.99 / 1.13 |
| `read_artifact_64k` | 10 | 1.20 / 1.62 | 1.18 / 1.72 | 1.35 / 1.74 | 1.32 / 1.81 |
| `search_text` | 100 | 24.7 / 31.0 | 23.9 / 29.6 | 24.8 / 30.7 | 24.7 / 30.7 |
| `query_data_where` | none | 206 / 222 (577 calls) | 204 / 220 (582 calls) | 206 / 219 (579 calls) | 205 / 223 (579 calls) |

### `S1`, 16 clients

| Measure | 0.5.0, run 1 | 0.5.0, run 2 | `10a7c72`, run 1 | `10a7c72`, run 2 |
|---|---|---|---|---|
| `open_context` | 5.18 / 6.33 | 5.22 / 6.22 | 8.34 / 11.3 | 8.27 / 10.3 |
| `read_row` | 3.58 / 4.85 | 3.50 / 4.43 | 4.17 / 4.78 | 4.14 / 4.82 |
| `read_artifact_64k` | 7.82 / 12.8 | 7.47 / 13.6 | 8.35 / 14.7 | 8.27 / 14.8 |
| `search_text` | 198 / 248 | 199 / 247 | 198 / 246 | 199 / 243 |
| `query_data_where` | 1 664 / 1 962 | 1 652 / 1 973 | 1 657 / 2 003 | 1 670 / 2 032 |

### `S1`, the publication of 1 000 descriptors and the size

Each publication step made 5 calls.

| Measure | 0.5.0, run 1 | 0.5.0, run 2 | `10a7c72`, run 1 | `10a7c72`, run 2 |
|---|---|---|---|---|
| The `put` calls | 903 / 928 | 894 / 939 | 810 / 850 | 840 / 922 |
| `create_snapshot` | 2 384 / 2 604 | 2 305 / 2 485 | 2 406 / 2 578 | 2 411 / 2 549 |
| `create_candidate` | 59.0 / 63.2 | 59.7 / 66.5 | 59.8 / 75.8 | 57.6 / 70.3 |
| `publish` | 1.99 / 3.00 | 1.74 / 2.49 | 2.29 / 3.48 | 1.91 / 2.83 |
| The build of the store | 362 s | 356 s | 341 s | 342 s |
| The PostgreSQL relations, in bytes | 2 191 859 712 | 2 191 802 368 | 2 191 835 136 | 2 191 843 328 |

The size target is 3 630 825 472 bytes.

### `S0`, the vector search

Release 0.5.0 does not have these measures. They have no target.

| Measure, one client | `10a7c72`, run 1 | `10a7c72`, run 2 |
|---|---|---|
| `semantic_search_first` | 5.04 / 6.63 (20 calls) | 4.71 / 5.66 (20 calls) |
| `semantic_search` | 1.95 / 2.34 | 1.91 / 2.19 |
| `semantic_search_filter` | 3.04 / 6.87 | 3.02 / 6.88 |
| `index_build` | 3.5 s | 3.4 s |

### `S2`, the client steps

The two runs have the declared shape of `S2` (`full_s2` is true) and the same build requests (`request_digest`). `S2` has no time targets.

Before #308 (`fc62d7b`):

| Measure | 1 client | 16 clients | 100 clients | 1 000 clients |
|---|---|---|---|---|
| `heads/open_context` | 2.06 / 2.83 | 11.8 / 21.6 | 77.7 / 99.7 | 443 / 771 |
| `heads/search_text` | 27.7 / 35.9 | 172 / 202 | 1 263 / 1 414 | 5 184 / 9 842 |
| `heads/query_data` | 2.77 / 3.20 | 16.3 / 22.5 | 60.5 / 88.6 | 288 / 508 |
| `heads/read` | 0.51 / 0.59 | 3.08 / 3.51 | 21.8 / 24.7 | 109 / 195 |
| `layer/open_context` | 1.11 / 1.21 | 8.20 / 16.3 | 46.7 / 50.8 | 268 / 504 |
| `layer/search_text` | 101 / 180 | 535 / 1 144 | 2 870 / 5 995 | 18 288 / 30 009 (**233 failed**) |
| `layer/query_data` | 77.3 / 142 | 519 / 980 | 2 977 / 5 286 | 15 627 / 28 054 |
| `layer/read` | 0.55 / 124 | 230 / 927 | 21.7 / 28.0 | 107 / 181 |

After #308 (`10a7c72`):

| Measure | 1 client | 16 clients | 100 clients | 1 000 clients |
|---|---|---|---|---|
| `heads/open_context` | 3.02 / 4.08 | 11.5 / 14.8 | 76.2 / 100 | 602 / 956 |
| `heads/search_text` | 29.1 / 34.6 | 159 / 179 | 1 244 / 1 319 | 5 212 / 9 780 |
| `heads/query_data` | 2.66 / 3.10 | 7.91 / 11.2 | 53.8 / 75.3 | 252 / 489 |
| `heads/read` | 0.53 / 0.59 | 3.16 / 3.60 | 20.6 / 23.7 | 107 / 185 |
| `layer/open_context` | 1.16 / 1.25 | 7.26 / 8.17 | 45.3 / 59.1 | 249 / 439 |
| `layer/search_text` | 25.7 / 29.3 | 164 / 190 | 1 217 / 1 315 | 5 108 / 9 698 |
| `layer/query_data` | 1.89 / 2.11 | 13.1 / 16.0 | 74.1 / 102 | 383 / 680 |
| `layer/read` | 0.55 / 1.56 | 4.23 / 10.8 | 29.7 / 52.7 | 208 / 332 |

Before #308, the first step with a failed call is 1 000 clients. Each failed call has the reason `deadline_exceeded`, after the 30 s deadline of the read binding. Thus a p95 of about 30 000 ms is a lower bound. After #308, no step has a failed call.

An earlier job ran `fc62d7b` on a runner with a slower processor (AMD EPYC 7763 64-Core Processor). Its first step with a failed call is also 1 000 clients. `layer/search_text` had 474, `layer/query_data` had 464 and `layer/read` had 42 failed calls of 1 000. The `heads` measures had no failed call. The result file is [`docs/bench/285-s2-before-308-first.json`](bench/285-s2-before-308-first.json). This record has no run after #308 on that processor.

### `S2`, the other measures

| Measure | Before #308 | After #308 |
|---|---|---|
| `publish_gated_overlay`, one call | 23.1 ms | 21.3 ms |
| `layer/export`, one call | 93.1 ms | 11.1 ms |
| The build of the full history | 814 s | 746 s |
| The PostgreSQL relations after the full history, with all indexes | 671 662 080 bytes | 671 670 272 bytes |

## The run of `S3`

The run was on 2027-01-02 (UTC), on the change that adds `stale_inputs_many` (#317). The machine was a cloud container with 4 CPUs (Intel(R) Xeon(R) Processor @ 2.10GHz) and 16 GB of memory. The client, the server and PostgreSQL 17.12 used the same CPUs. The result file is [`docs/bench/317-s3.json`](bench/317-s3.json). This is one run. Each number is for this machine only. A time is in ms.

| Storage | 1 000 locks in one call, p50 / largest | 10 000 locks in 10 calls | One lock in one call, p50 / p95 | 10 000 locks in 10 000 calls |
|---|---|---|---|---|
| In memory | 16.6 / 20.3 | 166 | 0.262 / 0.493 | 2 860 |
| PostgreSQL 17.12 | 40.4 / 55.5 | 423 | 2.32 / 3.46 | 24 390 |

The locks of this shape share 40 tables, and the store reads each shared object one time for a request. The store keeps at most 131 072 references for the later locks of a request, and this shape stays below this limit. Locks that share no input need more reads. The record does not measure such locks, large closures, a layered context or more than one client.

## Findings of the first run

- `open_context`, the row read and `search_text` miss their targets on each storage. On PostgreSQL, the time grows with the store: from `S0` to `S1`, the p95 of `open_context` grows from 1.6 s to 11.4 s and the p95 of `search_text` from 2.0 s to 6.5 s. #128 is the issue for the read indexes of the design.
- In an earlier `S1` run on this machine, one `open_context` call with one client failed with `deadline_exceeded`. That run stopped at the failure, so it has no result file. The bench now counts a failed call and continues.
- The 64 KiB artifact read meets its target on each storage and on both shapes.
- An update bundle holds the full closure (BUN-EXP-2), so a change of 1% of the artifacts sends the full 287 MB again. The bundle is 1.37 times its payload bytes. #129 is the issue for a delta bundle and a raw byte form.
- The PostgreSQL size meets the target on `S0` and on `S1`.

## Findings of the second run

- On `S0`, each read measure meets its target on the storage in memory, on PostgreSQL and on the device store. On the device, this is true for the snapshot root, for the filtered bundle with 25 roots and for the filtered bundle with 500 knowledge-unit roots. `BENCH_KNOWN` is empty.
- On `S1` with one client, each read measure meets its target, through the port forward and in the container.
- On `S1` with 16 clients, no call failed. In the container, each measure is not more than 2 times its target. Through the port forward of this host, one run of two is more than this limit for `read_row`, `read_artifact_64k` and `search_text`. The limit for 16 clients is shown only in the setup with no port forward.
- The write to the storage in memory is slower, because it makes the token sets. On `S1` through the port forward, the `put` calls and `create_snapshot` were slower than in the first run, and `create_candidate` is about 90 times faster. The cause of the slower steps is not known from this record.
- The derived tables add 46% to the PostgreSQL size of `S1`. The size is 60% of the size target.
- The scan of the candidate bytes makes one allocation for each word. It is a possible later change to decrease the CPU of `search_text`.

## Findings of the release run

- On `S1` with one client, each read measure meets its target in each of the 3 runs.
- On `S1` with 16 clients, in the container, each measure is not more than 2 times its target in each of the 3 runs, and no call failed. The highest p95 of `search_text` is 118 ms against the limit of 200 ms.
- The record has no run through the port forward. The second run shows that the result through the port forward of this host is not stable.
- An earlier attempt had one run of 3 that was more than the limit, at a high load of the host. Thus the limit for 16 clients depends on a quiet host.

## Findings of the hosted run

- On `S0` and `S1` with one client, each read measure meets its target in each run, on 0.5.0 and on `10a7c72`. The PostgreSQL size also meets its target.
- `open_context` is slower than on 0.5.0. With one client, its p50 grows from about 1.0 to 1.5 ms on `S0` and from 1.2 to 1.6 ms on `S1`. With 16 clients, it grows from about 5.9 to 9.2 ms on `S0` and from 5.2 to 8.3 ms on `S1`. The cause is not known from this record. #311 is the issue for it.
- The p50 of `read_row` and `read_artifact_64k` is also higher than on 0.5.0 in each comparison. The p50 of `search_text` and `query_data_where` is about the same.
- The design gives no target for 16 clients. The second run used a limit of 2 times the target of one client. On these runners, the p95 of `search_text` with 16 clients is more than that limit of 200 ms in each run, on 0.5.0 and on `10a7c72`. On `S0`, the p95 of `open_context` is more than its limit of 50 ms in one run of two on each version. Thus this record does not show that limit on a hosted runner.
- After #308, `S2` has no failed call with 1 000 clients on this runner. The first read in a layered context now reads the sources of the objects in one batch. With 1 000 clients, the p50 of `layer/query_data` goes from 15.6 s to 0.38 s.
- With 1 000 clients, `search_text` has a p95 of 9.8 s with `heads` and 9.7 s with `layer` after #308. The deadline is 30 s. A slower machine has a smaller margin.
- `layer/read` is slower after #308 with 100 clients (p50 from 21.7 to 29.7 ms) and with 1 000 clients (from 107 to 208 ms). With 16 clients, it is faster (from 230 to 4.23 ms). The cause is not known from this record. #311 is also the issue for it.
- `S2` has one run on each commit in this job. Some `heads` measures also differ between the two runs, for example the p50 of `heads/open_context` with 1 000 clients (443 and 602 ms). Thus the record does not separate a small change from the variation between runs.
- `S2` has no retrieval index. The record does not measure a layered context with many indexes.
- The hosted run has no device store and no storage in memory.
