# Browser reader

This folder has a reference reader of the device store for a web browser. It is a set of JavaScript modules with no dependency other than the official SQLite WebAssembly build of sqlite.org, with FTS5. It keeps each store on the origin private file system (OPFS).

## Scope

The reader is a device store of document 11 with no local output store (BUN-IMP-5). It has these operations:

- `import`, of a bundle and of a raw bundle (BUN-IMP, BUN-RAW, BUN-DLT), with the checks of the device store;
- `declare_statement_root` and `rotate_statement_keys` (document 26, profile `aavanam/signed-bundle/v1`);
- `activate_set` and `active_set` (BUN-SET), with the requirement check of SGN-SET-3;
- `gc_collect`, with the retained roots of BUN-RMV-4 (rules 1, 3 and 4: the reader has no local output store);
- `open_context` and `close_context` (document 08), with `layer` when the store declares the layer profile (document 23);
- `get`, `read`, `search_text`, `list_items` and `query_data` (documents 09 and 20);
- `semantic_search` when the store declares `aavanam/semantic-index/v1` (document 24).

`put`, `create_snapshot`, `create_candidate` and `publish` give `read_only_store` (BUN-IMP-6). Each other operation of the base profile gives `unsupported_operation`: for example the locks, `export` and `evidence`. A device store has one local output store, so the reader is not a complete device store. It does not declare the layout profile `aavanam/device-sqlite/v1` (DEV-LAY-1).

The folder also has a user store of document 28, the profile `aavanam/user-store/v1`. It is a separate store with a separate file and separate operations (see [User stores](#user-stores)).

The file `passing.txt` names the conformance vectors that the reader passes. The browser job of CI runs them in headless Chrome. Each listed vector has a step on the device store or on the user store.

The vectors `migration/device-read-only-*` and `migration/output-read-only-*` are not in the list. Each one opens a device store from the stored form of an earlier release, the two SQLite files of DEV-LAY-1, in read-only mode (DEV-RO-1). The reader has no such stored form, so its driver gives `restored: false` for `restore`, and the store cannot get to read-only mode.

The guide [docs/how-to/read-in-a-browser.md](../../docs/how-to/read-in-a-browser.md) gives the procedure. The size and speed note is in [bench/README.md](bench/README.md).

## Retrieval indexes

- Declare the retrieval index profile when you open the store. Import an index with its snapshot. Use the index as an `open_context` root, or declare both the retrieval index and layer profiles and name it in `indexes` with `layer`. Each named index must refer to the base snapshot. The search can give kept base units. Replaced units and units that only the layer has give no item.
- For `aavanam/hashed-terms/v1`, send `query` with 1 to 1024 Unicode scalar values and 1 to 32 words. A descriptor can set 1 to 65536 buckets. For `aavanam/supplied-vectors/v1`, send `vector` with 1 to 4096 signed integers from -128 to 127. The length must equal the dimensions of the index. Send `model` with the exact digest or version text from the descriptor. Model text has 1 to 256 Unicode scalar values.
- Each import checks the descriptor and the record form of the supplied vectors. The descriptor limit and binary record form are in IDX-VEC-2 to IDX-VEC-4. If the bytes are withheld and absent, the search checks the form when the bytes become available.
- A search accepts `filter`, `offset` and `limit`. Scores sort highest first. For equal scores, the reader sorts by logical ID, with units without a logical ID last, then by reference. The result gives locations and scores.
- An open context retains each member for `gc_collect`, including each named index. GC follows the references from each retained root and keeps its payload bytes. This closure can include base units that the layer replaces. The read view stays the same. A closed or expired context gives no retained roots (CTX-LIF-6, BUN-RMV-4).

## Use

Run the reader in a page of a secure context, for example `https://` or `http://127.0.0.1`. Serve the folder of the SQLite WebAssembly build with the application.

```js
import { Reader } from './reference/browser/src/reader.mjs';

const reader = await Reader.start({ sqlite: '/sqlite/jswasm/sqlite3.mjs' });
await reader.open('person-a', { profiles: ['aavanam/signed-bundle/v1'] });
await reader.call('person-a', 'import', rawBundleBytes);
const context = await reader.call('person-a', 'open_context', { roots: [snapshotRef] });
const found = await reader.call('person-a', 'search_text', { context: context.context, query: 'river' });
await reader.close('person-a');
await reader.remove('person-b');
```

- A store name is 1 to 64 characters of `a` to `z`, `0` to `9`, `-` and `_`. The application gives the name, for example one store for each person on a shared browser.
- `remove(name)` closes the store, and removes its files and its folder. No file of the store stays in OPFS.
- One tab at a time can open a store. A second open of the same store fails.
- The reader makes no network call, and it has no signing key. The application gets the bytes of each bundle and gives them to `call`.

## User stores

`open` with the profile `aavanam/user-store/v1` opens a named user store in place of a device store:

```js
await reader.open('user-a', { profiles: ['aavanam/user-store/v1'] });
const { grant } = await reader.call('user-a', 'user_acquire', { life: 60 });
await reader.call('user-a', 'user_commit', {
  grant, request: 'req-1', intent: 'none', type: 'sample/decision/v1', decision: '', sources: [], erases: [],
  writes: [{ key: 'home-branch', expected: 0, type: 'sample/text/v1', value: btoa('north'), sources: [] }],
});
```

- The first `open` of a name makes the store with its role, and the role does not change. An `open` of the same name with a different role fails.
- A user store declares no other profile (USR-PRF-1).
- One tab at a time can open the store, as for a device store. Thus a second tab cannot add an intent at the same time. A grant stays in the store after the tab closes: it ends at its release or at the end of its life (USR-WRT-5).
- An erase removes the content from the SQLite file. The browser controls the storage below OPFS, so the reader makes no claim for a copy that the browser or the disk keeps (USR-ERS-9).
- The reader does not encrypt the store. `open` has the option `key` for a sealed form (#367). This version refuses each key, so a call with a key never gives a plain store.

## Security

- Each bundle comes from a source that the application does not control. The reader applies each check of the device store before a write. It parses each JSON text with its own parser. Each object that it makes has no prototype, so a key such as `__proto__` is a plain member.
- The Web Crypto API does each Ed25519 signature check (`crypto.subtle.verify`). The reader does the public key check of SGN-SIG-3 itself, with the steps of `ValidPublicKey` in `backend/signature/signature.go`, and it refuses an `S` that is not less than `L` before the Web Crypto check. The store is synchronous, so a call with a signature check runs again after the Web Crypto step (`Store.prototype.callChecked`). The store does not change in the first run.
- The reader does not encrypt a store. On a shared browser, the application must encrypt each store at rest, or keep the stores of different people apart by other means.
- The reader keeps the SQLite file with `secure_delete` on, so a deleted row leaves no bytes in a free page. OPFS can keep removed bytes on the disk until the browser reuses the space. The browser controls this.

## Files

| File | Use |
|---|---|
| `src/reader.mjs` | The page API: one Worker and one promise for each call |
| `src/worker.mjs`, `src/opfs.mjs` | The Worker, and the named stores on OPFS (VFS `opfs-sahpool`) |
| `src/store.mjs`, `src/imports.mjs`, `src/reads.mjs` | The device store: contexts, import and reads |
| `src/signed.mjs`, `src/activeset.mjs` | The signed bundle profile (trust state, statement checks) and the active set |
| `src/user.mjs` | The user store (document 28) |
| `src/gc.mjs` | `gc_collect` of a device store with no local output store |
| `src/jsontext.mjs`, `src/sha.mjs`, `src/ed25519.mjs` | JSON form checks and the canonical form, SHA-256, and the Ed25519 check |
| `src/descriptors.mjs`, `src/kinds.mjs`, `src/common.mjs` | The descriptor checks, the kind table, envelopes and request checks |
| `sqlite-wasm.json`, `fetch_sqlite.mjs` | The pinned SQLite WebAssembly build, and its download with the SHA-256 check |
| `test/` | The conformance drivers, the test page and the test of the named stores |
| `bench/` | The size and speed note, with its bundle generator and its bench script |

## Tests

```sh
node reference/browser/fetch_sqlite.mjs "$TMPDIR/sqlite-wasm"        # prints the value of AAVANAM_SQLITE_DIR
node reference/browser/test/unit.mjs
AAVANAM_SQLITE_DIR=<folder> node reference/browser/test/stores.mjs
AAVANAM_SQLITE_DIR=<folder> AAVANAM_WRITER=reference \
  AAVANAM_DEVICE_BIN="node reference/browser/test/browser_driver.mjs" \
  python3 -B conformance/runner.py --adapter backend_adapter:BackendAdapter --expect reference/browser/passing.txt
```

`test/node_driver.mjs` runs the same store logic on `node:sqlite` in memory, with no browser. It is for fast local runs. Set `CHROME_BIN` if Chrome is not at a usual path.
