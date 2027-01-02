# Back up and restore the server storage

This page describes the PostgreSQL storage of `aavanam-server`. It is new in release 1.1.0. It uses these clauses: [document 25](../contracts/25-migration.md), MIG-VER-2, MIG-STG-1 and MIG-STG-4, and [document 06](../contracts/06-evidence-and-relations.md), REL-RMV-4. The last step of a restore is the integrity check of [check-a-store.md](check-a-store.md).

## Problem

A store can hold the only copy of some bytes. The operator of the store needs a backup that has all the data of the store at one point, and a restore that the operator can prove.

The project gives no backup tool and no schedule. The operator owns them. This page gives the data of a backup, the consistent point and the steps.

## The data of a backup

`aavanam-server` keeps all its data in one PostgreSQL database. It keeps no store data in a file. An application can also have user stores in a database: see "User stores".

| Data | Tables |
|---|---|
| The descriptors and their references | `objects`, `edges` |
| The payload bytes | `payloads` |
| The records of withheld payloads | `deferred` |
| The catalog: candidates, heads, publications, gates, required names and sections | `candidates`, `conditional_candidates`, `heads`, `publications`, `gates`, `required_heads`, `sections`, `collection_locks` |
| The removal records | `removals`, `removal_epoch` |
| The producer records | `producer_objects`, `producer_entries`, `producer_removals` |
| The read contexts | `contexts`, `context_members` |
| The schema version | `schema_migrations` |
| Derived data (MIG-STG-4) | `closures`, `text_tokens`, `word_tokens`, `table_heads`, `table_rows` |

The table list is the list of this release. A later release can add a table.

A backup must have the full database: each table, each function and each trigger. Do not make a backup of some tables only. The tables refer to each other, the triggers protect the kept data, and `schema_migrations` tells a later release which schema changes the database has (MIG-STG-1).

## The consistent point

The payload bytes and the descriptors are in the same database. Thus one snapshot of the database is one consistent point for the two.

`pg_dump` reads one snapshot of the database. It can run while `aavanam-server` writes. The backup then has the state of the store at the start of the dump, and it has no part of a later write.

A physical backup of PostgreSQL, with its base backup and its write-ahead log, also gives a consistent point. Use the backup procedure of PostgreSQL for it. Do not copy the files of the data directory of a server that runs. The example of this page uses `pg_dump`.

## Back up

1. Use `pg_dump` of the major version of the server, or of a later version.
2. Make the dump in the custom format:

   ```sh
   pg_dump --format=custom --no-owner --file=library.dump --dbname=library
   ```

3. Keep the version of `aavanam-server` with the dump.
4. Optional: run `aavanam-check` on the database, and keep the report with the dump. If no write occurred between the dump and the check, the report of the restored store is equal to this report.

## Restore

1. Make an empty database. Do not restore into a database that has a store.

   ```sh
   createdb library_restored
   ```

2. Restore the dump in one transaction. If a step fails, the database stays empty.

   ```sh
   pg_restore --no-owner --exit-on-error --single-transaction --dbname=library_restored library.dump
   ```

3. Run the integrity check on the restored database. Use `aavanam-check` of the release of the `aavanam-server` that wrote the backup, because the check applies no schema change.

   ```sh
   AAVANAM_PG_DSN='postgres://.../library_restored' ./aavanam-check
   ```

4. If the exit status is 0, the restored store is complete: each payload has the bytes of its digest, and the store has each object that a snapshot names. If the exit status is 1, do not use the restored store. Restore an earlier backup.
5. Start `aavanam-server` with the DSN of the restored database. A later release applies its schema changes at the start (MIG-STG-1).

## After a restore

The restored store has the state of the backup. Do these steps before applications use it.

1. Do each `remove` again that occurred after the backup. The backup has the descriptor and the bytes of an object that a later `remove` removed (REL-RMV-4), and the restored store gives them again.
2. Write the content again that applications wrote after the backup. A consumer can hold a reference to an object that the restored store does not have.

**Caution:** Set a maximum age for each backup. A backup keeps the bytes of removed content for as long as the backup exists.

## A problem in the report

The store has no repair operation, and the check only reports. The table `payloads` accepts no change of a stored row.

If the check of the live store reports a problem, restore the newest backup whose check has no problem. Then do the steps of "After a restore". To find that backup, restore each candidate into an empty database and run the check on it.

## Example

A library application moves the scanned pages of its catalog into the store, and it removes its own files. Each week, the operator makes a dump, restores it into an empty database, and runs the check on the restored database.

The test `TestBackupAndRestore` in [backend/pg/backup_test.go](../../backend/pg/backup_test.go) runs this example on PostgreSQL 17. The store of the test has one snapshot of the collection `sample-catalog` with four sources. One source has a withheld payload, and one source is a removed object.

```sh
pg_dump --format=custom --no-owner --dbname=aavanam > library.dump
createdb aavanam_restore_example
pg_restore --no-owner --exit-on-error --single-transaction --dbname=aavanam_restore_example < library.dump
AAVANAM_PG_DSN='postgres://.../aavanam_restore_example' ./aavanam-check
```

The check of the restored database gives exit status 0 and this report:

```json
{
  "counts": {
    "objects": 4,
    "payloads": 2,
    "removed": 1,
    "snapshots": 1,
    "withheld": 1
  },
  "format": "aavanam/store-check/v1",
  "problems": [],
  "scope": {}
}
```

The test also compares the full content of the restored store with the store of the backup, and they are equal. Then the test changes the bytes of one payload in the restored database, with no store operation. The check gives exit status 1, and the report has one item with `"problem": "payload_mismatch"`. In the example, the operator then restores the dump of the week before.

## User stores

An application can keep user stores (document 28, #322) in a PostgreSQL database with the Go package `backend/userpg`. Their tables are in the schema `aavanam_user`: `stores`, `revisions`, `requests`, `erases` and `schema_migrations`. A dump of the full database contains them. They can also have a database of their own. Then a knowledge store and the user stores can have different backups.

### Encryption

The PostgreSQL form of a user store is not encrypted. The package has no sealed form, and its API takes no key for the store. Only the file of `user_export` is encrypted. Encryption in each other place is a duty of the operator:

| Place | Encrypted by Aavanam | Duty of the operator | Owner of the key |
|---|---|---|---|
| The rows, the large values and the indexes | No | Encrypt the disk or the volume. PostgreSQL 17 and 18 do not encrypt their data files | The operator |
| The write-ahead log and its archives | No. They contain each new value | Encrypt the disk, and encrypt the storage of the archives | The operator |
| The temporary files of the server | No. A large query can write rows to them | Encrypt the disk that has them, also if `temp_tablespaces` names a different disk | The operator |
| The log of the PostgreSQL server | No. Some settings write values to it | Set `log_parameter_max_length` to 0, and encrypt the storage of the log | The operator |
| A replica | No. It has the same content as the first server | Do the same as for the first server, and use TLS for the replication | The operator |
| A dump of `pg_dump` | No | Encrypt the file before it goes to a different place | The operator |
| The connection to the server | Only if the DSN and the server use TLS | Use `sslmode=verify-full` in the DSN. The default, `prefer`, can continue with no TLS, and it does not check the certificate | The operator |
| The file of `user_export` | Yes (USR-BAK-12). Its format and its size are visible (USR-BAK-11) | Keep the file as the application says | The application. The store does not keep the key. If the key is lost, no person can read the file |

Encryption of a disk protects a disk or a file copy that a person takes. It does not protect the values from a person who can connect to the database, or from an administrator of the server. The access control is a duty of the application and of the operator.

The name of a store, the keys of its records, the links and the times are not content. An erase does not remove them, so they must not have a personal value.

Example: a library desk service keeps the stores of 3 synthetic readers. The operator puts the data directory and the log on an encrypted volume, and writes the archive of the write-ahead log to encrypted storage. The DSN has `sslmode=verify-full`. The service makes a key of 32 bytes for the exports of each reader, and keeps it in the secret store of the service, not in the database.

### The cleanup after an erase

An erase removes the content of a key from the live rows (USR-ERS-3). It does not reach these copies (USR-ERS-9), and the operator has the duty to limit their age:

- **Each earlier backup, each archive of the write-ahead log and each replica that is late.** They keep the content for as long as they exist. Set a maximum age that agrees with the deletion policy of the application.
- **Storage that PostgreSQL did not use again.** An erase makes new row versions. The old versions stay in the files of the tables until a vacuum removes them, and their bytes can stay until PostgreSQL uses the space again. The command below writes the tables again with no old version. The deleted files can still be on the disk. Encryption of the disk is the protection for these bytes.
- **The log of the PostgreSQL server.** With settings such as `log_statement` and `log_min_duration_statement`, the log can contain the parameters of a statement, and thus the values of a user. Set `log_parameter_max_length` to 0, or give the log the same maximum age.

The store cannot see when these bytes are gone, so it leaves this cleanup to the operator (USR-SEA-10). Thus the field `cleanup` of `user_info`, `user_commit` and `user_restore` is `pending` after the first erase of a store, and it stays `pending`, also after a vacuum. Keep the report of the command as your record of each cleanup. The command does not reach the write-ahead log, its archives, the replicas that are late and the backups. The maximum age that you set for them is the limit there.

Run the command `aavanam-user-cleanup` at an interval that agrees with the deletion policy. Build it in the folder `backend`:

```sh
go build -o aavanam-user-cleanup ./cmd/aavanam-user-cleanup
AAVANAM_PG_DSN='postgres://...' ./aavanam-user-cleanup --rewrite-tables
```

CAUTION: The command stops each access to a table while it writes the table. Run it at a time with low use. The disk needs free space for a second copy of the largest table with its indexes.

The command does `VACUUM FULL` on each table of the schema `aavanam_user` but `schema_migrations`. It does not do this to a knowledge store in the same database. The role must be the owner of the tables. `--lock-wait` is the maximum wait for the lock of one table, and the default is `10s`. Other calls wait behind the command during this time. The report looks like this:

```json
{
  "format": "aavanam/user-cleanup/v1",
  "complete": true,
  "started": "2027-01-02T02:00:00.1Z",
  "ended": "2027-01-02T02:00:04.9Z",
  "tables": [
    {"name": "revisions", "old_row_versions": 0},
    {"name": "requests", "old_row_versions": 0},
    {"name": "erases", "old_row_versions": 0},
    {"name": "stores", "old_row_versions": 0}
  ],
  "not_reached": ["the write-ahead log and its archives", "..."]
}
```

- `complete` is `true` if the files of the tables have no old row version of an erase from before `started`. The exit status is then 0. An erase after `started` needs the next run.
- If `complete` is `false`, the exit status is 1. An old transaction, a prepared transaction or a replication slot can keep old row versions, and `old_row_versions` gives their number. A stop or a lock that is not free also gives this result, with the tables that are done. The stores stay correct. End the cause, then run the command again.
- If the command did not start, the exit status is 2, and there is no report.

### After a restore of user stores

After a restore of a database that has user stores, do these steps before an application uses it:

1. Stop each process that has a grant of the earlier database. The restored rows can have the same grant (USR-WRT-5).
2. Do each erase again that occurred after the backup. The restored database does not have it. Thus keep the erase entries outside the database: read them with `user_erases` after each erase, or at a fixed interval.
3. Make each cache of the applications empty. A restore of the database does not change the `generation` of a store, so an application cannot find the restore from `generation`, and `sequence` goes back.

`user_export` gives an encrypted backup file of one user store, and `user_restore` writes it into a new store with a new generation and an erase list (USR-BAK-14). If the earlier store still exists, send `user_supersede` to it with the new generation, and it becomes read only (USR-WRT-7). An export and a restore keep the full content of the store in the memory of the process. Read the limits and the warning in [COMPATIBILITY.md](../COMPATIBILITY.md) before you use them. `aavanam-check` does not read user stores.

## Limits

- This page covers the server storage in PostgreSQL. A store file of the Python reference and a device store are SQLite files. Use the backup procedure of SQLite for them, and then run their check command.
- The tested example is a logical backup with `pg_dump`. The time of a dump and of a restore increases with the size of the payload bytes.
- The check does not compare a restored store with the live store. It proves that the restored store is complete in itself.
