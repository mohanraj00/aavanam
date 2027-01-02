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

The vectors `migration/device-read-only-*` and `migration/output-read-only-*` are not in the list. Each one opens a device store from the stored form of an earlier release, the two SQLite files of DEV-LAY-1, in read-only mode (DEV-RO-1). The reader has no such stored form, so its driver gives `restored: false` for `restore`, and the store cannot get to read-only mode. The vector `migration/device-search-word-rule` is also not in the list, because it needs a read context that the earlier release opened (MIG-VER-6).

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

### The sealed form

With the option `key`, the store encrypts each content before SQLite gets it (USR-SEA-1 to USR-SEA-9). The content is the type and the value of a record, the type and the input of an intent, and the type and the decision of a receipt. The cipher is the AES-256-GCM of Web Crypto.

```js
await reader.open('user-b', { profiles: ['aavanam/user-store/v1'], key }); // a Uint8Array of 32 bytes
await reader.changeKey('user-b', nextKey);
await reader.close('user-b'); // each later call on the store fails until an open gets the key
```

- The first `open` of a name selects the form, plain or sealed, and the form does not change. Each later `open` of a sealed store needs the key.
- If the key does not agree with the store, the promise rejects with an error that has the `name` `KeyRefused`, and the store does not change. An option `key` that is not a `Uint8Array` of 32 bytes, for example `undefined`, gives the same error. Thus a key that the application failed to make never gives a plain store.
- Make the key with a secure random source, or derive it from a strong secret. Use a different key for each store (USR-SEA-3).
- The store makes its own data key, and keeps it only in a form that the key of the application protects. `changeKey` protects the same data key with a different key. A person who has the earlier key and an earlier copy of the files can still open the content, also content that the store seals later. If a different person can have the earlier key, a change of the key is not sufficient. Then restore a [backup](#the-backup-and-the-move-to-a-different-device) into a new store with a new key.
- One data key makes at most 4294967296 seals. Then an intent and a commit give `seal_limit`, and reads continue.
- Close the store when the application locks, for example after a time in the background. A close waits for the calls before it.

**The source of the key.** The reader does not ask for a check of the user, and it does not store the key. An application can use one of these sources:

- A passkey with the PRF extension and user verification. Derive the 32 bytes from the output of the extension, for example with HKDF and a different `info` for each store.
- A strong secret that the user types at each unlock, with a slow function for the derivation of keys and a random salt. A file of the store permits an offline test of a weak secret.

A Web Crypto key that is not extractable and that the application keeps in IndexedDB is not a protection on a shared browser: the raw key can be in the files of the browser profile, and a copy of the profile can use it.

**What it stops.** A person who has only the files of the store cannot read the content. A changed content, and a content that moved to a different row or a different store, give `storage_error` and no byte of the content.

**What it does not stop** (USR-SEA-2, USR-SEA-8):

- A script in the origin, an extension with access to the page, or malware can read the content while the store is open, and it can take the key.
- A person who has the files can read the keys, the links, the states, the numbers, the sizes and the times. Do not put content about a person in a key or in a request key.
- It does not show that the files are the newest copy. It does not find a deleted row, a changed state or a changed counter.
- A person who can write to the files can remove a link. An erase then does not select the content behind this link, and its result is still `ok`.
- If two stores have one key, a person who can write to the files can put the file of one store in the place of the other, and the open does not find it.
- After a close, JavaScript gives no guarantee that the memory of the process has no copy of the key or of the content.

No person with knowledge of cryptography outside this project examined the form yet.

### The backup and the move to a different device

`user_export` gives one encrypted file with the state of a user store, plain or sealed. `user_restore` writes it into a new user store (USR-BAK-1 to USR-BAK-15). The format is the same in each implementation, so a file can move between a browser and the Go device module.

```js
const out = await reader.call('user-b', 'user_export', { key: backupKey }); // the base64 text of 32 bytes
// Keep out.items[0].file, and next to it out.store_id, out.generation and out.sequence.
await reader.open('user-c', { profiles: ['aavanam/user-store/v1'], key: newStoreKey });
const back = await reader.call('user-c', 'user_restore', {
  key: backupKey, file: out.items[0].file, expected_store_id: out.store_id,
  erase_list: [], // each erase after the backup, with the store ID (USR-BAK-6)
  newest_generation: out.generation.number,
});
await reader.call('user-b', 'user_supersede', { store_id: back.store_id, generation: back.generation });
```

- The key of a backup is not the key of a sealed store (USR-BAK-13). With no key, no person can restore the file.
- The application keeps the erase entries of `user_erases` outside the store. A restore with an incomplete list can give an erased value back (USR-BAK-10).
- A restore into a sealed store makes a new data key. The result has the intents that are open.
- After `user_supersede` with a newer generation, the first store is read only, also after a new `open` (USR-WRT-7). An earlier release of the reader does not open such a store.
- A wrong key and a changed file give `backup_refused`, and the store does not change.
- The Worker and the page keep the full file in memory, and the base64 text is larger than the file. Keep the store of a browser much smaller than the limit of 256 MiB (USR-BAK-4), and do a test on the smallest device. These are the measurements of Chromium 159 on one container with Linux and 4 cores, from a sealed store to a different one. There is one run for each row, and the memory is the peak of the renderer process:

| Body | Records | Export | Peak of the export | Restore | Peak of the restore |
|---|---|---|---|---|---|
| 25 MB | 16 384, of 1 KiB | 2.3 s | 0.5 GB | 3.0 s | 0.8 GB |
| 101 MB | 1 152, of 64 KiB | 5.1 s | 1.1 GB | 5.2 s | 1.9 GB |
| 255 MB | 2 914, of 64 KiB | 12.4 s | 1.6 GB | 13.8 s | 4.3 GB |

The cipher of the file has standard parts, but it is not a standard mode. No person with knowledge of cryptography outside this project examined it. Such a review is necessary before an application uses it for real data.

## Security

- Each bundle comes from a source that the application does not control. The reader applies each check of the device store before a write. It parses each JSON text with its own parser. Each object that it makes has no prototype, so a key such as `__proto__` is a plain member.
- The Web Crypto API does each Ed25519 signature check (`crypto.subtle.verify`). The reader does the public key check of SGN-SIG-3 itself, with the steps of `ValidPublicKey` in `backend/signature/signature.go`, and it refuses an `S` that is not less than `L` before the Web Crypto check. The store is synchronous, so a call with a signature check runs again after the Web Crypto step (`Store.prototype.callChecked`). The store does not change in the first run.
- The reader does not encrypt a device store. Only a user store has a sealed form. On a shared browser, keep the device stores of different people apart by other means.
- The reader keeps the SQLite file with `secure_delete` on, so a deleted row leaves no bytes in a free page. OPFS can keep removed bytes on the disk until the browser reuses the space. The browser controls this.

## Files

| File | Use |
|---|---|
| `src/reader.mjs` | The page API: one Worker and one promise for each call |
| `src/worker.mjs`, `src/opfs.mjs` | The Worker, and the named stores on OPFS (VFS `opfs-sahpool`) |
| `src/store.mjs`, `src/imports.mjs`, `src/reads.mjs` | The device store: contexts, import and reads |
| `src/signed.mjs`, `src/activeset.mjs` | The signed bundle profile (trust state, statement checks) and the active set |
| `src/user.mjs` | The user store (document 28) |
| `src/userform.mjs` | The reason codes of a user store and the form of its requests |
| `src/userbackup.mjs` | The backup file, the erase list and the restore of a user store |
| `src/userseal.mjs` | The sealed form of a user store: its exact bytes and its cipher |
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

`test/node_driver.mjs` runs the same store logic on `node:sqlite` in memory, with no browser. It is for fast local runs. The environment value `AAVANAM_USER_FORM=sealed` gives the user store of the two drivers the sealed form. Set `CHROME_BIN` if Chrome is not at a usual path.
