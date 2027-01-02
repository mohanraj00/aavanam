# Read a bundle in a web browser

This page describes the browser reader in [`reference/browser/`](../../reference/browser/README.md). The reader is a device store of [document 11](../contracts/11-bundles-and-closure.md) for a web page. It imports a bundle, keeps it on the origin private file system (OPFS) and reads it with no network call. The size and speed note is in [`reference/browser/bench/README.md`](../../reference/browser/bench/README.md).

## Problem

The device store of [document 21](../contracts/21-device-stores.md) is SQLite with FTS5. The Go device package uses a SQLite driver that has no target for a web browser. A web application that installs for offline use needs the same import checks and the same read contract as a phone or a desktop.

## What the reader does

The reader is a set of JavaScript modules. Its only dependency is the official SQLite WebAssembly build of sqlite.org, with FTS5. The file `reference/browser/sqlite-wasm.json` pins the version and the SHA-256 digest of the build. `reference/browser/fetch_sqlite.mjs` downloads the build and checks the digest. The repository has no copy of the build.

The reader has these operations:

- `import`, of a bundle and of a raw bundle, with each check of a device store (BUN-IMP, BUN-RAW, BUN-DLT, BUN-UPD);
- `declare_statement_root` and `rotate_statement_keys`, if the store declares the profile `aavanam/signed-bundle/v1` (document 26);
- `activate_set` and `active_set` (BUN-SET);
- `gc_collect`, with the retained roots of BUN-RMV-4;
- `open_context` and `close_context` (document 08);
- `get`, `read`, `search_text`, `list_items` and `query_data` (documents 09 and 20).

`put`, `create_snapshot`, `create_candidate` and `publish` give `read_only_store` (BUN-IMP-6). Each other operation gives `unsupported_operation`, for example the locks, `export` and `evidence`.

One origin can keep more than one store. The application gives the name of each store, for example one store for each person on a shared browser. `remove(name)` closes the store and removes its files. No file of a removed store stays in OPFS.

## The difference from the device store of document 21

A device store of document 21 has a local output store: a second SQLite file, `output.sqlite`, that keeps the locks and the local catalog of the application (BUN-IMP-7, DEV-LAY-1). The browser reader has no local output store. Thus:

- It does not declare the layout profile `aavanam/device-sqlite/v1`. Its SQLite file has a schema of its own, and a Go device store cannot open it. Do not copy a store file between the browser and a different device reader. Copy the bundle.
- A call on the local output store is not available. Rules 2 and 5 of BUN-RMV-4, and the part of rule 3 for the local output store, give no retained root.
- It has no locks (`execution_inputs`, `build_inputs`), no `export` and no `evidence`.

The file `reference/browser/passing.txt` lists the conformance vectors that the reader passes. The CI job `browser` runs them in headless Chrome. The vectors that are not in the list need one of the items above, or read-only mode.

The vectors `migration/device-read-only-*` and `migration/output-read-only-*` are not in the list. Each one opens the stored form of an earlier release, the two SQLite files of DEV-LAY-1, in read-only mode (BUN-RO-1, DEV-RO-1). The browser reader has no such stored form, so its conformance driver gives `restored: false` for `restore`. Thus the store cannot get to read-only mode, and these vectors cannot run.

## Encryption

The reader does not encrypt a device store. On a browser that more than one person uses, keep the device stores of different people apart by other means, for example a separate browser profile for each person.

A user store (document 28) has a sealed form, which encrypts its content with a key of the application. The [README of the reader](../../reference/browser/README.md#the-sealed-form) gives the sources of the key, and what the form stops and does not stop. It also gives [the encrypted backup and the move to a different device](../../reference/browser/README.md#the-backup-and-the-move-to-a-different-device).

The reader keeps the SQLite file with `secure_delete` on, so a deleted row leaves no bytes in a free page of the file. OPFS can keep removed bytes on the disk until the browser uses the space again. The browser controls this.

## Procedure

1. Download the SQLite WebAssembly build and check it:

   ```sh
   node reference/browser/fetch_sqlite.mjs "$TMPDIR/sqlite-wasm"
   ```

   The command prints the folder of the build. Serve the folder `jswasm` of the build with the application.

2. Serve the page from a secure context, for example `https://` or `http://127.0.0.1`. OPFS is available only in a secure context.

3. Start the reader and open a named store:

   ```js
   import { Reader } from './reference/browser/src/reader.mjs';

   const reader = await Reader.start({ sqlite: '/sqlite/jswasm/sqlite3.mjs' });
   await reader.open('person-a', { profiles: ['aavanam/signed-bundle/v1'] });
   ```

   One tab at a time can open a store. A second open of the same store fails.

4. Get the bytes of the bundle and import them. The reader makes no network call, so the application gets the bytes:

   ```js
   const imported = await reader.call('person-a', 'import', rawBundleBytes);
   ```

   If the status is not `ok`, the store does not change (STS-ENV-4). Each reason names the check that failed.

5. Optional: select the roots that the application reads with `activate_set` (BUN-SET). The active set stays after a restart of the application.

6. Open a read context and read:

   ```js
   const context = await reader.call('person-a', 'open_context', { roots: [snapshotRef] });
   const found = await reader.call('person-a', 'search_text', { context: context.context, query: 'river' });
   await reader.call('person-a', 'close_context', { context: context.context });
   ```

7. After an update, remove the content that no retained root reaches:

   ```js
   const collected = await reader.call('person-a', 'gc_collect', { roots: [newSnapshotRef] });
   ```

   With no `roots`, the retained roots are the roots of each `ok` import. The roots of the active set and the members of each open read context are also retained (BUN-RMV-4). The result names each removed object and each removed payload digest (LIF-GC-6).

8. Close the store, or remove it with its files:

   ```js
   await reader.close('person-a');
   await reader.remove('person-b');
   ```

## Example

A library catalog web application installs for offline use. Each night, it gets the newest catalog bundle as a raw bundle, imports it, and activates the new snapshot. It calls `gc_collect` with the new snapshot as the only root, so the store keeps only the newest catalog. A reader of the page finds the books that match `river` with `search_text`, with no network.

## Tests

```sh
node reference/browser/test/unit.mjs
AAVANAM_SQLITE_DIR=<folder> node reference/browser/test/stores.mjs
AAVANAM_SQLITE_DIR=<folder> AAVANAM_WRITER=reference \
  AAVANAM_DEVICE_BIN="node reference/browser/test/browser_driver.mjs" \
  python3 -B conformance/runner.py --adapter backend_adapter:BackendAdapter --expect reference/browser/passing.txt
```

`test/stores.mjs` opens two named stores in one origin, removes one and checks that the other store is complete and that no file of the removed store stays.
