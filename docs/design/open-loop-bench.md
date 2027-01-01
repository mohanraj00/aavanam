# Open-loop operation bench

Refs #348 and #309. The existing size and concurrency benches stay in use. This bench measures a fixed schedule of arrivals, with the S2 synthetic catalogue, rather than a fixed number of clients in a closed loop.

## Workload

The storage is the storage in memory, or PostgreSQL with `-storage pg` and an empty database in `AAVANAM_PG_DSN`. The server read handler runs on the loopback address with HTTP keep-alive. It has 64 admission places. The bench has 64 concurrent attempt places and a deadline of three seconds from the scheduled arrival of each attempt. Gated publication runs in the same process. One publication at a time updates the first scope of the seeded catalogue. Other calls use the actual read handler of the store.

The fixture uses seed 1, 100 base units and 1,000 layer scopes of three units each, with one base publication. The freeze step records the source commit, machine, Go version, CPU count, memory size, GOMAXPROCS, catalogue request digest, and the digest of the expected read views. The run step builds the same fixture and checks both digests before measuring calls.

Each group of 20 arrivals has three first opens of previously unopened layer scopes, one repeated open, four artifact reads, four text searches, four filtered listings, two filtered table queries, one staged publication and one negative request. The negative requests alternate between a missing reference and a storage dependency that raises a storage fault. The repeated opens and the reads use 16 scopes opened and warmed before the measurements. A first open is cold for its context. Parts of the shared base closure can already be in memory.

The fixture computes the revision of each generated S2 descriptor from its declared fields and payload digest. The successful shape checks compare the exact expected references, selected units, match selectors, table values, and artifact bytes and descriptor identity. The limited table query has an expected `partial` result with `bounds_reached` and an exact next position. The two negative outcomes must give their specified status and reason. The publication verifies the new head and reads the changed artifact. A discrepancy is a failed check, even if HTTP returned success.

## Run

Keep the working files and results outside the checkout. Set `BENCH_WORK` to an existing directory on local storage. Use a different output directory for each run. Source commits below are full commit SHAs.

For the released baseline, export the backend of the release into a separate directory. Copy only the new bench command, its new suite and generator files, and the two bench-only generator changes of this PR. Keep the original release implementation, module paths and dependencies.

Build the command in that checkout. For example, from the exported backend directory:

```sh
go build -o "$BENCH_WORK/openloop-baseline" ./bench/openloop
"$BENCH_WORK/openloop-baseline" -mode freeze -scopes 1000 \
  -source "$BASELINE_SHA" -manifest "$BENCH_WORK/workload.json"
"$BENCH_WORK/openloop-baseline" -source "$BASELINE_SHA" \
  -manifest "$BENCH_WORK/workload.json" -out "$BENCH_WORK/baseline"
```

The default schedule has 220 arrivals at 1/s and 1,100 arrivals at each of 10/s, 30/s, 70/s and 100/s. The warm and cold scopes stay consistent over the run. A development smoke freeze uses `-smoke -scopes 50` and has a smaller schedule. The full baseline must be kept before a performance change.

After the descriptor and bulk-read integrity work of #331 and #337 is available in the combined release, build the command with the candidate implementation. Use the same machine and workload manifest:

```sh
go build -o "$BENCH_WORK/openloop-candidate" ./bench/openloop
"$BENCH_WORK/openloop-candidate" -source "$CANDIDATE_SHA" \
  -manifest "$BENCH_WORK/workload.json" -out "$BENCH_WORK/candidate"
python3 -B bench/openloop/compare.py "$BENCH_WORK/baseline" "$BENCH_WORK/candidate"
```

Options of the freeze step and of the run step:

- `-cells RATE:ATTEMPTS,...` gives other rates and lengths.
- `-reuse-scopes` lets a first open use a layer scope again, for a schedule with more first opens than scopes. The context of such an open is new, but the parsed descriptors can be in memory.
- `-descriptor-cache-bytes` at the run step sets the limit of the descriptor cache.
- `-observe` at the run step gives the store a diagnostic observer ([diagnostics.md](diagnostics.md)). The run directory then has each event in `diagnostics.jsonl` and the counts in `diagnostics.json`.

`rates.sh` runs one version at many rates. `soak.sh mem|pg` makes one long run. On PostgreSQL it stops or pauses the database container each 30 minutes, records the time of each fault, and runs `aavanam-check` at the end. `soak_report.py DIRECTORY mem|pg` gives the result of a long run. It fails for a wrong result, and for a missed attempt that is not in the time of a fault or in the 5 seconds after it. Read the scripts before you use them: they expect the binaries and the frozen digests in their own folder.

This comparison does not replace the operation conformance vectors. Do the independent descriptor-tamper and bulk-read refusal checks on the candidate also. For the cost of the diagnostic observer (#347), run one binary with and without `-observe`, and use the paired bench of [diagnostics.md](diagnostics.md#overhead).

## Evidence

Each run directory has the frozen manifest, run metadata, binary SHA-256, each attempted result as a JSON line, the summaries by offered rate and operation, and the completion outcome. A failed or interrupted run retains its records. The scheduler does not wait for a completion before the next arrival. It records each unstarted, dropped, refused, cancelled, timed-out or incorrect attempt. An absent record after an interrupted run is an unrecorded attempt in the comparison.

A latency is the time from the scheduled arrival to the end of the check. The summaries give the sample count, start count, outcomes, maximum number of outstanding attempts, request and response byte count, total publication queue wait, and p50/p95/p99 of started attempts and verified successful attempts. The achieved rate is the started attempt count divided by the larger of elapsed time and the duration of the offered schedule. The verified rate uses only verified successes in the same rate window. The run metadata gives the machine and exact implementation pin. The resource snapshots give process CPU time, peak RSS, heap and allocation counts and the process-wide mutex wait. The publication also keeps the duration and byte counts of each direct stage. With `-observe`, the events give the storage lock wait and the dependency time of each operation.

The comparison requires equal workload manifests and machine/storage metadata. It reports verified percentiles and error counts, and makes a p95 comparison only with at least 200 verified attempts on both runs and no unexpected outcomes for that operation. It reports small p99 samples with their count. A single pair does not give run-to-run variation. The full comparison must state the saturation point, the actual misses and the next limit to measure. Device measurements remain separate work.

## Initial development runs

The first two runs used released pin v1.3.0 (283a2769a24dbb8c2af113d8417c3c7a8a0e25ad) with an Apple M4, 10 CPUs, 24 GiB memory, Darwin 27.0.0 arm64 and Go 1.27.2. The first run used 40 scopes and 82 attempts. All 82 started, 78 gave verified success and four gave expected dependency failures. The second used 50 scopes and 162 attempts. All 162 started, 154 gave verified success, four gave expected dependency failures and four failed the bench check. The failed check expected an empty item list on a missing read. CRD-READ-2 and CRD-READ-3 require one refused item. The new code takes that outcome from the clause and checks the requested reference in the reason.

Both raw records, including the failed run, are retained. These samples are development checks and do not establish service rates.

## Measured runs

The plans, the results and the digests of the evidence are in #348. Each plan was written before its run.

- [Rates](https://github.com/mohanraj00/aavanam/issues/348#issuecomment-8246959851): release 1.4.0 and `main` in paired runs, 84,960 attempts. No wrong result and no lost publication. In memory, release 1.4.0 missed attempts from 30 requests/s, and `main` had none at 700 requests/s. On PostgreSQL, the two versions had no missed attempt at 300 requests/s and missed attempts at 500 requests/s.
- [Long run](https://github.com/mohanraj00/aavanam/issues/348#issuecomment-8260518886): `main` for 10 hours on each storage, with 20 faults of the database. No wrong result and no lost publication in 2,160,000 attempts. The run showed that a publication in memory becomes slower with the number of the publications (#360).
