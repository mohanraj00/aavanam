# Check the integrity of a store

This page describes three commands that are new after release 1.0.0. The commands are not operations of the contract. They use these clauses: [document 01](../contracts/01-identities-and-native-mappings.md), IDN-CAN-2, [document 02](../contracts/02-kinds-and-typed-references.md), KND-DEP-3, [document 06](../contracts/06-evidence-and-relations.md), REL-RMV-7 and REL-RMV-8, and [document 11](../contracts/11-bundles-and-closure.md), BUN-IMP-8 and BUN-IMP-9.

## Problem

A store can hold the only copy of some bytes. A reference names a payload by its digest, and a write checks the bytes that it receives. No operation reads the stored payloads again. Thus a silent change of the stored bytes shows only at the first read of those bytes.

The check reads the stored bytes again and gives a report. It does not repair a store.

## Rules of the check

1. The check reads each payload that the store keeps. It calculates the SHA-256 digest of the bytes, and it compares the digest with the digest that names the payload.
2. The check reads the descriptor of each object, and it finds each payload digest that the descriptor names. If the store does not have the bytes of a digest, the check looks for a deferred record of the digest (BUN-IMP-9). With a record, the payload is a withheld payload. Without a record, the payload is a missing payload.
3. The check follows the references of each snapshot (KND-DEP-3). If the store does not have an object that a reference names, the check looks for the removal record of the object (REL-RMV-7). With a record, the object is a removed object, and the check follows its kept references (REL-RMV-8). Without a record, the object is a missing object.
4. A withheld payload and a removed object are not problems. The report counts them apart.
5. The check does not write. It reads one state of the store in one read transaction.

## Bound

Without a bound, the check reads each object and each payload of the store, also a payload that no object names.

A bound limits the check to the snapshots of one collection, or to the snapshots of the collections of one section. The check then reads only those snapshots, the objects of their references and the payloads that those objects name. Use a bound to run the check in parts. A check with a bound does not read an object that no snapshot of the bound names.

## Report

The report is one JSON object. Its keys are in ascending order.

```json
{
  "counts": {
    "objects": 8,
    "payloads": 4,
    "removed": 0,
    "snapshots": 1,
    "withheld": 0
  },
  "format": "aavanam/store-check/v1",
  "problems": [],
  "scope": {
    "collection": "sample-catalog"
  }
}
```

| Field | Value |
|---|---|
| `format` | `aavanam/store-check/v1` |
| `scope` | `{}` without a bound, or one field: `collection` or `section` |
| `counts.snapshots` | The snapshots of the bound, or each snapshot of the store |
| `counts.objects` | The objects whose descriptors the check read |
| `counts.payloads` | The payloads whose bytes the check read |
| `counts.withheld` | The withheld payloads |
| `counts.removed` | The removed objects that a snapshot of the check names |
| `problems` | One item for each problem, or an empty list |

Each item of `problems` has the field `problem` and two other fields:

| `problem` | Fields | Meaning |
|---|---|---|
| `payload_mismatch` | `digest`, `found` | The stored bytes of `digest` have the digest `found` |
| `missing_payload` | `digest`, `ref` | The object `ref` names `digest`, and the store has no bytes and no deferred record for it |
| `missing_object` | `ref`, `from` | The object `from` has a reference to `ref`, and the store has no object and no removal record for it |

The items are in the order of this table. Items with the same `problem` are in ascending order of `digest` or `ref`. If more than one object names a missing payload, `ref` is the first of them in ascending order.

Each command gives one of these exit statuses:

| Exit status | Meaning |
|---|---|
| 0 | The report has no problem |
| 1 | The report has one problem or more |
| 2 | The check did not run. The command prints the cause on the standard error output, and it prints no report |

## Commands

### A store file of the Python reference

```sh
python3 -m aavanam.integrity library.db
python3 -m aavanam.integrity library.db --collection sample-catalog
python3 -m aavanam.integrity library.db --section evidence
```

The command opens the SQLite file in read-only mode. It does not make a file, and it does not change the schema of an earlier release.

For the file of a local output store, give the file of its device store in `--device`:

```sh
python3 -m aavanam.integrity output.db --device device.db
```

The check then reads the objects and the payloads that the local output file keeps. An object or payload bytes of the device file are not missing for the local output store (BUN-IMP-8). Without `--device`, the report shows them as missing.

### The server storage in PostgreSQL

Build the command from the folder `backend`:

```sh
go build -o aavanam-check ./cmd/aavanam-check
AAVANAM_PG_DSN='postgres://...' ./aavanam-check
AAVANAM_PG_DSN='postgres://...' ./aavanam-check --section evidence --deadline 30m
```

The command reads the DSN from `AAVANAM_PG_DSN`, as `aavanam-server` does. It sets `default_transaction_read_only` for its connections, and it reads the store in one `REPEATABLE READ` read-only transaction. Thus the check can run while `aavanam-server` writes, and the report describes one state of the store.

The command applies no schema change. If the database does not have the schema version of the command, the check does not run. Use the command of the same release as the `aavanam-server` that wrote the database.

A long read transaction delays the cleanup of old row versions in PostgreSQL. For a large store, use a bound, or run the check on a restored copy of the database.

### A device store

Build the command from the folder `reference`:

```sh
go build -o aavanam-device-check ./cmd/aavanam-device-check
./aavanam-device-check --dir /var/lib/library-app
./aavanam-device-check --dir /var/lib/library-app --store output --collection sample-notes
```

`--dir` is the directory of `device.sqlite` and `output.sqlite`. `--store` selects the device store (the default) or the local output store. The command opens the two files without write access (DEV-RO-1 of [document 21](../contracts/21-device-stores.md)), and it does not change their bytes. SQLite can make the `-wal` and `-shm` files of a database file in the directory.

A device store has no sections and no removal records. Thus the command has no `--section` option, and `counts.removed` is 0.

The check of the local output store reads the objects and the payloads that the local output store keeps. An object or payload bytes of the device store are not missing for the local output store (BUN-IMP-8).

## Procedure

1. Run the command of the store. Give a bound if the store is large.
2. If the exit status is 0, the checked part of the store is complete.
3. If the exit status is 1, keep the report. For each `payload_mismatch` and `missing_payload`, get the bytes of `digest` from a backup or from the source of the data. For each `missing_object`, get the descriptor of `ref` from a backup.
4. Do not write to the storage with a tool that is not the store. Restore the storage from a backup, or import a bundle that has the missing content.
5. Run the command again.

## Limits

- The report form `aavanam/store-check/v1` and the options of the commands are experimental. A later 1.x release can change them.
- The check compares bytes with digests. It does not do the other checks of a write, for example the schema of a descriptor or the ranges of an excerpt.
- The check does not read the derived data of a store, for example a closure cache or a text index.
