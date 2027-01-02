# Compatibility statement for 1.0.0

This statement applies from release 1.0.0. It tells which public contracts of the project are stable, what a later 1.x release can change, and what needs a new major version. [SPEC.md](../SPEC.md) has authority over this statement. The conformance vectors have authority over the claims (constitution, "Specification and conformance").

## Terms

- A release has a version `X.Y.Z`. `X` is the major version, `Y` is the minor version and `Z` is the patch version.
- A contract is stable if each 1.x release keeps it, and only a new major version can make an incompatible change of it. Each stable contract has conformance vectors in [conformance/vectors/](../conformance/vectors/) that CI runs on an implementation of the contract. If a part of a contract has no such vector, this statement names the test suite that checks the part.
- A contract is experimental if a 1.x minor release can change it in an incompatible way. A contract with no such vectors is experimental.
- A compatible addition is a change that a client, a stored form and a bundle of an earlier 1.x release can use with no change.
- A deprecated element is an element that a later major version can remove. It keeps its meaning in each later 1.x release.

## Release tags and Go modules

One release has three tags on the same commit:

| Tag | Part |
|---|---|
| `vX.Y.Z` | The repository: the spec, the vectors, the fixtures and the Python reference store in `src/aavanam` |
| `backend/vX.Y.Z` | The Go module `github.com/mohanraj00/aavanam/backend` |
| `reference/vX.Y.Z` | The Go module `github.com/mohanraj00/aavanam/reference` |

The three tags of a release have the same `X.Y.Z`. `reference/go.mod` requires the `backend` module of the same release. A tag does not move after its publication. Each tag, release and package publication needs a separate approval of the owner (constitution, "Governance").

After the three tags of a release exist, change `tests/upgrade/last-release.json` in the next PR: set `release` to the new version, and make the lists `responses` and `schema` empty. The CI job `upgrade` then tests the step from the new release. It installs `aavanam-server` of that release from the tag `backend/vX.Y.Z`, so the change cannot go before the tag. The file is the one place that has the version of the last release for this job.

A PR that changes a response or the schema of an existing PostgreSQL database on purpose adds an entry to one of these lists. Each entry names its clause or its changelog entry. Write the entry from the clause, and not from the output of the job.

## Contracts

| Contract | Identity | Status | Vector folders |
|---|---|---|---|
| The base profile, at minor version 14 or later | `aavanam/base/v1` | Stable | Each folder of `conformance/vectors/` except `layers`, `retrieval`, `statements`, `filter-metadata` and `user` |
| The bundle forms of document 11: the full form, the delta form and the raw form | `aavanam-bundle/v1`, `aavanam-bundle-raw/v1` | Stable | The full form: `filters`, `redistribution`, `regressions`. The delta form: `devices`, `filters`, `migration`. The raw form: `devices`, `migration` |
| The layer profile (document 23) | `aavanam/layer/v1` | Stable | `layers` |
| The retrieval index profile (document 24) | `aavanam/semantic-index/v1` | Stable | `retrieval` |
| The signed bundle profile (document 26), from minor version 19 of the base profile | `aavanam/signed-bundle/v1` | Stable | `statements` |
| The filter metadata profile (document 27), from release 1.1.0 | `aavanam/filter-metadata/v1` | Stable | `filter-metadata` |
| The user store profile (document 28) | `aavanam/user-store/v1` | Experimental | `user`. The Python reference, the Go device module, the browser module and the backend have it. `aavanam-server` does not |
| The device layout (document 21) | `aavanam/device-sqlite/v1` | Stable | `devices`, and `migration/device-*.json`. CI runs each vector on the device store (`make check-device`) |
| The network read binding (document 22) | `aavanam-read/v1` | Stable | Each folder in `backend/conformance/passing.txt`. CI sends the read operations of these vectors over the binding (`make check-backend-mem`, `make check-backend-pg`) |
| The Go packages of the section "The Go module APIs" that are marked stable | None | Stable | Each vector runs on these packages through the drivers |
| The other Go packages, the server flags and the environment variables | None | Experimental | None |
| The browser reader of `reference/browser/`, from release 1.1.0: its JavaScript modules and its page API | None | Experimental | The vectors of `reference/browser/passing.txt`. CI runs each one in headless Chrome (the job `browser`) |
| The entry points of the Python reference store that the adapter uses | None | Stable | Each folder. The adapter `conformance/store_adapter.py` runs each vector through them |
| The other parts of the Python API of the reference store (`src/aavanam`), `aavanam.client` included | None | Experimental | None |

The folder `migration` also has the vectors of document 25. They read the stored forms and the bundles of release 0.6.0 (MIG-VER-1, MIG-TRF-1).

### Rules for each 1.x release

Each 1.x release keeps these:

- The normative clauses of each stable contract. A change of the meaning of a normative clause withdraws the clause and adds a new clause (SPEC.md, "Clause IDs"). A 1.x release does this only for a compatible change, or to correct a fault in the spec. CHANGELOG.md names the clause and the affected vectors.
- The canonical form of a descriptor and the reference digests (IDN-CAN-1, IDN-CAN-2).
- The outcomes of the vectors of each stable contract. A changed vector keeps its reason and its old version in the history (constitution, "Specification and conformance").
- The migration rules of document 25. A 1.x release opens a stored form that an earlier 1.x release wrote, and it imports a bundle of that release.

## The base profile

Status: stable. Identity: `aavanam/base/v1`, at minor version 14 or later.

Compatible additions: a new kind, a new optional field, a new operation, a new reason with a status of the status table, a new capability, and a new valid value of a field. For a new valid value, an earlier 1.x release gives a status other than `ok` for each item that has the value, as it does for a field that it does not know. Thus an earlier release does not give a different match or a different value for it. Each compatible addition increments the minor version of the profile (SPEC.md, "Profiles and versions"). A descriptor of each minor version has the profile identity `aavanam/base/v1`.

A new major version `aavanam/base/v2` is necessary for these changes:

- The removal or a change of the meaning of a kind, a field, an operation, a status or a reason.
- A new status. The status set is closed (STS-SET-1).
- A change of the canonical form or of the reference digests.

Deprecation: CHANGELOG.md and the clause of the element mark the element as deprecated. Each later 1.x release keeps it with the same meaning. Only `aavanam/base/v2` can remove it.

Support period: see "Support period".

### Minor version 15: the no-bound value of a range

Minor version 15 adds the no-bound value `{"no_bound": true}` for the `lower` or the `upper` of a range (DAT-LIM-1 to DAT-LIM-4). This is a compatible addition, a new valid value of a field. These are the reasons:

- The value is valid only as a range bound in a table column or in an overlay value. Before minor version 15, such a bound gave status `incompatible` and reason `value_type` (DAT-RNG-5). It did not give a match or a non-match. Thus no earlier result that is `ok` changes.
- A missing value (`null`) stays a missing value, with status `unresolved` and reason `missing_value` (DAT-MIS-3). A far date stays a date.
- The request forms, the statuses, the reasons, the canonical form, the stored forms and the bundle forms do not change. A request with the no-bound value in `value`, `start` or `end` still gives `failed` with `field_type` (DAT-LIM-3).
- No vector of 1.0.0 has the value, so each vector outcome of 1.0.0 stays.
- DAT-MIS-3, DAT-RNG-7, QRY-DAT-6 and DSC-FLT-7 replace DAT-MIS-2, DAT-RNG-5, QRY-DAT-5 and DSC-FLT-3. Each new clause keeps the rules of the clause that it replaces, except the result for the no-bound value. The vectors that cited a replaced clause now cite the new clause, with the same outcomes.

A store of release 1.0.0 opens a stored form and imports a bundle that has the no-bound value. It gives `incompatible` with `value_type` for each range that has the value. It does not read the value as a bound with no limit.

### Minor version 16 adds filter membership

The optional filter field `contains_any` is a compatible addition for 1.x (DSC-FLT-8 to DSC-FLT-10). Existing filters keep their results. An earlier 1.x store gives `failed` with `field_type` for a request or bundle that has this filter field. A store at minor version 16 still imports bundles from earlier 1.x releases.

### Minor version 17: the active set of a device store

Minor version 17 adds the operations `activate_set` and `active_set` (BUN-SET-1 to BUN-SET-7). This is a compatible addition, a new operation. These are the reasons:

- An earlier 1.x release gives `unsupported` with `unsupported_operation` for the two operations (STS-MAL-5). It does not give a different result for an operation that it has.
- At minor version 17, a device store with no active set gives the results of minor version 16 for each operation. Rule 4 of BUN-RMV-4 adds a retained root of `gc_collect` only if the store has an active set.
- The request forms of the other operations, the statuses, the reasons, the canonical form and the bundle forms do not change. The device layout adds one optional `meta` row (DEV-SET-1), as "The device layout" permits.
- Each vector outcome of 1.0.0 stays.

A device store of release 1.0.0 opens a device file that has the `meta` row `active_set`, and it does not read the row. Its `gc_collect` does not keep the roots of the active set, unless they are retained roots of BUN-RMV-4 rules 1 to 3.

### Minor version 18 adds a text search filter

The optional `filter` field of `search_text` is a compatible addition for 1.x (CRD-TXT-8 and CRD-TXT-9). Requests without `filter` keep their results. An earlier 1.x store gives `failed` with `unknown_field` for a request with `filter`. The HTTP read binding reports support through `profile_minor` in `/v1/about`. The store and bundle formats stay the same.

### Minor version 19: the reserved operations of signed bundles

Minor version 19 reserves the operations `declare_statement_root` and `rotate_statement_keys` for the profile `aavanam/signed-bundle/v1` (RSV-LST-6). This is a compatible addition, two new operations. These are the reasons:

- A store that does not declare the profile gives `unsupported` with `reserved_profile` for the two operations (RSV-RSP-1). An earlier 1.x release gives `unsupported` with `unsupported_operation` (STS-MAL-5). No earlier result that is `ok` changes.
- For a store that does not declare the profile, a bundle with the field `statement` gives `failed` with `field_type`, as on an earlier release (BUN-IMP-1, MIG-TRF-2).
- The request forms of the other operations, the statuses, the canonical form and the bundle forms of the base profile do not change. No vector outcome of an earlier release changes.

### Minor version 20 adds a read-only mode of the device store

Minor version 20 adds optional read-only mode for the device store and the local output store (BUN-RO-1 to BUN-RO-4). It adds the reason `read_only_mode` and permits `unsupported` for `close_context` in this mode (BUN-RO-3). This is a compatible addition. A caller selects the mode at the open. In usual mode, a device store keeps the closure of the retained roots of the local output catalog (BUN-RMV-4). "The device layout" gives the SQLite rules.

### Minor version 21 permits `incompatible` for `activate_set`

Minor version 21 permits the status `incompatible` for `activate_set`. Only a device store that declares the profile `aavanam/signed-bundle/v1` gives it, with the reason `requirement_missing` of that profile (SGN-SET-3). This is a compatible addition. These are the reasons:

- A store that does not declare the profile has no requirement record. Its `activate_set` gives the results of minor version 20.
- A pair of the record comes only from a statement with the field `requires` (SGN-SET-5). A store of an earlier minor version of the profile refuses such a statement with `failed` and `field_type`. Thus a set that activated before still activates, unless a later import adds a requirement.

### Minor version 22 gives a limit to the size of a raw entry

Minor version 22 adds BUN-RAW-6: the `size` of an entry of a raw bundle is less than 2 to the power of 63. A manifest with a larger `size` gives `failed` with `field_type` at step 2 of BUN-RAW-4. This is a compatible change. These are the reasons:

- A payload section cannot have the bytes of such an entry. Thus on an earlier release, the import of such a raw bundle also gives `failed`, and the store does not change. Only the reason can change: an earlier release can give `digest_mismatch` for an earlier entry at step 3.
- No raw form that a store makes has such an entry (BUN-RAW-3). Thus the raw form of each bundle that an earlier release exported imports with the same result (MIG-TRF-1).
- The request forms, the statuses, the canonical form and the other bundle forms do not change. No vector outcome of an earlier release changes.

### Minor version 23 adds the operation `stale_inputs`

Minor version 23 adds the operation `stale_inputs` (CHG-STL-1 to CHG-STL-8). It compares the covered closure of an `execution-lock` or a `build-lock` with a read context. The request field `max_refs`, with the default 10000, limits the size of the result (CHG-STL-8). This is a compatible addition for 1.x. These are the reasons:

- It adds one row to the operation table of document 03. It adds no kind, no field of a descriptor and no reason code. A result over `max_refs` uses the existing reason `incomplete_result`. The statuses and reasons of the other operations do not change.
- A store of an earlier minor version gives `unsupported` with `unsupported_operation` for `stale_inputs` (STS-MAL-5). A client can use this outcome to find a store that does not have the operation.
- The operation does not change the store. Each stored form and each bundle of an earlier release stays valid, and no vector outcome of an earlier release changes.
- The network read binding has the operation from `api_minor` 2 (NET-SCP-1). This is a compatible change of `aavanam-read/v1` (NET-VER-2).

### Minor version 24 adds the lists of a producer section

Minor version 24 adds the operations `producer_keys` and `producer_logs` (PRD-LST-1 to PRD-LST-3). They list the objects and the logs of one producer. This is a compatible addition for 1.x. These are the reasons:

- It adds two rows to the operation table of document 03 and two rows to the field table of PRD-SEC-3. It adds no kind, no field of a descriptor and no reason code. The statuses and reasons of the other operations do not change.
- A store of an earlier minor version gives `unsupported` with `unsupported_operation` for the two operations (STS-MAL-5). A client can use this outcome to find a store that does not have them.
- The operations do not change the store. Each stored form and each bundle of an earlier release stays valid, and no vector outcome of an earlier release changes.
- The network read binding does not have the operations. A producer section is not part of a read context (PRD-ISO-1).
- The Go interface `ops.Reader` does not change. The lists are the new optional interface `ops.ProducerListing` of a storage. `backend/pg` and `backend/core/memstore` have it. A writer store whose storage does not have it gives `unsupported` with `unsupported_operation` for the two operations, as a store of an earlier minor version does.

### Minor version 25 adds the operation `read_many` and the check of the stored descriptors

Minor version 25 adds the operation `read_many` (CRD-MANY-1 to CRD-MANY-6), the check of the stored descriptors (CTX-CHK-1 to CTX-CHK-6, CRD-READ-6) and the reason `descriptor_mismatch`. This is a compatible addition for 1.x. These are the reasons:

- `read_many` adds one row to the operation table of document 03. A store of an earlier minor version gives `unsupported` with `unsupported_operation` for it (STS-MAL-5). The client then sends one `read` for each reference.
- The check changes a result only if a stored descriptor does not agree with its reference, or if a member of a read context is lost. An earlier release could give `ok` with a wrong value or with an absent item for such a store. A store with no damage gives the results of minor version 24.
- The new reason has the status `failed`, which each listing operation, `read` and `compare` can give in 1.0.0. A client treats a reason that it does not know by its status (NET-CMP-1).
- The first listing in a read context takes more time, because it reads each descriptor of the context. The later listings do not make the check again.
- The descriptors, the canonical form, the stored forms and the bundle forms do not change. No vector outcome of an earlier release changes.
- The network read binding has `read_many` and the three fields of its limits from `api_minor` 4 (NET-SCP-1, NET-VER-1). This is a compatible change of `aavanam-read/v1` (NET-VER-2).

### Minor version 26 adds the condition of a candidate on the heads of other collections

Minor version 26 adds the optional request field `expected_heads` of `create_candidate`, the heads that a validator read, the declaration of required names and three reasons (PUB-CND-6 to PUB-CND-8, PUB-RCP-5, PUB-REQ-1 to PUB-REQ-3, PUB-HED-7). This is a compatible addition for 1.x. These are the reasons:

- The field is optional. A request without it gives the same candidate identity and the same results as in an earlier minor version. A store of an earlier minor version gives `failed` with `unknown_field` for the field.
- A validator of an earlier release stays correct for each candidate without a condition. It cannot accept a candidate with a condition, because it gives no heads (PUB-RCP-5).
- The three reasons have the status `incompatible`, which `create_candidate` and `publish` can give in 1.0.0. A client treats a reason that it does not know by its status (NET-CMP-1). The reasons occur only for a candidate with a condition, for a validator that gives heads or for a collection with required names.
- A store keeps a candidate with a condition in a table of its own. Thus a program of an earlier release that has the store open gives `unknown_candidate`, and it does not publish the candidate without the comparison (MIG-STG-8).

CAUTION: Stop each program of an earlier release that writes to the store before you declare required names. Such a program does not know the declaration, so it can publish a candidate without the condition.

### Minor version 27 adds a second word rule of `search_text`

Minor version 27 adds the optional field `word_rule` of `search_text`, the word rule `aavanam/text/v2` and the capability with that name (CRD-TXT-10 to CRD-TXT-13, MIG-VER-6). With this rule, a quote, a dash or a space outside ASCII is a separator, so the query `boat` finds `“boat”`. This is a compatible addition for 1.x. These are the reasons:

- The field is optional. A request without it uses `aavanam/text/v1` and keeps its items. No vector outcome of an earlier release changes.
- A store of an earlier minor version gives `failed` with `unknown_field` for the field. The network read binding reports support through `profile_minor` in `/v1/about`.
- A read context that an earlier release opened does not have the new capability. A request with the new rule gives `capability_unavailable` in it. Open a new context. A request of `open_context` with a list in `capabilities` must name `aavanam/text/v2` to use the rule.
- A context with no list in `capabilities` has one more capability than in an earlier minor version.
- The descriptors, the payloads, the offsets and the bundle forms do not change. An export and an import are not necessary.

The upgrade of the index occurs by itself:

- PostgreSQL: a schema change adds the empty table `word_tokens`. It reads no payload. The first search with the new rule scans the payloads that the table does not have, and then adds their rows. Thus this first search takes more time. After the schema change, a server of an earlier release does not start on the database.
- Device store: the first import, or the first search with the new rule on the device store, adds two tables to `device.sqlite`. A search through the local output store, or in read-only mode, adds no rows. It scans each payload of an earlier import that the index does not have (DEV-FTS-8). A reader of an earlier release can read the file, because it does not read the new tables.
- Browser module: the open adds two tables. An import adds their rows. The search scans each payload of an earlier import.

The rule `aavanam/text/v2` folds only `A` to `Z`, as `aavanam/text/v1`. It does not normalize text, and it does not find the words of continuous text, for example Chinese, Japanese or Thai text (CRD-TXT-11).

### Minor version 28 adds the operation `stale_inputs_many`

Minor version 28 adds the operation `stale_inputs_many` (CHG-BAT-1 to CHG-BAT-5). It gives the outcome of `stale_inputs` for each lock of a list. This is a compatible addition for 1.x. These are the reasons:

- It adds one row to the operation table of document 03. It adds no kind, no field of a descriptor and no reason code. The statuses and reasons of the other operations do not change.
- A store of an earlier minor version gives `unsupported` with `unsupported_operation` for it (STS-MAL-5). The client then sends one `stale_inputs` for each lock.
- The operation does not change the store. Each stored form and each bundle of an earlier release stays valid, and no vector outcome of an earlier release changes.
- The network read binding has the operation from `api_minor` 5 (NET-SCP-1). This is a compatible change of `aavanam-read/v1` (NET-VER-2).

## The bundle forms

Status: stable. Identities: `aavanam-bundle/v1` for the full form and the delta form, and `aavanam-bundle-raw/v1` for the raw form (document 11).

Compatible additions: a new optional field of the bundle, as BUN-MAN-1 lists. Such a field is a part of the base profile, so it increments the minor version of the base profile (MIG-TRF-2). A bundle with no such field keeps its meaning.

Direction:

- A bundle and a raw bundle that a 1.x release exports import on each later 1.x release, a delta bundle included (MIG-TRF-1).
- A bundle with a field of a later minor version does not import on an earlier release. The result is `failed` with `field_type` (MIG-TRF-2).

The field `statement` is a field of the profile `aavanam/signed-bundle/v1`, and it is not a field of the base profile (SGN-STM-1). A store that declares the profile reads it. Each other store gives `failed` with `field_type` for a bundle that has it, so a signed bundle does not import on a store that cannot check it. A program that reads a bundle and is not a store must not use a bundle with a field that it does not know.

A change of the meaning of a field, or the removal of a field, needs a new format identity, for example `aavanam-bundle/v2`. Without a declared transformation, an import of such a bundle gives `failed` with `field_type` (MIG-MAJ-2).

Deprecation: as for the base profile.

## The layer profile and the retrieval index profile

Status: stable. Identities: `aavanam/layer/v1` (document 23) and `aavanam/semantic-index/v1` (document 24).

Each profile has its own tables of kinds, fields and reasons (LYR-PRF-2, LYR-PRF-3, IDX-PRF-2 to IDX-PRF-4). The retrieval index profile also has its own tables of operations and capabilities. A compatible addition to one of these tables increments the minor version of that profile. It does not change the minor version of the base profile. An incompatible change makes a new identity, for example `aavanam/layer/v2`.

### `stale_inputs` does not name an object of a different scope

LYR-ISO-5 and LYR-ISO-6 correct a conflict between CHG-STL-4 and the isolation rules LYR-ISO-1 and LYR-ISO-2. The change applies only to a store that declares `aavanam/layer/v1`. No outcome of an earlier vector changes. A client can see these differences:

- A lock can have an input that only a layer of a different scope has. For a context with no layer, this is an input that only a layer has. The result is now `not_found` with one reason `unknown_ref` that names the lock. Before, the result was `not_in_context` with the root, or `ok` with an item that named the object.
- In a layered context, a lock with a root that has no counterpart gives the same result. Before, the reason was `not_in_context` with the root.
- To compare a lock of a layer, use a context with a layer of the same base and scope. Such a context gives the items, also if the layer is a later one.

### Minor version 1 of the retrieval index profile adds supplied vectors

Minor version 1 of `aavanam/semantic-index/v1` adds these elements (IDX-PRF-5):

- the method `aavanam/supplied-vectors/v1` and the field `vectors` of a `retrieval-index`;
- the request fields `vector` and `model` of `semantic_search`, and the reason `index_query_mismatch`;
- the request field `indexes` of `open_context`, for a context with a `layer`.

This is a compatible addition for 1.x. These are the reasons:

- A request or a descriptor with none of these elements keeps its result. An index with the method `aavanam/hashed-terms/v1` keeps its items and its scores.
- A store of minor version 0 gives `failed` with `unknown_field` for a descriptor with `vectors` and for a request with one of the new request fields. It does not give a different result that is `ok`.
- The minor version of the base profile does not change. A store that does not declare the profile still gives `unsupported` with `reserved_profile` for `semantic_search`.
- The network read binding has `semantic_search` from `api_minor` 3, if the store declares the profile (NET-SCP-1). This is a compatible change of `aavanam-read/v1` (NET-VER-2). A client reads `api_minor` and `operations` first (NET-CMP-2).

An index in a layered context needs the layer profile and the retrieval index profile (IDX-LAY-1). The vectors of `layers` whose names start with `index-` check it. A context with no `indexes` gives the results of minor version 0. The Go release 1.2.0 does not apply the layer to a stored context that has `indexes`. Thus do not let a 1.2.0 server or device store read the contexts that 1.3.0 writes with this field.

A release before 1.3.0 accepts the name `aavanam/supplied-vectors/v1` as an external method (IDX-MTH-2). From release 1.3.0, an index with this name has the form of IDX-VEC-1 and IDX-VEC-2.

Deprecation: as for the base profile, in the clauses of the profile document.

## The signed bundle profile

Status: stable. Identity: `aavanam/signed-bundle/v1` (document 26).

The profile has its own tables of reasons and operations (SGN-PRF-2, SGN-PRF-3). A compatible addition to one of these tables, or a new optional field of a statement or of a key set document, increments the minor version of the profile. A store of an earlier minor version refuses a statement or a key set document with a field that it does not know, with `failed` and `field_type`. An incompatible change makes a new identity, for example `aavanam/signed-bundle/v2`. These changes are incompatible:

- A change of the signed bytes (SGN-SIG-1) or of the signature rule (SGN-SIG-2, SGN-SIG-3).
- A new signature algorithm under the formats `aavanam-root-statement/v1` or `aavanam-statement-keys/v1`.
- A change of the order of the checks of an import (SGN-IMP-2).

The evidence:

- CI runs each vector of `statements` on the Python reference, on the Go backend and on the Go device store.
- The vectors do not examine each edge of the signature rule. `conformance/signature-cases.json` has these cases, with the tests of RFC 8032, section 7.1. `tests/test_statements.py` and the Go tests of `backend/signature` read the file, so the two signature checks agree on each case.
- The Go tests of `reference/device` check the `meta` rows of the trust state (SGN-DEV-1).

Minor version 1 of the profile adds the optional field `requires` of a statement, the reason `requirement_missing` and the requirement record of a device store (SGN-PRF-5, SGN-SET-2 to SGN-SET-5). This is a compatible addition, a new optional field of a statement and a new reason. A statement with no `requires` keeps its meaning. A store of minor version 0 refuses a statement with `requires`, with `failed` and `field_type`. Before a release, the record changed from one row for each pair (SGN-DEV-3) to one entry for each statement (SGN-SET-5, SGN-DEV-4). No release has the table `requirements`, so no store reads it.

Limits: the store only checks signatures. A statement does not show that a bundle is the newest one (SGN-STM-4). The Go function that returns the signed bytes is in an `internal` package. The Python function is `aavanam.store.signed_bytes`.

Deprecation: as for the base profile, in the clauses of the profile document.

## The device layout

Status: stable. Identity: `aavanam/device-sqlite/v1` (document 21).

The evidence:

- CI runs each vector on the device store of `reference/`, with the vectors of `reference/conformance/passing.txt` (`make check-device`). The vectors of `devices` import bundles into the two files and read them. The vectors `migration/device-delta-import-ok.json` and `migration/device-read-ok.json` open the two files of release 0.6.0 and read them.
- The vector `migration/device-read-only-refused.json` checks reads and the import refusal in read-only mode on the files of release 0.6.0. The other read-only vectors in `migration` check all other refusals in BUN-RO-3 and the check order in STS-MAL-5. The Go tests of `reference/device` and `reference/internal/devicetest` also check the tables, the column types and the file bytes.

Compatible additions: a later version of the layout can add a table or a `meta` row. The three `meta` rows of the trust state of signed bundles are such an addition (SGN-DEV-1). The tables `requirement_roots` and `required_roots` of the requirement record are another one (SGN-DEV-4). A reader of an earlier version does not read them. A store of the later version opens a file of an earlier version (DEV-MIG-1, DEV-MIG-5). A reader of an earlier version reads a file of a later version, as DEV-LAY-6 states for the table `context_ends`. The tables `word_docs` and `word_index` are also such an addition (DEV-FTS-6 to DEV-FTS-10).

In the device layout, the mode of BUN-RO-1 applies to both files (DEV-RO-1). The caller selects the mode at the open. Existing callers use the usual mode.

The output file can have catalog tables for candidates and publications (DEV-OUT-4). A store adds each table with its first row. An earlier output file with no catalog tables opens with an empty catalog.

The Go device store supports `aavanam/device-sqlite/v1` files. This includes files from before `context_ends`. The Python reference store supports its device and output files from release 0.5.0 and later. These files have SQLite `user_version` 0. Python can read files that have no `removal_epoch` or `removals` table. Both implementations need the `capabilities` column of `contexts` to read a saved context.

SQLite can create `-wal` and `-shm` files when it opens a write-ahead log database in a writable directory. DEV-RO-1 permits these files during a read-only open. The open fails if SQLite needs these files and cannot use or create them. A read-only open preserves the bytes of both database files.

An incompatible change of the layout makes a new identity, for example `aavanam/device-sqlite/v2` (DEV-PRF-1).

Deprecation: as for the base profile, in the clauses of document 21.

## The network read binding

Status: stable. Identity: `aavanam-read/v1` (document 22).

The evidence:

- CI runs each vector on the backend, in memory and on PostgreSQL (`make check-backend-mem`, `make check-backend-pg`). The adapter `conformance/backend_adapter.py` sends each call of an operation of NET-SCP-1 on the writer store over the binding, unless `AAVANAM_READ_HTTP` is `0`. CI does not set this variable. The test `test_reads_of_the_writer_go_over_http` of `conformance/test_backend_adapter.py` checks this route. It also checks the route of an unknown operation (NET-SCP-2) and of an operation that is not in the binding (NET-SCP-3).
- No vector cites a clause of document 22. The Go tests of `backend/api` and `backend/cmd/aavanam-server` check the limits, the description and the responses with no envelope (NET-LIM-1, NET-LIM-2, NET-LIM-3, NET-LIM-4, NET-VER-1, NET-TRN-4).

Compatible additions: a compatible change increments `api_minor`. It is a new operation in NET-SCP-1, a new field of the description, of an envelope or of an item, or a new reason code with a status of the status table (NET-VER-2). The path prefix `/v1` does not change. A client of `aavanam-read/v1` ignores a field that it does not know, and it treats an unknown reason code by its status (NET-CMP-1). Thus a client of 1.0.0 works with each later 1.x server.

The removal of a field, a change of a reason code or a change of the transport needs `aavanam-read/v2`, with the path prefix `/v2`.

Deprecation: as for the base profile, in the clauses of document 22. A deprecated operation stays in NET-SCP-1 and in the field `operations` of the description.

### The limit for the size of a result

`api_minor` 3 adds an optional limit for the size of a result (NET-LIM-3, NET-LIM-4) and the field `max_result_bytes` of the description (NET-VER-1). This is a compatible addition for 1.x. These are the reasons:

- The limit is a setting of the operator, as the values of `max_body_bytes` and `deadline_ms` are. A server MUST NOT declare it unless the operator sets it. Thus an upgrade alone changes no result.
- NET-VER-3 applies to a change of the contract. It does not apply to the value that an operator selects for a declared limit.
- The limit adds no status and no reason code. A result above the limit is `failed` with `incomplete_result`, which is in the base profile of 1.0.0. A client of 1.0.0 does not read it as an empty result (STS-SET-2).
- The new field is a compatible change (NET-VER-2). A client that does not know the field ignores it (NET-CMP-1).

An operator that sets the limit accepts that a large read can fail. The client can then send a smaller `limit`, if the operation has this field.

The Go field `api.Config.MaxResultBytes` is in a stable package. The flag `--max-result-bytes` is experimental.

### The default limit of a request body

After release 1.4.0, the default of `--max-body-bytes`, and of `MaxBodyBytes` for `api.Read` in `backend/api`, is 1 MiB. It was 16 MiB. The limit is a setting of the server (NET-LIM-1), so `aavanam-read/v1` does not change. These are the effects:

- A read request with a body of more than 1 MiB gives the HTTP status 413 after an upgrade, if the operator did not set the limit. An operator that needs larger requests sets `--max-body-bytes 16777216`, and then the server has the limit of release 1.4.0.
- A `read_many` with 1,000 references, its limit (CRD-MANY-4), has a body of less than 100 KiB. A query vector of 4,096 numbers (IDX-SRC-8) has a body of less than 25 KiB in its compact form.
- A client can read `max_body_bytes` from the description before it sends a large request (NET-VER-1).
- The limits of the write listener and of `api.Write` do not change.

### The limit for concurrent calls

From release 1.3.0, the read handler of `backend/api` limits the calls that run at one time. The default is 64. This limit is a setting of the server, and it is not a part of `aavanam-read/v1`. It adds no status, no reason code and no field of the description, and it does not change `api_minor`. A call above the limit waits, and the wait counts in the deadline of NET-LIM-2. Thus under load, an upgrade can give `deadline_exceeded` for a call that completed before. The operator then sets a larger limit. The Go field `api.Config.MaxCalls` and the constant `api.DefaultMaxCalls` are in a stable package. The flag `--max-calls` is experimental. The Go tests of `backend/api` check the limit.

## The filter metadata profile

Status: stable. Identity: `aavanam/filter-metadata/v1` (document 27).

The profile is a compatible addition for 1.x. It adds an OverlaySet root of a read context and the export field `with_filter_metadata` (FMD-ROT-1, FMD-EXP-1). It adds no kind, no descriptor field, no reason, no operation and no bundle field (FMD-PRF-2). Thus it does not change the tables or the minor version of the base profile. A store that does not declare the profile keeps each result of the base profile. CTX-OPN-1, BUN-EXP-1 and BUN-CLS-3 name document 27 only for a store that declares it. A store declares the profile over its stored data with no migration. A bundle of an export with the option is a bundle of `aavanam-bundle/v1`, so each 1.x store imports it.

The profile has its own minor version, at 0 (FMD-PRF-3). A compatible addition to the profile increments it. An incompatible change makes a new identity, for example `aavanam/filter-metadata/v2`. A change of the members of the OverlaySet of FMD-EXP-2 is incompatible, because it changes the revision of the OverlaySet and the roots of the bundle.

The evidence: CI runs each vector of `filter-metadata` on the Python reference. The Go backend and the Go device store declare the profile, and CI runs the same vectors on them. The vectors `filters/export-filter-metadata-unknown` and `filters/open-context-overlay-set-root` show the results of a store of the base profile.

Limits: an overlay of the OverlaySet can have keys that are not filter keys. The profile gives no rule for the values of these keys on a device store (FMD-EXP-4). The browser reader of `reference/browser` does not declare the profile.

Deprecation: as for the base profile, in the clauses of the profile document.

## The user store profile

Status: experimental. Identity: `aavanam/user-store/v1` (document 28), at minor version 1.

A store declares the profile in place of the base profile, so it changes no store of the base profile (USR-PRF-1). A 1.x release can change each part of the profile, also in a way that is not compatible. The CHANGELOG then names the change. The stored forms of `aavanam.user.UserStore`, of `reference/userstore`, of the browser module and of `backend/userpg` have no migration rule: a later release can refuse a file or a database of an earlier release. An application must not keep the only copy of its data in such a store.

The evidence: CI runs each vector of `user` on the Python reference, on the Go device module, on the browser module and on the backend in memory. It runs each of them but two on PostgreSQL. The tests in `tests/test_user_store.py` have two processes, a stop of a process in a commit, the refusal of a file of a different store and the bytes of the file after an erase. The tests in `reference/userstore` have the same cases for the Go file. The tests of the named stores in `reference/browser/test` have the refusal of a store of a different role and the bytes of the OPFS files after an erase. The tests in `backend/userpg` have four processes on one store, a connection that ends in a commit, a different process that gets the role of a lost writer, an erase and a restore beside other stores in one database, and the rows after an erase. The test `tests/test_user_exchange.py` restores a backup file of the Go device module on PostgreSQL, and the reverse.

The sealed form (USR-SEA-1) is in the Python reference, in `reference/userstore` and in the browser module. The backend has only the plain form, and its API takes no key. On PostgreSQL, `cleanup` stays `pending` after the first erase, because the package cannot see when the files of the server lose the erased bytes. It uses the exception of USR-SEA-10: the cleanup is a duty of the operator. [The backup guide](how-to/back-up-and-restore.md#the-cleanup-after-an-erase) gives it, with the command `aavanam-user-cleanup`. [The same guide](how-to/back-up-and-restore.md#encryption) gives each place that is not encrypted. The command, its report form `aavanam/user-cleanup/v1` and the Go function `userpg.CleanUp` are experimental. Thus the vectors `user/erase-cleanup` and `user/erase-cleanup-lost` do not apply to the backend on PostgreSQL. The fixed bytes of `conformance/user-seal/` come from a different tool, and the three implementations give the same bytes. Each vector of `user` also runs on the sealed form of the three. The tests in `tests/test_user_seal.py`, `reference/userstore` and `reference/browser/test` look for known content in each file of the store before and after an erase. They also have a wrong key, a changed content, a content of a different row or store, an erase with an open reader (Python and Go), a stop in an erase (Go), a close during an operation (browser), the limit of the seals and a change of the key. No person with knowledge of cryptography outside this project examined the form yet.

What the sealed form stops: a person who has only the files cannot read the type or the bytes of a value, an input or a decision, and a changed or moved content gives `storage_error`. What it does not stop (USR-SEA-2, USR-SEA-8):

- This person can read the keys, the links, the states, the numbers, the sizes and the times.
- It does not show that the files are the newest copy. It does not find a deleted row, a changed state or a changed counter.
- A person who can write to the files can remove a link. An erase then does not select the content behind this link.
- A person who has the key, or who can read the memory of the process, can read the content.
- If an application uses one key for two stores, a person who can write to the files can put the file of one store in the place of the other. The store then opens and gives the content of the wrong store. Use a different key for each store (USR-SEA-3): the open then gives `KeyRefused`.
- After a change of the key, a person who has the earlier key and an earlier copy can open the content, also content that the store seals later. In that case, restore a backup into a new store with a new key (USR-BAK-14).

The Python reference has a small AES-256-GCM, because the Python standard library has none. It is for the conformance vectors only. Do not use it for real data: its time depends on the key and on the content.

Minor version 1 adds the operations `user_export` and `user_restore` (USR-BAK-14), the operation `user_supersede` (USR-WRT-7), the sealed form and the fields `cleanup` and `superseded_by`. A store at minor version 0 gives `unsupported` with `unsupported_operation` for the three operations. The Python reference, `reference/userstore`, the browser module, `backend/userpg` and the storage in memory have them.

`user_supersede` makes a store read only after a restore on a second device. These rules apply:

- In a store file, this state changes the form version of the file. An earlier release does not open such a file, so it cannot write in it. The form version of all other files does not change.
- On PostgreSQL, the package `backend/userpg` has the schema change 2, which adds two columns. `userpg.Open` applies it. After that, a program with an earlier release does not open the database. Stop these programs before the update.
- A device that does not get the newer generation stays writable (USR-WRT-9).

The cipher of the backup file (USR-BAK-12) has standard parts, but it is not a standard mode. No person with knowledge of cryptography outside this project examined the construction. A review by such a person is necessary before an application uses it for real data. The fixed files of `conformance/user-backup/files.json` come from a different tool, and the Python reference, `backend/core/user` and the browser module give the same bytes. The cipher of the Python reference is for the conformance vectors only. These limits apply:

- An export and a restore keep the full body in memory. In one test of the Go device module, with a body of 255 MB, an export had a peak of 1.5 GB of memory and a restore had a peak of 2.6 GB. Thus the limit of USR-BAK-4 is not a size that each device can use. An application for a telephone keeps its store much smaller and does its own test. [The design note](design/user-store-encryption.md#measurements) gives the numbers.
- A person with no key can see the format and the size of a file (USR-BAK-11).
- A backup does not show that it is the newest one (USR-BAK-15).

## The Go module APIs, the server flags and the environment variables

The Go tools read a tag `v1.X.Y` as a promise of compatibility for each exported package of the module: a 1.x release keeps each exported identifier, and an incompatible change needs the module path `/v2`. This project keeps this promise for the stable packages below. The vectors check these packages through the drivers `aavanam-conform` and `aavanam-device`.

| Package | Status | Reason |
|---|---|---|
| `backend/pg` | Stable | The PostgreSQL storage: `Open`, `Migrate` and the methods of `Store` |
| `backend/api` | Stable | The handlers of the read binding and of the write listener, and their `Config`. `Registry`, the registry of each operation of the core for `ops.New` |
| `backend/core/ops` | Stable | `Store`, `New`, `NewRegistry`, `Registry`, `Role`, `Store.Call`, `Session`, `Reader`, `Tx`, `Storage` and `Validator`. The stable entry points use these types |
| `backend/core/envelope` | Stable | The result envelope of `Store.Call` (document 03) |
| `backend/core/jsontext` | Stable | The JSON value of `Store.Call` |
| `backend/core/kinds` | Stable | The kind registry and `Profiles`, which `ops.New` and `ops.Store` use |
| `backend/core/canon` | Stable | The canonical form and the reference digest (IDN-CAN-1, IDN-CAN-2) |
| `backend/signature` | Stable | The signed bytes and the signature check of the signed bundle profile: `SignedBytes`, `ValidPublicKey`, `PublicKey`, `Verify` and `Passes` (SGN-SIG-1 to SGN-SIG-3) |
| `reference/device` | Stable | The device store: `Create`, `Open`, `OpenReadOnly` and the methods of `Store` |
| `backend/core/check`, `backend/core/text` | Experimental | Operations of the core that `reference/device` also uses. `ops.Store.Call` is their stable entry point |
| `backend/core/user`, `reference/userstore`, `backend/userpg` | Experimental | The user store profile (document 28), its SQLite file and its PostgreSQL storage |
| `backend/core/memstore`, `backend/core/storagetest` | Experimental | A storage and a test suite for tests |
| `backend/client` | Experimental | The Go client of the network read binding (#330). It checks each descriptor and each payload against its digest |
| `backend/diagnostics` | Experimental | The optional diagnostic events of a store (#347). [design/diagnostics.md](design/diagnostics.md) gives the schema |
| `backend/conformance` | Experimental | The line protocol between the runner and a driver |
| `backend/bench/measure`, `backend/bench/suite`, `backend/bench/synth`, `backend/bench/observer` | Experimental | The budget bench, and the bench of the diagnostic observer |

Release 1.3.0 adds the optional interfaces `ops.ContextSourceReader` and `ops.SelectiveReader` of a storage. `ops.Reader` does not change. A storage without them gives the same results with more reads.

Release 1.4.0 adds the optional interfaces `ops.Conditions` and `ops.ConditionsTx` of a storage, for a candidate with a condition and for required names. `ops.Reader`, `ops.Tx` and `ops.Validator` do not change. A storage without the interfaces gives `unsupported` with `capability_unavailable` for a `create_candidate` with `expected_heads`. `Store.AcceptHeads` registers a validator that knows a condition. `Reader.Candidate` does not give a candidate with a condition.

Release 1.4.0 adds the optional interface `ops.BlobPresence` of a storage, for `read_many`. `ops.Reader` does not change. A storage without it gives the same results, but the store then reads the payload bytes also for a request with `descriptors_only`.

After release 1.4.0, `backend/core/ops` has the optional interface `ops.WordIndex` of a storage, for the word rule `aavanam/text/v2`. `ops.TextIndex` does not change. A storage without the new interface gives the same results, but a search with this rule scans the bytes of each candidate.

An application that embeds the store uses only stable packages: `api.Registry` gives the operations, `pg.Open` gives the storage, and `ops.New` makes the store. `backend/pg` is the only stable storage. `backend/core/memstore` stays experimental.

`backend/core/ops` also exports helpers that the operations of the core use, for example `Fail` and `IsRef`. The Go promise applies to them too, so a 1.x release keeps them.

The experimental packages above are exported only because the module `reference` imports them. A package in an `internal` folder of the module `backend` cannot have an importer in a different module. Thus these 9 packages cannot move to an `internal` folder while `reference` imports them. Each one has a package comment that states this.

An experimental package in a module with a `v1` tag is in conflict with the Go promise. A 1.x minor release can change such a package, and CHANGELOG.md names each change. Do not import an experimental package from a different module. Only the module `reference` of this project imports them. `backend/client` and `backend/diagnostics` are for applications, and the same change rule applies to them. The field `ops.Store.Observer` and the option `--diagnostics` of `aavanam-server` are experimental, as `backend/diagnostics` is. A store with no observer does not depend on them.

These packages are not importable from a different module, so the Go promise does not apply to them:

- The packages in `internal` folders: `backend/internal/read`, `backend/internal/write` and `backend/internal/transfer` (the other operations of the core), `backend/core/internal/doctable` and `reference/internal/devicetest` (tests only).
- Each command (`cmd/` and `bench`).

The other parts of this contract are experimental:

- The flags of the command `aavanam-server`. The command `aavanam-server -h` lists them.
- The environment variable `AAVANAM_PG_DSN` of `aavanam-server`.
- The commands, flags and environment variables of the conformance drivers `aavanam-conform` and `aavanam-device`.

No vector checks a flag or a variable. Thus a 1.x minor release can change or remove one. CHANGELOG.md names each such change. A patch release does not change them.

The integrity check is a compatible addition for 1.x. It adds three commands: `python3 -m aavanam.integrity`, `aavanam-check` and `aavanam-device-check`. They add no operation, no field and no reason code, and they change no clause. The commands only read a store. The report form `aavanam/store-check/v1`, the options of the commands, and the Go declarations `storecheck`, `pg.OpenReadOnly`, `(*pg.Store).Snapshot` and `(*device.Store).CheckIntegrity` are experimental. A later 1.x release can change them. The guide is [docs/how-to/check-a-store.md](how-to/check-a-store.md).

## The Python API of the reference store

The reference store in `src/aavanam` shows that the spec can be built and that the vectors pass (constitution, principle 9). The package is not on a package index.

The adapter `conformance/store_adapter.py` runs each vector through these entry points. They are stable:

- `aavanam.Store(path, role=..., output_path=..., profiles=...)`, and the attribute `output` of a device store.
- `Store.call(operation, request)`. The request and the result have the forms of the base profile and of the declared profiles, so their rules are the rules of these contracts.
- `Store.gate(collection)` (PUB-GAT-1) and `Store.close()`.
- `aavanam.store.raw_form(bundle)` (BUN-RAW-3).
- The exception `aavanam.store.UnsupportedStore`, with its attribute `reason` (MIG-STG-7).

Each other part of the Python API is experimental, for example the arguments `debug` and `device` of `Store`, the attribute `clock` and each other module. The SQLite layout of the store file is experimental too. A 1.x minor release can change these parts, and CHANGELOG.md names each such change. A later 1.x release opens a store file of an earlier 1.x release (MIG-VER-1).

The module `aavanam.client` is new in release 1.3.0. It is a client of the write socket of `aavanam-server`, and it is experimental. No conformance vector checks it. `tests/test_client.py` checks its faults and refusals. CI also runs the groundgate store vectors through it (`make check-client-mem`, `make check-client-pg`). `ReadClient` of the same module is the client of the read socket (#335). It is experimental too. The same two targets run each operation of the network read binding through it.

## Support period

- The newest minor release of the newest major version gets patch releases. A patch release corrects a fault. It adds no feature and changes no contract.
- After a new minor release, the earlier minor release gets no patch release. An upgrade to the newest minor release keeps each stored form and each bundle of an earlier 1.x release (document 25).
- After the release of 2.0.0, the last 1.x minor release gets patch releases for security faults for 6 months.
- An experimental contract has no support period after the next minor release.
