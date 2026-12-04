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
| `import` | 315 ms | 565 ms | 1 625 ms | 2 867 ms |
| `open_context` | 48 ms | 214 ms | 247 ms | 1 127 ms |
| `active_set` (the cost of the protocol) | 0.0 ms | 0.2 ms | 0.0 ms | 0.2 ms |
| `get` of one artifact | 0.1 ms | 0.2 ms | 0.1 ms | 0.2 ms |
| `list_items`, limit 100 | 3.2 ms | 4.0 ms | 20.1 ms | 24.5 ms |
| `search_text` `amber harbor`, limit 100 | 3.6 ms | 104 ms | 19.9 ms | 565 ms |

Other processes ran on the machine during the runs. Between runs of the same commands, some times were different by a factor of up to 3, for example the Go `import`. Use the times to compare orders of size, not small differences.

## Notes

- Size: the browser store is about two thirds of the Go store. The payload bytes are most of each store. In the Go store of 2 000 records, the table `payloads` is about 9.4 MB of 14.0 MB. The rest of each store is the descriptors, the references and the FTS5 index.
- Import: the two readers have the same order of time.
- Reads: the reader reads the members of a read context one time, at the first call in the context (#267). Thus `get` and `list_items` have the same order of time as the Go reader, and the time of `get` does not grow with the size of the context. Before this change, `get` took 13.8 ms for 2 000 records and 28.2 ms for 10 000 records.
- `search_text` is slower than in the Go reader. At each call, it reads the descriptor of each member of the context, it computes the closure of each root snapshot, and it reads the bytes of each text artifact to find absent bytes (CRD-TXT-5). The FTS5 index only removes candidates before the scan of the words.
- The times of the browser include the cost of the protocol, which is more for Chrome. An application that calls the reader in the page has no pipe and no DevTools call, but it has the message to the Worker.
