# Bundle server

This example moves a bundle from a catalog server to a reader laptop through a server that the reader does not trust, for example a download mirror or a cache. The reader imports the bundle only after two checks:

1. The SHA-256 digest of the bundle bytes is the digest in the path.
2. The device store checks the signed root statement of the bundle (document 26). The client imports only into a store with a root key, and only a bundle with a statement.

The example uses the Python standard library and the `aavanam` package only. It has three parts:

| File | Runs on | Task |
|---|---|---|
| [publish.py](publish.py) | The catalog server | Exports a bundle of the collection `catalog`, signs its root statement, and writes the files to a mirror folder. It also writes the root key and the key set to a separate folder |
| [server.py](server.py) | The mirror | Serves the files of the mirror folder by digest. It holds no signing key, and it checks no file |
| [client.py](client.py) | The reader laptop | Gets the newest bundle of a feed, checks its digest, and imports it into a device store with its statement |

## The paths of the server

| Path | Body |
|---|---|
| `GET /index.json` | A JSON object `{"format": "example-bundle-index/v1", "feeds": {<feed>: "sha256:<hex>"}}`. It gives the newest bundle digest of each feed |
| `GET /bundles/sha256/<hex>` | The bytes of one bundle (BUN-MAN-1), with no `statement` field |
| `GET /statements/sha256/<hex>` | The signed root statement (SGN-STM-1) of the bundle with that digest |

A different path, or a file that is not in the folder, gets 404.

## The steps of the client

`client.py fetch` does these steps. If a step fails, the client does not import, so the store does not change. It prints one JSON line with the typed reason and exits with status 1.

1. It reads the index and finds the digest of the feed.
2. It gets the bundle bytes and checks their SHA-256 digest against the digest in the path.
3. It gets the statement. If the server has no statement (404), the client refuses the bundle (`statement_required`).
4. It checks that the device store has a root key (`trust_root_absent`). A store with no root key imports a bundle with no check of its source (SGN-IMP-2, rule 1), so the client does not use it. The client does not make a new store.
5. It calls `import` on the device store with the bundle and its statement. The store does the checks of SGN-IMP-2 before it reads a descriptor (SGN-IMP-3):
   1. A store with a root key refuses a bundle with no statement (`statement_required`).
   2. The key of the statement must be a signing key of the key set of the store (`compromised_key`, `unknown_key`).
   3. The signature must pass the check of SGN-SIG-2 (`signature_invalid`).
   4. The roots, the base, the filter and the withheld digests of the bundle must be those of the statement (`statement_mismatch`).
6. The client refuses a body above `--max-bytes` (default 64 MiB) and a response that is not complete after `--timeout` seconds (default 60). The time limit is for the full response, so a server that sends one byte at a time cannot keep the client. The client follows no redirect.

The index tells the client which bundle is the newest, but the client does not trust it. A changed index can point to an earlier bundle. That bundle imports again if its key is in the key set, because a statement has no end of life (SGN-STM-4). The application reads the `time` of the statement to select the roots that it uses.

## Typed reasons

| Reason | By | Meaning |
|---|---|---|
| `fetch_failed` | Client | The server did not give a full 200 response, or it gave a redirect |
| `timeout` | Client | The response was not complete in the time limit |
| `too_large` | Client | A body is larger than the size limit |
| `index_invalid` | Client | The index is not a JSON object of the form above, or the digest of the feed does not have the form `sha256:<64 lowercase hex>` |
| `feed_unknown` | Client | The index has no entry for the feed |
| `digest_mismatch` | Client | The SHA-256 digest of the bundle bytes is not the digest in the path |
| `bundle_invalid` | Client | The bundle is not a JSON object, or it has a `statement` field. An export gives no statement (SGN-STM-3) |
| `statement_invalid` | Client | The statement is not JSON |
| `statement_required` | Client | The server has no statement for the bundle |
| `trust_root_absent` | Client | The device store does not exist, or it has no root key. Run `client.py trust` first |
| A reason code of the store | Store | The store refused the import. For example `statement_required`, `signature_invalid` or `statement_mismatch` (SGN-PRF-2). The client prints the first reason |

The client refuses JSON with a duplicate key, because two JSON readers can read two different values for it.

## Run it

You need Python 3.14 or later. Run the commands from the root of the repository, in a new terminal for the server.

1. Export and sign the bundle. The command writes the mirror folder and the keys folder:

   ```bash
   PYTHONPATH=src python3 examples/bundle_server/publish.py --folder /tmp/mirror --keys /tmp/keys
   ```

   ```text
   published catalog sha256:ab77a88047223144a4f127070d8316d9a0c1383772baf194267b770cfd10c9d0 roots sha256:b33bf5609a81fa6666defa7512e071f429f8adfe633daa803d351029992db13c
   ```

2. Start the server:

   ```bash
   python3 examples/bundle_server/server.py --folder /tmp/mirror --port 8080
   ```

   ```text
   serving http://127.0.0.1:8080
   ```

3. Give the device store its root key and the key set. The reader gets these two files through a channel that it trusts, not from the mirror:

   ```bash
   PYTHONPATH=src python3 examples/bundle_server/client.py trust --store /tmp/device.sqlite --root-key /tmp/keys/root.key --key-set /tmp/keys/keyset.json
   ```

   ```text
   {"declare_statement_root": "ok", "rotate_statement_keys": "ok"}
   ```

4. Get and import the newest bundle of the feed `catalog`:

   ```bash
   PYTHONPATH=src python3 examples/bundle_server/client.py fetch --server http://127.0.0.1:8080 --feed catalog --store /tmp/device.sqlite
   ```

   ```text
   {"bundle": "sha256:ab77a88047223144a4f127070d8316d9a0c1383772baf194267b770cfd10c9d0", "feed": "catalog", "objects": 10, "roots": ["sha256:b33bf5609a81fa6666defa7512e071f429f8adfe633daa803d351029992db13c"], "status": "ok"}
   ```

If the mirror changes one byte of the bundle, the digest check fails, and the store does not change:

```text
{"bundle": "sha256:ab77a88047223144a4f127070d8316d9a0c1383772baf194267b770cfd10c9d0", "by": "client", "feed": "catalog", "reason": "digest_mismatch", "status": "refused"}
```

If the mirror changes a root, writes the bundle under the digest of its new bytes and changes the index, the digest check passes. The statement check of the store fails, and the store does not change:

```text
{"bundle": "sha256:<the digest of the changed bytes>", "by": "store", "feed": "catalog", "reason": "statement_mismatch", "status": "refused"}
```

## The keys

`publish.py` signs with the test keys of [conformance/signer.py](../../conformance/signer.py). Their seeds are a function of their names, so they are not secrets. A real release uses its own signing tool and a secret key. The store only checks signatures: it does not sign, and it keeps no private key. The distribution of the keys, a content delivery network, a schedule of updates and a resume of a partial download are outside this example.

## Test

[tests/test_bundle_server.py](../../tests/test_bundle_server.py) starts the server on a local port with a fixture mirror and a fixture key set from `publish.py`. It runs the client against a device store and checks these cases:

- A correct bundle and statement import, and the store has the new roots.
- A changed byte fails the digest check, and the store does not change.
- Changed roots with a correct digest fail the statement check, and the store does not change.
- A missing statement fails. The store also refuses the bundle, because it has a root key and requires a statement for each `import`.
- A store that does not exist, or a store with no root key, is refused, and the client makes no store.
- A statement with changed roots fails the signature check.
- A body above the size limit is refused, and a slow response is refused after the time limit.
- An index of a different form, or with no entry for the feed, is refused.

The suite job of CI runs it with the other tests of the reference implementation (`python3 -B -m unittest discover -s tests`).
