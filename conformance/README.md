# Conformance vectors

A vector is a JSON file that tests one behavior of the store. It cites the clauses that give the expected outcome. The runner sends the calls of a vector to an implementation through an adapter, and compares each result with its expected envelope.

The vectors have authority over the claims (constitution). An expected outcome comes from the spec, a fixture definition or a planted fault. It never comes from an implementation run.

## Run

```sh
python3 -B tools/check_spec.py
python3 -B -m unittest discover -s conformance
python3 -B conformance/runner.py --adapter null_adapter:NullAdapter
python3 -B conformance/runner.py --adapter store_adapter:StoreAdapter
```

- `check_spec.py` checks each vector against the spec tables. It does not run an implementation.
- The unit tests check the runner.
- The runner prints `PASS` or `FAIL` for each vector. Before the first call, the runner runs the checks of `check_spec.py`. If the spec or a vector has a problem, the runner calls no vector. It exits with 0 if all vectors pass, 1 if a vector fails, and 2 if the spec or a vector has a problem.

The null implementation returns `unsupported` for each call. It must fail. It passes only the vectors that expect `unsupported` at each step.

With `--expect FILE`, the runner reads a list of vector IDs from the file, one ID for each line. The option can occur more than one time, and an ID can be in only one list. An empty line and a line that starts with `#` are not IDs. Each listed vector must pass: the runner prints `PASS` or `FAIL` for it, and it exits with 1 if a listed vector fails. A vector that is not in the list can fail, and the runner prints nothing for it. If such a vector passes, the runner prints `UNLISTED` and its ID, so that the author adds it to the list. The exit status does not change. An ID that is not a vector, or an ID that is in the lists two times, gives exit 2. An adapter that does not start also gives exit 2.

The reference implementation (`src/aavanam/`) must pass all vectors. `store_adapter.py` gives each vector a new store in memory. If you set `AAVANAM_DEBUG=1`, the store raises an internal error in place of `storage_error`.

## Go drivers

`backend_adapter.py` connects the runner to the two Go drivers. The writer store is `aavanam-conform` in `backend/`. The device store and its local output store are `aavanam-device` in `reference/`. For a vector of the user store profile, one driver has the store `user` in their place: `aavanam-conform` if the run has it, and if not `aavanam-device`. The lists of the vectors that pass are in `backend/conformance/` and `reference/conformance/`. The file `pending-go.txt` names the vectors that one of the Go drivers does not pass or that do not apply to it, with the reason. `tools/check_project.py` requires each vector in the lists of each Go driver or in this file. The [Makefile](../Makefile) has the commands:

```sh
make check-backend-mem   # the storage in memory: passing-mem-core.txt and passing-mem-read.txt
make check-backend-pg    # PostgreSQL: passing.txt. It needs AAVANAM_PG_DSN
make check-null-driver   # the null storage must fail
make check-device        # the device store: reference/conformance/passing.txt
```

| Variable | Value |
|---|---|
| `AAVANAM_WRITER` | `backend` (the default) or `reference`, the Python store in `src/` |
| `AAVANAM_DEVICE` | `go` (the default) or `reference` |
| `AAVANAM_READ_HTTP` | `0` sends each call of the writer store to the input of the driver. If not, a call that does not write content goes to the network read binding of the driver (document 22), if the driver has one |
| `AAVANAM_CONFORM_BIN`, `AAVANAM_DEVICE_BIN` | The command of each driver. If one is not set, the adapter builds the driver with `go build` |
| `AAVANAM_STORAGE` | The driver `aavanam-conform` reads it: `pg` (the default), `mem` or `null`. The storage `null` refuses each call, and it must fail |
| `AAVANAM_PG_DSN` | The driver `aavanam-conform` reads it for the storage `pg` |

A driver reads one JSON object for each line on its input, and writes one JSON object for each line on its output. Its first line is `{"ready": true}`, with `read_url` if it has a read binding. The package `backend/conformance` has the Go side of this protocol.

| Line to the driver | Reply |
|---|---|
| `{"cmd": "reset"}` | `{"ok": true}`. Each store is empty, and it has no policy, gate or section |
| `{"cmd": "call", "store", "op", "request"}` | `{"result": <envelope>}` |
| `{"cmd": "call", "store", "op": "import", "raw"}` | `{"result": <envelope>}`. `raw` is the base64 text of a raw bundle, which goes to `import` in place of a request (BUN-RAW-4). The base64 text is a part of this test protocol only |
| `{"cmd": "raw_bundle", "bundle"}` | `{"raw": <base64 text>}`, the raw form that the driver makes from the bundle (BUN-RAW-3) |
| `{"cmd": "fingerprint", "store"}` | `{"fingerprint": <text>}` |
| `{"cmd": "accept", "policy"}` | `{"ok": true}` |
| `{"cmd": "gate", "collection"}` | `{"ok": true}` |
| `{"cmd": "require_heads", "collection", "names"}` | `{"ok": true}`. The driver declares the names in each of its stores (PUB-REQ-1) |
| `{"cmd": "section", "collection", "section"}` | `{"ok": true}`. Only the writer driver gets this line |
| `{"cmd": "restore", "path"}` | `{"restored": true}` or `{"restored": false}`. With `true`, each store of the driver is the store of the stored form at `path`, which an earlier release wrote: a dump file for the storage `pg`, and a folder with the two files of document 21 for the device driver (MIG-VER-1). With `false`, the storage of the driver has no stored form, and no store changes. The storages `mem` and `null` give `false` |
| `{"cmd": "damage", "store", "ref"}` | `{"ok": true}`. The stored descriptor of `ref` has one different byte, and the store has no copy of a descriptor in memory (see `damage` in Vector file) |
| `{"cmd": "clock", "advance"}` | `{"ok": true}`. The clock of each store of the driver moves forward by `advance` seconds (CTX-LIF-2). After `reset`, each store clock is the system clock again |

Before the reply to a `call`, a driver can write `{"validate": {"policy", "candidate", "receipt", "activation", "expected_heads"}}` to ask for the decision of a policy (PUB-RCP-2). The driver gives `expected_heads` only for a candidate with a condition. The adapter answers with `{"accepted": true}`, `{"accepted": true, "heads": {...}}` for a validator that read the heads of a condition (PUB-RCP-5), `{"accepted": false}` or, for a validator that does not answer before its deadline, `{"no_answer": true}` (PUB-RCP-4). A command that the driver cannot do gives `{"error": <text>}`, and the adapter raises an error.

## Vector file

The ID of a vector is its path under `conformance/vectors/`, without `.json`, for example `kinds/put-source-ok`. The folder is the area of the spec. The folder `removal/` holds the vectors of document 06, topic `RMV`. The vectors of `gc_collect` are in `lifecycle/` and `devices/`. The folder `regressions/` holds the vectors for the defects that a pre-build prototype reproduced. Each of them has the provenance type `spike`. The folder `scenarios/` holds the multi-step consumer scenarios (see Scenarios). The folder `locks/` holds the refusals of `build_inputs` and their pair, and the vectors of document 10, topics `CAP` and `CMPL`. The folder `migration/` holds the vectors of document 25. The folder `statements/` holds the vectors of document 26. Each of them has a release store (see Release stores). The folder `identities/` holds the vectors of document 01. The folder `bindings/` holds the vectors of document 05. The folder `lookup/` holds the vectors of document 09. The folder `coverage/` holds the vectors of document 07, topic `COV`. The folder `impact/` holds the vectors of document 12, topic `IMP`. The folder `publication/` holds the vectors of document 13. The folder `contexts/` holds the vectors of document 08, topics `VIW`, `CMP`, `SKW` and `PRJ`. The folder `rendering/` holds the vectors of document 14. The folder `reserved/` holds one vector for each reserved operation of document 16. The folder `devices/` holds the vectors of document 11, topics `CLS`, `UPD`, `DLT`, `RAW` and the store roles of `IMP`, over the three stores. The folder `acceptance/` holds the end-to-end acceptance vectors (see Acceptance). The folder `lifecycle/` holds the vectors of document 17. The folder `discovery/` holds the vectors of document 18. The folder `producer/` holds the vectors of document 19. The folder `redistribution/` holds the vectors of document 11, topic `RED`. The folder `reads/` holds the vectors of document 20. The folder `filters/` holds the vectors of the topic `FLT` of documents 11 and 18. The folder `layers/` holds the vectors of document 23. The folder `retrieval/` holds the vectors of document 24.

| Field | Value |
|---|---|
| `format` | `aavanam-vector/v1` |
| `title` | One sentence that gives the tested behavior |
| `clauses` | The clause IDs that give the expected outcome. Each ID must be defined and not withdrawn |
| `provenance` | An object with `type` and `note`. A `spike` vector also has `source` |
| `profile` | `aavanam/base/v1`. A vector that cites a clause of a profile document has the profile of that document, for example `aavanam/layer/v1` for document 23 |
| `other_profiles` | Optional. If the vector cites clauses of two or more profile documents, the list of the other profiles, with no unknown name and no name two times. The stores of the vector declare `profile` and each of these profiles |
| `fixture` | Optional. The name of a folder in `fixtures/`, or a list of two or more different names (see Scenarios) |
| `release` | Optional. The name of a folder in `fixtures/releases/`, for example `0.6.0` (see Release stores). A vector with `release` has no `fixture`, `acceptance`, `gates` or `sections` of its own |
| `device_read_only` | Optional. If present, it is `true` and the vector has a release store and either the device layout profile or the signed bundle profile (BUN-RO-1, DEV-RO-1) |
| `payloads` | Optional. Named payload bytes (see below) |
| `steps` | A list of calls. Each step has `operation`, `request` and `expect`. A step can also have `as_context`, `as_bundle`, `as_ref`, `as_grant` (see Handles), `fresh_store`, `store`, `lock_store`, `advance_clock` and `damage` (see below) |
| `pair` | The ID of the positive pair. Only a refusal vector has it |
| `acceptance` | Optional. A test acceptance policy (see Acceptance policies) |
| `gates` | Optional. A list of collection names. Before the first step, the runner declares each name as gated (PUB-GAT-1) |
| `required_heads` | Optional. An object from a target collection to a list of one or more other collection names. Before the first step, the runner declares them as the required names of the target collection (PUB-REQ-1) |
| `sections` | Optional. An object from a collection name to a section name. Before the first step, the runner declares each section (PUB-SEC-1) |

The provenance types:

| Type | The expected outcome comes from |
|---|---|
| `spec` | The cited clauses |
| `spike` | A defect that a pre-build prototype reproduced. `note` states the defect. `source` says where it was reproduced. The vector uses neutral data |
| `fault` | A fault that the runner plants, for example a changed digest. `note` names the fault |

A refusal vector is a vector whose last step expects a status other than `ok`. It must have a `pair`: a vector that ends with `ok` and shows the accepted form of the same input. The pair changes only the values that cause the refusal, for example a `logical_id` of type string in place of a number. A check-order vector (STS-MAL-3) has more than one fault, so its pair repairs each fault. For a refusal of the operation itself (STS-MAL-5), the store does not read the input. Thus the pair is a vector that calls a supported operation. Only the last step of a vector can expect a status other than `ok`. The earlier steps prepare the store.

## Expected envelope

`expect` has these fields:

- `status`: one status from the status table.
- `reasons`: the reason codes of the envelope. The runner compares them as a sorted list. It does not compare their order.
- `items`: optional. One object with `status` and `reasons` for each result item, in order. A `put` step must have one item for each descriptor. A `put` that expects `read_only_store` or `read_only_mode` has no items (BUN-IMP-6, BUN-RO-3). An item can also have `fields`, an object of result fields, and `no_other_fields`, a list of field names. With `no_other_fields`, the returned item must have no field other than `status`, `reasons`, the fields of `fields` and the listed names. Thus a vector can check that a removal record holds no content (REL-RMV-5). The runner does not compare the values of the listed names, for example `time`. The runner replaces the handles in `fields`. The returned item must have each field, with the same JSON type and value. Two numbers are equal if their values are equal, for example `1` and `1.0`. An expect or an item can also have `reason_details`, a list with one object for each reason of the envelope or the item. Each object has `code`, and `refs`, `capabilities` or both. Each object has the same fields. The runner then compares each reason code with the sorted values of these fields. It does not compare their order.
- `fields`: optional. An object of envelope fields, for example `payloads` and `candidates` of `gc_collect` (LIF-GC-6). The runner replaces the handles. The returned envelope must have each field, with the same JSON type and value.
- `unordered`: optional. If `true`, the runner compares the items in any order. `check_spec.py` permits it only for operations whose clauses give no order: `evidence` (REL-EVD-4), `observations` (OBS-SUB-4), `coverage` (OBS-COV-3) and `execution_inputs` (LCK-EXE-4), `build_inputs` (LCK-BLD-3), `export` (BUN-EXP-3), `import` (BUN-IMP-3) and `gc_collect` (LIF-GC-6).
- `store_unchanged`: optional. If `true`, the store fingerprint before and after the call must be equal (STS-MAL-2).

For a user store, the runner also checks `operation_profile`, `store_id`, `generation` and `sequence` (USR-PRF-5). The store and its generation stay the same in one vector, one call increases the sequence by 0 or 1, and a refusal does not change it.

For a `read_many` result with items, the runner calls `read` for each reference of the request in the same read context. It checks that the two operations give the same item (CRD-MANY-2, CRD-MANY-3). The runner also checks that the result has the five envelope fields of STS-ENV-1, that `operation` is the called operation, that the envelope field `context` of `snapshot_changes` and `item_history` is null (LIF-ITM-4), that each reason has `code`, `refs` and `capabilities` (STS-RSN-2), and that each returned item has `status` and `reasons` (STS-ENV-2). It checks the returned items and their reasons also if the vector expects no items: each item has a status other than `partial`, and it has reasons only if its status is not `ok` (STS-SET-1, STS-RSN-1). Each registered reason of an item has the status of the item in the reason table (STS-RSN-3). The runner does not check the status of an extension reason. If the request field `context` is a `$context` handle, the envelope `context` must be equal to the identity (CTX-OPN-3). An `ok` `open_context` must return a string in `context`, and any other `open_context` must return null (CTX-OPN-2). For `export`, an `ok` result must have a `bundle` with the fields and `format` of BUN-MAN-1, the request roots, the stored descriptor of each expected item and no other descriptor (in the canonical form of IDN-CAN-1), no duplicate key, and the bytes of each digest in the payload fields of its descriptors, with the correct digest and size (BUN-EXP-2, KND-OPQ-1). A withheld digest is in `withheld` and not in `payloads` (BUN-RED-5). If the request has `filter`, each returned item must have a boolean field `matched`, the bundle roots must be the `ref` values of the items with `matched` `true` in ascending string order, and the bundle `filter` must be equal to the request `filter` (BUN-FLT-3, BUN-FLT-4). If the request has no `filter`, the bundle must have no `filter`. If the request has `base_context`, the bundle must have the field `base` with the base roots in ascending string order (BUN-DLT-2). The runner takes the base roots from the `ok` `open_context` step that opened the base context: the `ref` of each item, and the layer of a layered context. It computes the base closure from the descriptors that the vector stored. The bundle must have no descriptor of the base closure. Its `payloads` must have exactly the digests that its descriptors name, without the withheld digests and without the digests of the base closure, and each withheld digest must be a digest that a descriptor of the bundle names or a digest of the parent of an `excerpt` of the bundle (rule 3 of BUN-DLT-2). For a filtered delta export, each root that is not a matched item must be an object of the base closure. If the request has no `base_context`, the bundle must have no `base` (BUN-DLT-3). If each expected item has the fields `ref` and `withheld`, the withheld digests must be the payload digests of the items with `withheld` `true`. A delta bundle can also list a digest of the parent of an `excerpt` of the bundle. The runner reads the payload fields from the kind table. It does not read the opaque JSON fields. A refused `export` must have no `bundle` (BUN-EXP-1). An `ok` `execution_inputs` or `build_inputs` must have the revision of its lock in the envelope field `lock`, and any other result must have no lock (LCK-EXE-4, LCK-EXE-6, LCK-BLD-3, LCK-BLD-5). The runner makes the lock descriptor from the request and computes its revision. For a step in a layered context, the runner adds the field `view` with the root and the layer of the `ok` `open_context` step that opened the context (LYR-LCK-1). If the request has `indexes`, the lock descriptor has them (IDX-LCK-3). Thus the check covers each field of the lock, with no read of the lock. If no earlier step of the vector wrote or returned the same revision, the store fingerprint must change. No base operation reads a stored lock. Thus the runner does not compare the stored content. If a reserved operation expects `reserved_profile`, the reason must have no `refs` and only the profile of the operation from the reserved profile table in `capabilities` (RSV-RSP-1). The result must have no lock and no bundle (STS-ENV-4). The runner does not check `context` if the vector expects `unsupported_operation` or `reserved_profile` (STS-MAL-5). The format compares `refs` and `capabilities` only for an envelope or an item with `reason_details`. It does not compare result fields that the vector does not list.

`check_spec.py` rejects an expected envelope that does not agree with the spec tables:

- An `ok` envelope or item has no reasons. Any other status has one or more reasons (STS-RSN-1).
- Each reason code has the status that the reason table gives for it (STS-RSN-3).
- An item cannot be `partial` (STS-SET-1).
- A `partial` envelope has one or more `ok` items. Its reasons are `bounds_reached`, `items_not_ok` or both. It has `items_not_ok` if an item is not `ok`, and only then (STS-ENV-3 rules 2 and 5).
- The envelope agrees with its items. An `ok` envelope has only `ok` items. A `put` that is not `ok` has no `ok` item (STS-ENV-5). If the envelope reasons come from the items, the status and reasons follow rule 6 of STS-ENV-3.
- An operation whose row gives only `unsupported` expects `reserved_profile` (STS-MAL-5). In a vector of the user store profile, an operation of document 03 expects the one reason of USR-PRF-4 and no items.
- Each reserved operation is in the reserved profile table of document 16 one time, and has a row with document 16 and only `unsupported` (RSV-LST-2).
- The status is in the row of the operation. An operation with no row expects `unsupported` with `unsupported_operation` (STS-SET-3).

## Handles

A reference is the digest of the canonical form of a descriptor (IDN-CAN-2). It depends on the digests of the payloads and of the referenced descriptors. A vector does not contain these computed values. It uses handles, and the runner replaces each handle before the call:

| Handle | The runner replaces it with |
|---|---|
| `{"$ref": "h"}` | The reference that the store returned for the descriptor with `"as": "h"` in an earlier step |
| `{"$context": "c"}` | The context identity that the envelope of an `ok` step with `"as_context": "c"` returned |
| `{"$bundle": "x"}` | The bundle that the envelope of an `ok` step with `"as_bundle": "x"` returned |
| `{"$bundle": "x", "fault": "drop_payload"}` | That bundle without the payload that has the lowest digest |
| `{"$bundle": "x", "fault": "drop_withheld"}` | That bundle without its `withheld` field; the bytes stay absent |
| `{"$repeat": v, "count": n}` | A list with the value `v`, `n` times. `v` can be a handle |
| `{"$grant": "g"}` | The grant that the envelope of an `ok` `user_acquire` with `"as_grant": "g"` returned (USR-WRT-1) |
| `{"$text": "s"}` | The base64 text of the UTF-8 bytes of the string `s` (USR-PRF-7) |
| `{"$user": "generation"}` | The value of the envelope field with this name in the result of the user store. The name `generation_id` gives only the ID of the generation, because a restore gives the number (USR-BAK-8). A vector cannot know a value that the store makes at random (USR-ID-2) |
| `{"$bundle": "x", "fault": "withheld_size"}` | That bundle with the size of its root payload plus 1; the payload is withheld |
| `{"$bundle": "x", "fault": "withheld_excerpt_range"}` | That bundle with the end of the last range of its root excerpt plus 1; the excerpt payload is withheld |
| `{"$bundle": "x", "fault": "format"}` | That bundle with a different `format` |
| `{"$bundle": "x", "fault": "format_major"}` | That bundle with the `format` `aavanam-bundle/v2`, a different major version (MIG-MAJ-2) |
| `{"$bundle": "x", "fault": "filter_form"}` | That bundle with an empty object as its `filter` (DSC-FLT-8) |
| `{"$bundle": "x", "form": "raw"}` | A raw form of that bundle (BUN-RAW-3), as a byte sequence. The runner writes it from the clauses, with the entries in ascending digest order. A fault of the rows above applies before the runner writes the raw form |
| `{"$bundle": "x", "form": "raw", "encoder": "store"}` | The raw form that the implementation of the step store makes, from the adapter method `raw_bundle`. Before the call, the runner checks that it is a raw bundle whose bundle is that bundle (BUN-RAW-1 to BUN-RAW-3). If it is not, the step fails. This handle has no fault |
| `{"$bundle": "x", "form": "raw", "fault": "raw_digest"}` | That raw form with one changed bit in the first byte of its payload section |
| `{"$bundle": "x", "form": "raw", "fault": "raw_truncated"}` | That raw form without its last byte |
| `{"$bundle": "x", "form": "raw", "fault": "raw_trailing"}` | That raw form with one more byte after its last entry |
| `{"$bundle": "x", "form": "raw", "fault": "raw_format"}` | That raw form with the `format` `aavanam-bundle/v1` in its manifest |
| `{"$bundle": "x", "form": "raw", "fault": "raw_manifest"}` | That raw form with only the first half of its manifest text in the manifest line |
| `{"$bundle": "x", "form": "raw", "fault": "raw_size_large"}` | That raw form with one changed bit in the first byte of its payload section, and one more entry at the end of `payloads`, with the size 9223372036854775000 and no bytes in the section. This size is less than the limit of BUN-RAW-6. The digest of that entry is the digest of the extra payload bytes of the runner |
| `{"$bundle": "x", "form": "raw", "fault": "raw_size_beyond"}` | As `raw_size_large`, but the added entry has the size 9223372036854776000, the canonical form of the limit of BUN-RAW-6 |
| `{"$bundle": "x", "form": "raw", "fault": "raw_deep"}` | That raw form with a manifest line of 1000000 nested empty lists in place of its manifest |
| `{"$bundle": "x", "fault": "merge", "with": "y"}` | That bundle with the descriptors and the payloads of the bundle `y` also. The roots stay the same |
| `{"$bundle": "x", "fault": "extra_payload"}` | That bundle with the bytes of one more payload that no descriptor names |
| `{"$bundle": "x", "fault": "withhold_payload"}` | That bundle with the payload that has the lowest digest as a withheld digest, without its bytes |
| `{"$bundle": "x", "statement": {"key": "k1"}}` | That bundle with the statement of the bundle (SGN-STM-2), which the runner makes and signs with the test key `k1`. A `fault` and a `form` of the handle apply after the signature |
| `{"$key": "k1"}` | The public key of the test key `k1`, as base64 text (SGN-SIG-3) |
| `{"$signed": {...}, "key": "k1"}` | The object with the signature of the test key `k1` in its field `signature` (SGN-SIG-1), for example a key set document. The runner expands the handles of the object first |
| `{"$absent": "h"}` | A well-formed reference that is not in the store |
| `{"$payload": "p"}` | The payload object of the bytes `p`: `digest`, `media_type` and `size` |
| `{"$payload": "p", "fault": "digest"}` | The payload object with a digest of different bytes. The runner sends the bytes under that digest |
| `{"$payload": "p", "fault": "size"}` | The payload object with the size plus 1 |
| `{"$digest": "p"}` | The digest of the bytes `p`, a string. The runner does not send the bytes |

A `create_snapshot` or `create_candidate` step can have `"as_ref": "h"`. If the step is `ok`, the runner binds `{"$ref": "h"}` to the snapshot revision or to the candidate identity. The runner computes this value from the request (PUB-SNP-1, PUB-CND-3), and the item must have it in the field `ref` or `candidate`. A candidate identity is not a reference (PUB-CND-4). The handle is only a test convention.

The `statement` of a bundle handle is an object. `key` is the name of the test key that signs. `key_id` is the key ID of the statement, and its default is the name of the key. `time` is the time of the statement, and its default is `2026-05-01T08:00:00Z`. `of` names a second bundle, and then the statement is the statement of that bundle. `requires` is the field `requires` of the statement (SGN-STM-5). The runner expands its handles, for example `[{"$ref": "s1"}]`, and signs the statement with the field. `fault` is `signature`, `high_s`, `signature_text`, `drop_time` or `drop_requires`. `signature` changes one bit of the first byte of the signature. `high_s` puts `S + L` in the place of `S` (SGN-SIG-2, condition 2). `signature_text` gives a text of the same signature bytes with an unused bit that is not 0 (SGN-SIG-3). `drop_time` removes the field `time` after the signature. `drop_requires` removes the field `requires` after the signature. A `$signed` handle can have the fault `signature`, `high_s` or `signature_text`. The field `repeat_roots` of a bundle handle is an integer of 2 or more. The list `roots` of the bundle and of its statement then has each root that number of times, in the same order (BUN-MAN-1, SGN-STM-2).

The runner signs with `signer.py`, an Ed25519 signer that follows RFC 8032 and does not call an implementation under test. A test key is not a secret: its seed is the SHA-256 digest of `aavanam-vector key ` and its name. `signature-cases.json` has shared cases of the signature check: public keys, signatures of bytes with the tests of RFC 8032, section 7.1, and signed objects. `signature_cases.py` makes the file, and a test of the runner compares the two. A test of the reference store (`tests/test_statements.py`) and a test of the Go backend (`backend/signature`) read the file, so the two checks agree on each case.

The faults `withheld_size` and `withheld_excerpt_range` require one bundle root with a withheld `payload`. The runner changes the root descriptor and computes its new revision in `roots`. The other descriptors, bytes and withheld digests stay the same. The saved bundle stays the same.

A step with `"fresh_store": true` runs on an empty store. Before the step, the runner calls `reset()` and removes the context handles. The reference and bundle handles stay. Thus a vector can export from one store and import into a second store, for example a device.

A vector has three stores: `writer`, `device` and `output`. They have the roles of BUN-IMP-5: `writer` is a writer store, `device` is a device store, and `output` is the local output store of `device`. The field `store` of a step gives the store that gets the call. The default is `writer`. A context handle is bound in the store of its step, and only a step on the same store can use it. `fresh_store` empties all three stores. If a step expects `store_unchanged`, no store can change.

A vector of the user store profile has one store, `user`, and no other store (USR-PRF-1). Each of its steps has `"store": "user"`. `check_spec.py` rejects this store in each other vector.

A step can have `advance_clock`, an integer of 1 or more. Before the call of the step, the runner moves the clock of each store forward by that number of seconds. Thus a vector can end the declared life of a read context (CTX-LIF-2) with no wait.

A step can have `damage`, a `$ref` handle. Before the call of the step and before its first fingerprint, the runner calls the adapter method `damage` for the store of the step. The adapter changes the last character of `descriptor_profile` in the stored descriptor from `1` to `2`. It does not change the reference, the edges, the members or the derived data, and it removes each copy of a descriptor in memory. Thus the stored descriptor does not agree with its reference (CTX-CHK-1). Only a vector with the provenance type `fault` can have it. The method is a part of the test drivers only. An adapter that cannot damage the descriptor raises an error, and the vector fails.

An `execution_inputs` or `build_inputs` step can have `lock_store`. This is the store that keeps the lock, for example the output store of a device consumer. The default is the store of the step. The lock checks read the lock in this store (LCK-EXE-4, LCK-BLD-3). A step on `device` writes its lock to `output` (BUN-IMP-7), so it has `"lock_store": "output"`.

A payload declaration has `media_type` and one of `text`, `base64` or `records`. The bytes are the UTF-8 encoding of `text`, or the bytes that the base64 text (RFC 4648 section 4) gives. Use `base64` for bytes that are not valid UTF-8. `records` gives the vectors of a `retrieval-index` (IDX-VEC-3). It is a list of objects with `key`, a `$ref` handle, and `vector`, a list of integers from -128 to 127. The runner sorts the records by the reference. If the declaration has `"order": "descending"`, the runner sorts them in the opposite order. If the declaration has `"stored": false`, the runner does not send the bytes.

## Release stores

A release store is a set of stores that one release of the implementations wrote. The folder `fixtures/releases/<release>/` has its definition, `release.json`, and its stored forms ([fixtures/README.md](../fixtures/README.md)). The definition has payloads, declarations and steps in the form of a vector. Each step expects `ok`. A vector that names a `release` checks the rules of document 25: a later release reads what an earlier release wrote.

Before the steps of the vector, the runner calls the adapter method `restore` with the name of the release, if the adapter has it. `restore` makes each store of the adapter from the stored form of that release, and it returns the read context identities of each store that it made, by the `as_context` handles of the definition. A store whose storage has no stored form, for example the storage in memory, is not in the result.

A vector with a release store and either the device layout profile or the signed bundle profile can set `device_read_only` to true. The adapter opens both device files in read-only mode (BUN-RO-1, DEV-RO-1). The device driver receives `"read_only": true` in its `restore` command.

The steps of the definition come before the steps of the vector, and the runner handles each one by its store:

- If `restore` made the store, the runner sends no call. The store already has the result of the step. The runner binds the handles of the step: a reference is the revision of its descriptor, which the runner computes (IDN-CAN-2), and a context identity comes from `restore`.
- If `restore` did not make the store, the runner sends the call and checks its result, as for a step of the vector. Thus an implementation with no stored form gets the same content from the definition, and the vector checks only its reads.

In the two cases, an `as_bundle` handle of the definition gives the bundle that the release exported, from `fixtures/releases/<release>/bundles/`. Thus an `import` in the vector always gets a bundle of the release (MIG-TRF-1). The payloads and the `acceptance`, `gates` and `sections` of the definition apply to the vector. A step with `fresh_store` makes each store empty, and the handles of references and bundles stay bound.

The expected outcomes of such a vector come from the cited clauses and from the definition. They do not come from a run of the release: the tool that makes the stored forms checks each step of the definition against its expected `ok` result, and it keeps only the stores.

## Scenarios

A scenario is a vector that names a `fixture`. Before the steps of the vector, the runner puts each descriptor of the fixture, one `put` step for each descriptor, in the fixture order. Each of these steps expects `ok`. The handle of a fixture descriptor is its `as` name. The payloads of the fixture become vector payloads with their names. The runner changes the fixture handles before the call:

- `{"$text": t, "media_type": m}` becomes a payload with the text `t`. Its name is `<handle>#<field>`, for example `ex-guard#payload`.
- `{"$ranges": p, "text": t}` becomes the `ranges` of BUN-EXC-1: one range that gives the bytes of `t` in the payload `p`. The text occurs one time in `p` (`check_fixtures`).

If `fixture` is a list, the runner puts the descriptors of each fixture in the list order. Each handle and each payload name of a fixture gets the prefix `<fixture>:`, for example `product-specification:snap`. Thus two fixtures can use the same handles in one vector.

A scenario must have its own steps. A vector payload must not have the name of a fixture payload. `check_spec.py` checks a scenario with the fixture steps included.

Each consumer is an input recorder. The scenario makes the calls of the consumer and checks what the store returns. It does not run an engine, an emitter or a rule. The expected items come from the spec and the fixture definition:

| Consumer | Calls |
|---|---|
| Response agent | `open_context`, `get` of a table and its excerpt, `evidence` of the table |
| Research agent | One added observation, `open_context`, `get`, `evidence` and `observations` |
| Execution script | `open_context`, `execution_inputs` of the BindingSet with the RelationSet |
| Emitter | `open_context`, `build_inputs` of the BindingSet, then of the unit (LCK-BLD-4) |

Each consumer has one scenario on each fixture collection.

## Acceptance

An acceptance vector moves a consumer scenario to a device store. It opens the context of the scenario on the writer store, exports the roots of the context and imports the bundle into the device store. The expected items of the export and the import are the closure of the roots in the fixture (BUN-EXP-2). The steps of the scenario then run on the writer store, and the same steps run on the device store in a device context with the same roots. Each device step expects the same items as the writer step (BUN-CLS-3). A lock step on the device writes to the output store. The runner computes each lock from the request, so the device lock has the revision of the writer lock (BUN-CLS-4).

The folder has one vector for each consumer on each fixture collection. The vector `acceptance/composed` composes both collections in one context (CTX-CMP-1). It runs the response agent, the execution script and the emitter on it.

## Rendered documents

For `render`, the runner makes the document from the request and the returned items (RND-DOC-3). The `document` and the `document_id` of an `ok` or `partial` result must be equal to it. Each other result must have the fields `document` and `document_id` with the value null. The envelope must have no other added field. Each `ok` item must have exactly the fields of its entry type, and each gap must be a gap of RND-SCP-4. Thus a store that adds a label, for example a field `verified`, fails (RND-SCP-5). Each item that is not `ok` must be a subject item with only `entry` and `ref` (RND-DOC-2).

## Acceptance policies

The store does not decide acceptance (PUB-RCP-1). Thus a vector that publishes has the field `acceptance`, with `policy`, a policy name, and `accept`, a list of `[candidate, receipt]` pairs with handles. Before the first step, the runner registers a validator under that name. The validator accepts a candidate and a receipt only if the pair is in `accept`. This validator is a part of the test, not of the store.

A pair in `accept` can have a third member: an object from a collection name to a reference handle or null. It has the heads that the validator read (PUB-RCP-5). With no third member, the validator accepts and gives no heads. The runner records the condition that the store gives to the validator. It must be the `expected_heads` of the `create_candidate` request of the candidate, or null for a candidate without a condition.

The field `acceptance` can also have `no_answer`, a list of `[candidate, receipt]` pairs. For such a pair, the validator does not answer before its deadline (PUB-RCP-4): it raises `TimeoutError` and gives no decision. The adapter maps this to a validator of its implementation that does not answer. A `publish` that expects `deadline_exceeded` must call the validator with the pair of the request, and the validator must give no answer. If the validator gives no answer, each other result fails, for example `published` or `receipt_rejected`.

The runner records the validator calls of each step. A `publish` that expects the disposition `published`, or the status `incompatible` with no reason of the activation checks, must call the validator with the candidate, the receipt and the activation of the request (PUB-RCP-2). The activation is null if the request has none. The decision does not depend on the activation. If the validator does not accept, the result must not be `published`. Each other step must not call it, for example a repeat `publish` (PUB-HED-5). A `publish` with a reason of the activation checks must also not call it, because these checks come before the validator (PUB-ACT-3). These reasons are `activation_required`, `activation_mismatch`, `lock_has_snapshot`, `lock_outside_snapshot`, `change_outside_lock` and `removal_refused`. A `publish` with the reason `condition_required` must not call it either (PUB-HED-7). A pair with a handle that a later step binds is not accepted before that step.

An `ok` call of `create_snapshot` or `create_candidate` that returns a new value must change the fingerprint (PUB-SNP-3, PUB-CND-4). A repeat call must not change it. A `publish` with the disposition `published` must also change the fingerprint (PUB-HED-3).

The vectors run one call at a time. Thus they do not test two concurrent calls (PUB-RCP-3). The tests of a store must cover them.

Documents 21 and 22 have no vectors. The vector format has calls and result envelopes. It cannot express the tables of a SQLite file (document 21) or an HTTP exchange (document 22). The tests of an implementation that declares the layout profile `aavanam/device-sqlite/v1` or the API profile `aavanam-read/v1` must cover these clauses. The vectors of `devices/` and `reads/` give the behavior of a device store of each layout, and each operation of the read binding gives the envelopes of the vectors (NET-SCP-1).

BUN-IMP-11 has no vectors. The vector format cannot express a race between two connections. These tests in `tests/test_withheld.py` cover the clause: `test_import_rechecks_excerpt_bytes_in_the_transaction`, `test_import_rechecks_payload_size_in_the_transaction` and `test_import_rechecks_payload_digest_in_the_transaction`.

## Calls to the adapter

The adapter interface is in `adapter.py`. It has these methods:

- `reset()` makes the three stores empty. The runner calls it before each vector.
- `call(operation, request, store)` sends the request to the store and returns the result envelope as a JSON object. The default store is `writer`. If the `bundle` of an `import` request is a byte sequence, it is a raw bundle. The adapter then gives the byte sequence to the implementation in place of the request (BUN-RAW-4).
- `raw_bundle(bundle, store)` returns the raw form that the implementation of the store makes from a bundle, as a byte sequence (BUN-RAW-3). An adapter of an implementation without the raw form raises an error or has no such method, and the vector fails.
- `fingerprint(store)` returns a text that changes if the content of the store changes.
- `accept(policy, validate)` registers an acceptance policy. `validate(candidate, receipt, activation, condition)` returns true if it accepts the receipt reference for the candidate identity (PUB-RCP-2). `activation` is the activation reference of the request, or None. `condition` is the condition of the candidate, or None. A validator that read the heads of a condition returns them, a dict, in place of true (PUB-RCP-5). It raises `TimeoutError` if the validator does not answer before its deadline (PUB-RCP-4).
- `gate(collection)` declares the collection as gated in each of the three stores (PUB-GAT-1). A step with `fresh_store` makes new stores, and a new store has no gate.
- `require_heads(collection, names)` declares the required names of a target collection in each of the three stores (PUB-REQ-1).
- `declare(profiles)` makes each of the three stores declare the given profiles (LYR-PRF-1, IDX-PRF-1). For the profile `aavanam/user-store/v1`, it makes one empty user store with the name `user` in the place of the three stores (USR-PRF-1). After `reset()`, a store declares no profile. The runner calls `declare` after each `reset()` of a vector whose `profile` is not `aavanam/base/v1`, with `profile` and `other_profiles`. Thus a base vector runs on a store of the base profile only. An adapter of an implementation without the profile raises an error or has no such method, and the vector fails.

The request of a `put` step is a list of descriptor entries. Each entry has `value` (a JSON descriptor) or `raw` (the descriptor text, for malformed JSON). It can also have `as`, a handle name. The runner sends this request to the adapter:

```json
{"descriptors": ["<descriptor JSON text>", "..."], "payloads": {"sha256:<hex>": "<base64 bytes>"}}
```

If a `put` step is `ok`, each item must have a field `ref`, the revision of its descriptor (IDN-CAN-2). The runner computes the revision of each sent descriptor: it omits the empty sets, sorts the reference sets (KND-SCH-3, KND-SCH-5) and encodes the result with RFC 8785. It compares the revision with the returned `ref`, and binds the handle to it. For other operations, the runner replaces the handles and sends the request without other changes.

These request forms are a test convention, not an API. The adapter maps them to the API of its implementation.

## Application adapter vectors

`tests/vectors/admitted-export.json` holds the input vectors of the optional producer export members (ADP-FXT-2, ADP-FXT-4, ADP-FXT-5, ADP-FXT-7). These calls are application adapter calls, not store operations. `tests/test_admitted_facts.py` runs them with `make check`.

Each vector has an `id`, `clauses`, `provenance`, `fact_index`, `fact`, `citation`, `export` and `expect`. The test starts with the synthetic delivery export in `fixtures/admitted-export/kinds.json`. It applies `export` to the export, `fact` to the fact at `fact_index`, and `citation` to that fact's citation. An `ok` vector has `ext`, the expected optional evidence members, and `relation_ext`, the expected extension of the pair's RelationSet. ADP-FXT-7 puts `completeness` only in `relation_ext`. Each evidence record MUST have no `completeness`. A `refused` vector has `pair`, the ID of an `ok` vector, and MUST leave the store unchanged. The expected values come from the cited clauses and the fixture definition. They do not come from an adapter run.

`tests/vectors/admitted-table.json` holds the input vectors of the table extension (ADP-FTB-2, ADP-FTB-3, ADP-FTB-5, ADP-FTB-6). `tests/test_admitted_table.py` runs them with `make check`.

`base` has the page, the admitted items and the table declaration. `cells` gives the excerpt and the byte range of each cell. Each vector has an `id`, `clauses`, `provenance`, `changes` and `expect`. A change has a `path` in `base`, and `set`, `append` or `remove`. The test applies the changes in their order. An `ok` vector has `rows`, the expected rows, and `evidence`, the number of records. A `refused` vector has `pair`, the ID of an `ok` vector, and MUST leave the store unchanged. `reads` gives the requests of the cell evidence helper with their expected excerpts. The expected values come from the cited clauses and from the text of the page.

## The fixed bodies of a user store backup

`user-backup/` has the bodies of a backup of a user store, one file for each state, and `cases.json` (USR-BAK-2 to USR-BAK-10). A person can read each body, and its bytes were written from the clauses and not from a run. The runner does not use this folder, because no operation gives or takes a body in plain form. `tests/test_user_backup.py` and the Go tests of `backend/core/user` read the files, so the two implementations agree on the bytes. In a body, `g1` and `store-a` are in the place of the random IDs of a new store, and `new` is in the place of the ID of the new generation. `cases.json` has four groups:

- `exports`: the operations that make a state, and the body of this state. `$grant` is the grant of the writer role.
- `restores`: a body, the inputs of the restore, and the body of the result. An absent `erase_list` is an empty list here, and an absent `newest_generation` is 0.
- `invalid`: a valid body with one fault. `edit` has pairs of an old and a new text, `cut` removes lines at the end, and `swap` changes the place of two lines. The result is `backup_invalid`.
- `refused`: inputs with a fault for `before.jsonl`, and the reason.

`user-backup/files.json` has the encrypted files of these bodies (USR-BAK-11, USR-BAK-12). The Python package `cryptography` made the bytes from the text of the clauses, and no implementation of this project made a value. The keys and the file IDs are fixed values for these cases only. All byte sequences are in Base64:

- `files`: the key, the file ID, the values of each step of USR-BAK-12 and the file of a body.
- `refused`: a file with one fault, the key and the reason. One file has a correct tag and a wrong value of `S`, and one file has an empty body.

The vectors `user/restore-*` use files of this group. A vector cannot give the bytes of an export, because the IDs of a new store are random. The tests of the two implementations compare the bytes.

`user-seal/cases.json` has the bytes of the sealed form of a user store (USR-SEA-3, USR-SEA-4). The Python package `cryptography` made the encrypted bytes, and each text of the links was written by hand from `docs/design/user-store-encryption.md`. No implementation of this project made a value. The keys and the nonces are fixed values for these cases only. The runner does not use this file. `tests/test_user_seal.py` and the Go tests of `reference/userstore` read it. All byte sequences are in hexadecimal:
`user-seal/cases.json` has the bytes of the sealed form of a user store (USR-SEA-3, USR-SEA-4). The Python package `cryptography` made the encrypted bytes, and each text of the links was written by hand from `docs/design/user-store-encryption.md`. No implementation of this project made a value. The keys and the nonces are fixed values for these cases only. The runner does not use this file. `tests/test_user_seal.py`, the Go tests of `reference/userstore` and the unit tests of `reference/browser` read it. All byte sequences are in hexadecimal:

- `application_key`, `data_key`, `store_id` and `generation`: the inputs of each case.
- `wrap`: the authenticated data and the wrapped data key.
- `seals`: one content in each case, with its place, its links, its authenticated data and its sealed bytes.
- `aes_256_gcm`: the test cases 13 to 16 of the GCM specification of McGrew and Viega, for the cipher of the Python reference.

The environment value `AAVANAM_USER_FORM=sealed` gives the user store of `store_adapter.py`, of the driver `aavanam-device` and of the drivers of `reference/browser` the sealed form, so the vectors of `user` also run on it.
