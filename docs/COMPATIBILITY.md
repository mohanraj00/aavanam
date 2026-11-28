# Compatibility statement for 1.0.0

This statement applies from release 1.0.0. It tells which public contracts of the project are stable, what a later 1.x release can change, and what needs a new major version. [SPEC.md](../SPEC.md) has authority over this statement. The conformance vectors have authority over the claims (constitution, "Specification and conformance").

## Terms

- A release has a version `X.Y.Z`. `X` is the major version, `Y` is the minor version and `Z` is the patch version.
- A contract is stable if each 1.x release keeps it, and only a new major version can make an incompatible change of it. Each stable contract has conformance vectors in [conformance/vectors/](../conformance/vectors/) that cite its clauses or its profile.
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

## Contracts

| Contract | Identity | Status | Vector folders |
|---|---|---|---|
| The base profile, at minor version 14 or later | `aavanam/base/v1` | Stable | Each folder of `conformance/vectors/` except `layers` and `retrieval` |
| The bundle forms of document 11: the full form, the delta form and the raw form | `aavanam-bundle/v1`, `aavanam-bundle-raw/v1` | Stable | The full form: `filters`, `redistribution`, `regressions`. The delta form: `devices`, `filters`, `migration`. The raw form: `devices`, `migration` |
| The layer profile (document 23) | `aavanam/layer/v1` | Stable | `layers` |
| The retrieval index profile (document 24) | `aavanam/semantic-index/v1` | Stable | `retrieval` |
| The device layout (document 21) | `aavanam/device-sqlite/v1` | Experimental | None |
| The network read binding (document 22) | `aavanam-read/v1` | Experimental | None |
| The Go module APIs of `backend` and `reference`, the server flags and the environment variables | None | Experimental | None |
| The Python API of the reference store (`src/aavanam`) | None | Experimental | None |

The folder `migration` also has the vectors of document 25. They read the stored forms and the bundles of release 0.6.0 (MIG-VER-1, MIG-TRF-1).

### Rules for each 1.x release

Each 1.x release keeps these:

- The normative clauses of each stable contract. A change of the meaning of a normative clause withdraws the clause and adds a new clause (SPEC.md, "Clause IDs"). A 1.x release does this only for a compatible change, or to correct a fault in the spec. CHANGELOG.md names the clause and the affected vectors.
- The canonical form of a descriptor and the reference digests (IDN-CAN-1, IDN-CAN-2).
- The outcomes of the vectors of each stable contract. A changed vector keeps its reason and its old version in the history (constitution, "Specification and conformance").
- The migration rules of document 25. A 1.x release opens a stored form that an earlier 1.x release wrote, and it imports a bundle of that release.

## The base profile

Status: stable. Identity: `aavanam/base/v1`, at minor version 14 or later.

Compatible additions: a new kind, a new optional field, a new operation, a new reason with a status of the status table, and a new capability. Each compatible addition increments the minor version of the profile (SPEC.md, "Profiles and versions"). A descriptor of each minor version has the profile identity `aavanam/base/v1`.

A new major version `aavanam/base/v2` is necessary for these changes:

- The removal or a change of the meaning of a kind, a field, an operation, a status or a reason.
- A new status. The status set is closed (STS-SET-1).
- A change of the canonical form or of the reference digests.

Deprecation: CHANGELOG.md and the clause of the element mark the element as deprecated. Each later 1.x release keeps it with the same meaning. Only `aavanam/base/v2` can remove it.

Support period: see "Support period".

## The bundle forms

Status: stable. Identities: `aavanam-bundle/v1` for the full form and the delta form, and `aavanam-bundle-raw/v1` for the raw form (document 11).

Compatible additions: a new optional field of the bundle, as BUN-MAN-1 lists. Such a field is a part of the base profile, so it increments the minor version of the base profile (MIG-TRF-2). A bundle with no such field keeps its meaning.

Direction:

- A bundle and a raw bundle that a 1.x release exports import on each later 1.x release, a delta bundle included (MIG-TRF-1).
- A bundle with a field of a later minor version does not import on an earlier release. The result is `failed` with `field_type` (MIG-TRF-2).

A change of the meaning of a field, or the removal of a field, needs a new format identity, for example `aavanam-bundle/v2`. Without a declared transformation, an import of such a bundle gives `failed` with `field_type` (MIG-MAJ-2).

Deprecation: as for the base profile.

## The layer profile and the retrieval index profile

Status: stable. Identities: `aavanam/layer/v1` (document 23) and `aavanam/semantic-index/v1` (document 24).

Each profile has its own tables of kinds, fields and reasons (LYR-PRF-2, LYR-PRF-3, IDX-PRF-2 to IDX-PRF-4). The retrieval index profile also has its own tables of operations and capabilities. A compatible addition to one of these tables increments the minor version of that profile. It does not change the minor version of the base profile. An incompatible change makes a new identity, for example `aavanam/layer/v2`.

Deprecation: as for the base profile, in the clauses of the profile document.

## The device layout

Status: experimental. Identity: `aavanam/device-sqlite/v1` (document 21).

No vector cites a clause of document 21. The device store of `reference/` passes the vectors of `reference/conformance/passing.txt`, but these vectors check the operations of the base profile. They do not check the tables, the column types or the files of the layout. The Go tests of `reference/device` check the layout.

Rules that apply now:

- An incompatible change of the layout makes a new identity, for example `aavanam/device-sqlite/v2` (DEV-PRF-1).
- A later version of the layout can add a table or a `meta` row. A store of the later version opens a file of an earlier version (DEV-MIG-1, DEV-MIG-2).
- The open of the two files and a call that writes no row do not change the content of the files (DEV-MIG-4).

Because the contract is experimental, a 1.x minor release can withdraw a clause of document 21 and add a different clause. CHANGELOG.md names each such change. The contract becomes stable when vectors cite its clauses.

## The network read binding

Status: experimental. Identity: `aavanam-read/v1` (document 22).

No vector cites a clause of document 22. By default, the backend adapter sends each call that does not write content over the binding (`AAVANAM_READ_HTTP`), so the vectors of the base profile use the transport. But no vector checks the limits, the description or the responses with no envelope (NET-LIM-1, NET-LIM-2, NET-VER-1, NET-TRN-4). The Go tests of `backend/api` check them.

Rules that apply now:

- A compatible change increments `api_minor`: a new operation in NET-SCP-1, a new field of the description, of an envelope or of an item, and a new reason code with a status of the status table (NET-VER-2). The path prefix `/v1` does not change.
- A client of `aavanam-read/v1` ignores a field that it does not know, and it treats an unknown reason code by its status (NET-CMP-1). Thus a client of 1.0.0 works with each later server of `/v1`.
- The removal of a field, a change of a reason code or a change of the transport needs `aavanam-read/v2`, with the path prefix `/v2`.

Because the contract is experimental, a 1.x minor release can change the limits and the defaults of the listener. CHANGELOG.md names each such change. The contract becomes stable when vectors cite its clauses.

## The Go module APIs, the server flags and the environment variables

Status: experimental.

This contract has these parts:

- The exported identifiers of the Go modules `github.com/mohanraj00/aavanam/backend` and `github.com/mohanraj00/aavanam/reference`.
- The flags of the command `aavanam-server`. The command `aavanam-server -h` lists them.
- The environment variable `AAVANAM_PG_DSN` of `aavanam-server`.

The commands `aavanam-conform` and `aavanam-device` are conformance drivers. Their commands, flags and environment variables are not a public contract.

No vector checks a Go identifier, a flag or a variable. Thus a 1.x minor release can change or remove one. CHANGELOG.md names each such change. A patch release does not change them.

The Go tools read a tag `v1.X.Y` as a promise of compatibility in the module path. This statement does not make that promise for the Go API. Use an exact version of each module, and read CHANGELOG.md before an upgrade.

## The Python API of the reference store

Status: experimental.

The reference store in `src/aavanam` shows that the spec can be built and that the vectors pass (constitution, principle 9). Its Python API, the request and result forms of `Store.call` and the SQLite layout of its store file can change in a 1.x minor release. CHANGELOG.md names each such change. A later 1.x release opens a store file of an earlier 1.x release (MIG-VER-1). The package is not on a package index.

## Support period

- The newest minor release of the newest major version gets patch releases. A patch release corrects a fault. It adds no feature and changes no contract.
- After a new minor release, the earlier minor release gets no patch release. An upgrade to the newest minor release keeps each stored form and each bundle of an earlier 1.x release (document 25).
- After the release of 2.0.0, the last 1.x minor release gets patch releases for security faults for 6 months.
- An experimental contract has no support period after the next minor release.
