# Status

This page describes release 1.4.0. Version 1.4.0 is the current version. The specification has 28 contract documents in the `normative` state. Document 25, the migration rules between versions, is new in version 1.0.0 (#159). Document 26, the signed root statement of a bundle, is new in version 1.1.0 (#197). Document 27, the filter metadata profile, is new in version 1.1.0 (#203). Document 28, the user store profile, is new in version 1.4.0 and experimental (#318). [COMPATIBILITY.md](COMPATIBILITY.md) tells which contracts are stable. No topic is in the `draft` state (#146). The reference implementation in `src/`, the backend in `backend/` and the device store in `reference/` each pass all conformance vectors of the other profiles. The device module and the browser module also pass the vectors of the user store profile. The backend does not have this profile (`conformance/pending-go.txt`). The null implementation fails, as it must.

## Implementations

Each implementation passes all the conformance vectors. The count comes from the vector files. A Go implementation passes each vector of its lists, and its lists have each vector. `conformance/pending-go.txt` names the vectors that a Go implementation does not pass yet. It names no vector now. `make check` fails if a vector is in no list of an implementation and not in the pending file, or if a list holds a vector twice.

| Implementation | Result | Command |
|---|---|---|
| Reference, Python over SQLite | All vectors | `make check` |
| Backend, storage in memory | All vectors, in two lists | `make check-backend-mem` |
| Backend, PostgreSQL 17 and 18, reads over HTTP | All vectors | `make check-backend-pg` (needs `AAVANAM_PG_DSN`) |
| Device store, SQLite with FTS5 | All vectors | `make check-device` |

The lists are `backend/conformance/passing.txt`, `backend/conformance/passing-mem-core.txt`, `backend/conformance/passing-mem-read.txt` and `reference/conformance/passing.txt`. The vectors have no measured size or time numbers. The budget bench gives these numbers for one machine. [docs/bench.md](bench.md) gives the commands, the CI rule and the first run.

## Done

Release 0.6.0 has the base profile at minor version 14, the producer section (document 19), the device store and the read binding (documents 21 and 22), the layer (document 23) and the retrieval index (document 24). [CHANGELOG.md](../CHANGELOG.md) gives the contents and the known limits of each release. [docs/operations/](operations/README.md) gives one page for each operation.

Release 1.0.0 adds:

- The compatibility statement: [COMPATIBILITY.md](COMPATIBILITY.md) gives the release tags, the Go module paths and the status of each public contract, with the change rules of the 1.x series (#160).
- Migration between versions: a later release opens a store file, a database and the files of a device store that an earlier release of the same major version wrote, and it imports a bundle of that release (document 25, #159). The release store `0.6.0` in `fixtures/releases/` has the data that release 0.6.0 wrote, and 13 vectors read it on the reference store, the backend and the device store. A device store does not change a file of an earlier layout at the open (DEV-MIG-4).

Release 1.1.0 adds:

- The signed root statement of a bundle (document 26, #197): a device store with a root key checks the Ed25519 signature and the roots of each bundle before it imports it. The Go package `backend/signature` gives the signed bytes and the signature check (#217). A statement can name the roots that its roots require, and `activate_set` refuses a set without them (#227).
- The filter metadata profile (document 27, #203): a filtered export can carry the overlays of the filter keys of the matched units, so a device store can filter the units of a filtered bundle again.
- The user store profile (document 28, #318): a separate store of the changed records of one user. It has revisions, requests with an intent and a receipt, a writer role with an end time, and an erase of a key that follows the declared links. The Python reference (`aavanam.user.UserStore`), the Go device module (`reference/userstore`), the browser module and the backend have it. In the backend, `backend/userpg` keeps the stores of many users in one PostgreSQL database, with one writer for each store also from different server processes (#322). The command `aavanam-user-cleanup` does a part of the cleanup after an erase there (#391). A backup file of the device module restores there, and the reverse. It is a Go API: `aavanam-server` has no operation of the profile. The Python reference, the Go device module and the browser module also have the sealed form, which encrypts the content with a key of the application (USR-SEA-1, #366, #367). The cipher of the Python reference is for the conformance vectors only. The backend has only the plain form. The profile has an encrypted backup file with the operations `user_export` and `user_restore`, and `user_supersede` makes the earlier store read only after a move (USR-BAK-1, USR-WRT-7, #321). The Python reference, the Go device module and the backend have them. The browser module does not have them. No person with knowledge of cryptography outside this project examined the two constructions.
- The active set of a device store (#211), a read-only mode of the device store (#180), the no-bound value of a range (#198), the filter field `contains_any` (#199), a filter of `search_text` (#204) and the operation `stale_inputs` (#201, #264). The base profile is at minor version 23.
- A reference reader of the device store for a web browser in `reference/browser/` (#228), an integrity check command for each store (#202), a backup and restore guide for PostgreSQL (#202), and the write service and bundle server examples (#210, #212).
- Security fixes of the server sockets (#193, #194) and of the Python store (#152, #192).

Release 1.2.0 adds:

- The lists of the objects and the logs of a producer section: the operations `producer_keys` and `producer_logs` (document 19, #273). The base profile is at minor version 24. The chained-log adapter has the listing calls of the groundgate `Listing` protocol.
- A store in memory for `aavanam-server`, with `--storage mem` (#274).
- The forward of `import` and `build_inputs` in the write service example (#275).

Release 1.3.0 adds:

- The retrieval index method `aavanam/supplied-vectors/v1` and the indexes of a layered context (document 24, #287). The retrieval index profile is at minor version 1, and the network read binding has `semantic_search` from `api_minor` 3.
- A limit for the concurrent calls of the read listener (#298) and an optional limit for the size of a result (document 22, #304).
- A Python client of the write socket (#284).
- Less work for the same results: the storage queries of the first read of a layered context (#308), the failed filter checks of the Go stores (#302) and the closure walks of the device store (#299).
- An activation record with `requires` in the activation mapping example (#281).

Release 1.4.0 adds:

- The operation `read_many`, which reads up to 1000 members of a read context in one call (document 20, #337). The network read binding has it from `api_minor` 4.
- The check of the stored descriptors before the first listing in a read context (document 08, #331).
- The condition of a candidate on the heads of other collections, and the required names of a target collection (document 13, #336). The base profile is at minor version 26.
- The optional table extension of admitted facts (#325).
- The experimental user store profile `aavanam/user-store/v1`, in the Python reference, the device module, the browser module and the backend (document 28, #318, #322).
- A Python client of the read socket (#335) and a Go client of the network read binding (#330).

## Next

- Integrations with producers and consumers. An implementation that integrates with a host application uses the tech spec of that application (constitution principle 9).

GitHub issues own the current work. The counts in [README.md](../README.md) come from the checks.
