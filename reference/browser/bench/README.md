# Size and speed of the browser reader

This note compares the browser reader in headless Chrome with the Go device reader of `reference/device`, on the same bundle. Each number is for the machine of the run only. It is not a claim for a different machine, a different browser or a different bundle.

## Method

- `bundle.py` makes the bundle with the Python reference store. The bundle has one snapshot of N knowledge units. Each unit binds one text artifact of about 1 KiB of pseudo-words. The phrase `amber harbor` is in each 100th artifact. The bytes come from a fixed seed, so two runs make the same bundle.
- `bench.mjs` sends the same lines of the conformance protocol (conformance/README.md) to each driver: `reference/cmd/aavanam-device` for the Go reader, and `test/browser_driver.mjs` for the browser reader. Each time is from the write of the line to the reply. Thus each time has the cost of the protocol: a pipe for the two readers, and for Chrome also one call of the DevTools protocol and one message to the Worker.
- The import time is the median of 3 imports into an empty store. Each read time is the median of 25 calls in one read context on the snapshot.
- The size of the Go store is the size of `device.sqlite` and `output.sqlite` after the driver closes and a checkpoint moves the write-ahead log into each file. The size of the browser store is the size of a SQLite file of `node:sqlite` with the same store logic and the same schema after the import. In Chrome, the OPFS VFS `opfs-sahpool` adds a header of 4 KiB to each file.

```sh
PYTHONPATH=src python3 -B reference/browser/bench/bundle.py --records 2000 --out "$TMPDIR/bench-bundle.json"
(cd reference && go build -o "$TMPDIR/aavanam-device" ./cmd/aavanam-device)
AAVANAM_SQLITE_DIR=<folder> node reference/browser/bench/bench.mjs "$TMPDIR/bench-bundle.json" "$TMPDIR/aavanam-device"
```

## Result

Machine: Apple M4, 24 GiB memory, macOS 27.0.1, Node.js 25.8.0, Google Chrome 158 (headless), Go 1.27.2, SQLite WebAssembly 3.54.1. Date: 2026-12-04.

| Measure | 2 000 records, Go | 2 000 records, browser | 10 000 records, Go | 10 000 records, browser |
|---|---|---|---|---|
| Bundle (JSON) | 4.2 MB | 4.2 MB | 21.2 MB | 21.2 MB |
| Descriptors, payloads | 6 001, 2 000 | 6 001, 2 000 | 30 001, 10 000 | 30 001, 10 000 |
| Store size | 14.0 MB | 9.4 MB | 69.3 MB | 48.0 MB |
| `import` | 1 570 ms | 1 795 ms | 3 689 ms | 6 462 ms |
| `open_context` | 245 ms | 872 ms | 489 ms | 1 648 ms |
| `active_set` (the cost of the protocol) | 0.2 ms | 1.8 ms | 0.1 ms | 0.3 ms |
| `get` of one artifact | 0.4 ms | 13.8 ms | 0.1 ms | 28.2 ms |
| `list_items`, limit 100 | 12.3 ms | 35.0 ms | 46.3 ms | 91.9 ms |
| `search_text` `amber harbor`, limit 100 | 11.3 ms | 333 ms | 44.0 ms | 1 002 ms |

Other processes ran on the machine during the run. In an earlier run of the same commands, some times were different by a factor of up to 2, for example the Go `import` of 10 000 records. Use the times to compare orders of size, not small differences.

## Notes

- Size: the browser store is about two thirds of the Go store. The payload bytes are most of each store. In the Go store of 2 000 records, the table `payloads` is about 9.4 MB of 14.0 MB. The rest of each store is the descriptors, the references and the FTS5 index.
- Import: the two readers have the same order of time.
- Reads: the browser reader is slower. A call in a read context reads the members of the context from SQLite at each call, so the time of `get` grows with the size of the context. `search_text` uses the FTS5 index only to remove candidates. Then it scans the bytes of each candidate in JavaScript. A cache of the members of an open context is a possible change. It is not in this release.
- The times of the browser include the cost of the protocol, which is more for Chrome. An application that calls the reader in the page has no pipe and no DevTools call, but it has the message to the Worker.
