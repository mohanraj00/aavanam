# Device stores

State: normative. Prefix: `DEV`. Profile: `aavanam/device-sqlite/v1`.

## Scope

This document defines a storage layout for a device store and its local output store (BUN-IMP-5): two SQLite database files, their tables, the FTS5 index for `search_text`, the transaction of an import and the record of the active set. The layout has the profile `aavanam/device-sqlite/v1`. Its clauses are not part of the base profile.

This document adds no operation, no status and no reason. Documents 11 and 20 give the behavior of a device store. A device store with a different storage does not declare this layout profile, and the base profile still applies to it.

The two files are not encrypted (constitution, "Boundaries"). An application must not put content about a person in the output file. A user store keeps such content ([document 28](28-user-stores.md)).

## Topics

| Topic | Subject |
|---|---|
| `PRF` | The layout profile and its declaration |
| `LAY` | The files, the tables and the column types |
| `FTS` | The FTS5 index of the text search |
| `OUT` | The output file |
| `UPD` | The transaction of an import |
| `RMV` | The transaction of a removal |
| `SET` | The record of the active set |
| `MIG` | A file of an earlier version of the layout |
| `RO` | The read-only mode |

## Clauses

### Layout profile

**DEV-PRF-1.** The identity of the layout is `aavanam/device-sqlite/v1`. A store that declares this layout MUST agree with each clause of this document. The layout needs SQLite 3.45 or later, with FTS5. An incompatible change of the layout makes a new identity, for example `aavanam/device-sqlite/v2`.

**DEV-PRF-2.** Each file of the layout has the table `meta`, with the columns `key` (`TEXT`, the primary key) and `value` (`TEXT`). The row with the key `layout` has the value `aavanam/device-sqlite/v1`. The row with the key `role` has the value `device` or `output` (BUN-IMP-5). The store writes the two rows when it creates the file, and they do not change. Before a reader uses a file, it MUST check the two rows. If a row is absent or has a different value, the reader MUST NOT use the file as a store of this layout. This failure is a failure to open the store. It is not the result of an operation.

### Files and tables

**DEV-LAY-1.** A device store of this layout is two SQLite database files in one directory. The device file has the name `device.sqlite` and the role `device`. The output file has the name `output.sqlite` and the role `output`. It is the local output store of the device store (BUN-IMP-7). The application selects the directory and creates the two files together.

**DEV-LAY-2.** The column types follow these rules.

1. A reference or a payload digest is a `BLOB` of 32 bytes: the SHA-256 value, without the text `sha256:`. The ascending byte order of this value is the ascending string order of the reference.
2. A JSON string value of a descriptor, for example a `logical_id` or a `collection`, is a `BLOB` with the UTF-8 bytes of the string. Thus the value can have U+0000, and its byte order is the code point order.
3. A descriptor is a `BLOB` with its canonical bytes (IDN-CAN-1). The store keeps no second encoding of a descriptor.
4. A value that this document calls a JSON list is a `BLOB` with the RFC 8785 bytes of the list.

**DEV-LAY-3.** The device file has these tables, and no other table with content of the store. FTS5 adds its own shadow tables for `text_index` and `word_index`. A file of an earlier version can have no `word_docs` and no `word_index` (DEV-MIG-1).

| Table | Columns | A row is |
|---|---|---|
| `meta` | `key`, `value` | DEV-PRF-2, DEV-RMV-2, DEV-SET-1 |
| `objects` | `ref` (key), `kind`, `logical_id`, `collection`, `canonical` | One descriptor of the store. `logical_id` and `collection` are null if the descriptor does not have the field |
| `edges` | `src`, `dst`, `field` | One reference of KND-DEP-1: the descriptor `src` refers to `dst` in the field `field`. The key is the three columns |
| `payloads` | `digest` (key), `size`, `data` | The bytes of one digest, one time (IDN-DIG-2) |
| `deferred` | `digest`, `ref` | One record of BUN-IMP-10: the descriptor `ref` has a deferred check that needs the bytes of `digest`. The key is the two columns |
| `imports` | `seq` (key), `roots` | One `ok` import (DEV-UPD-2) |
| `contexts` | `id` (key), `roots`, `capabilities` | One read context (CTX-OPN-2). `roots` and `capabilities` are JSON lists |
| `context_ends` | `id` (key), `expires` | The end of the declared life of one read context (DEV-LAY-6). A context with no `life` has no row |
| `closures` | `root`, `member` | Derived. The object `member` is in the closure of `root` (KND-DEP-3). The key is the two columns |
| `table_rows` | `digest`, `idx`, `row` | Derived. Row `idx` of the table payload `digest` (`aavanam/table/v1`), in the table order, from 0. `row` is the RFC 8785 bytes of the row |
| `text_docs` | `id` (key), `digest` | Derived. One indexed digest (DEV-FTS-2). `id` is an integer, and `digest` has no duplicate |
| `text_index` | `tokens` | Derived. The FTS5 table of DEV-FTS-1 |
| `word_docs` | `id` (key), `digest`, `same` | Derived. One digest with an index entry for the word rule `aavanam/text/v2` (DEV-FTS-7). `id` is an integer, `digest` has no duplicate, and `same` is 0 or 1 |
| `word_index` | `tokens` | Derived. The FTS5 table of DEV-FTS-6 |

**DEV-LAY-4.** The tables `edges`, `closures`, `table_rows`, `text_docs`, `text_index`, `word_docs` and `word_index` are a function of `objects` and `payloads`. `edges` comes only from the typed reference fields of the descriptors (KND-DEP-2). A rebuild of these tables from `objects` and `payloads` MUST give the same rows, except the `id` values of `text_docs` and `word_docs`, and the rows of DEV-FTS-10. A store can add the rows of `closures` and `table_rows` at the first use of a root or of a table. DEV-FTS-8 gives the time for the rows of `word_docs` and `word_index`. No operation gives a value from a derived table without the descriptor or the payload bytes that the value comes from.

**DEV-LAY-5.** (withdrawn) DEV-LAY-6 replaces this clause. This clause told a store to add the table `context_ends` before it used a file of an earlier version. Thus a program that only read such a file changed it. DEV-LAY-6 keeps the other rules of this clause, and DEV-MIG-5 gives the time of the addition.

**DEV-LAY-6.** The column `expires` of `context_ends` is an `INTEGER`: the end of the declared life of the context, in milliseconds from 1970-01-01T00:00:00Z (CTX-LIF-2). The table `contexts` keeps its three columns, so a reader of an earlier version of this layout reads the file. That reader does not read `context_ends`, so it does not end a context at the end of its life. A file of an earlier version has no table `context_ends`. Each context of that file has no declared life, and DEV-MIG-5 states when a store adds the table. When a read context ends, the store removes its `contexts` row and its `context_ends` row, or it does not use the rows again (CTX-LIF-5).

### Text index

**DEV-FTS-1.** `text_index` is the FTS5 virtual table of this statement:

```sql
CREATE VIRTUAL TABLE text_index USING fts5(tokens, tokenize='ascii', detail='full', content='');
```

The row ID of a row of `text_index` is the `id` of one row of `text_docs`. The table has no content of its own, so the store keeps no copy of the payload text.

**DEV-FTS-2.** After each `ok` import, `text_docs` has one row for each payload digest that agrees with these two conditions, and no other row:

1. A descriptor of kind `artifact` in the device file names the digest in its `payload`, with a text media type (CRD-TXT-2).
2. The device file has the bytes of the digest.

Thus the store adds the row of a digest in the transaction that makes the two conditions true (DEV-UPD-1), also if the bytes come in a later import than the descriptor (BUN-UPD-5).

**DEV-FTS-3.** The token of a word (CRD-TXT-3) is the letter `t` and then the first 16 hexadecimal digits of the SHA-256 value of the folded form of the word, in lowercase. A token has 17 ASCII letters and digits. Thus the `ascii` tokenizer does not cut it and does not change it, for a word of each length and with each byte. The document of a digest in `text_index` is the token of each word of the payload bytes, in the word order, with one space (U+0020) between two tokens. A payload with no word has an empty document.

**DEV-FTS-4.** For a `search_text` request, the store makes the token of each word of the query (CRD-TXT-3 rule 4). The FTS5 query is one phrase: the tokens in the query order, with one space between two tokens, in double quotes. The store MUST NOT put the request text or a part of it in the FTS5 query. The rows that FTS5 gives name the digests that the store scans.

**DEV-FTS-5.** The index only selects digests. The store MUST get each word, each offset and each match from the payload bytes (CRD-TXT-3, CRD-TXT-4), and it gives the items in the order of CRD-ORD-1. Equal folded forms give equal tokens. Thus the index gives each digest that has a match, and it agrees with CRD-TXT-3. Two different words can have the same token. Then the index gives a digest with no match, and the scan removes it. The candidates and their outcomes come from the members of the read context, not from the index. Thus a candidate with no bytes in the store gives `payload_missing` (CRD-TXT-5), and BUN-IMP-12 applies to each candidate before the store uses its bytes.

**DEV-FTS-6.** `word_index` is the FTS5 virtual table of this statement:

```sql
CREATE VIRTUAL TABLE word_index USING fts5(tokens, tokenize='ascii', detail='full', content='', contentless_delete=1);
```

The row ID of a row of `word_index` is the `id` of one row of `word_docs`. DEV-FTS-1 to DEV-FTS-5 do not change for `aavanam/text/v1`.

**DEV-FTS-7.** A row of `word_docs` is the index entry of a digest for the word rule `aavanam/text/v2` (CRD-TXT-11).

1. If the payload bytes have no separator sequence, the two word rules give the same words (CRD-TXT-13). Then `same` is 1, and `word_index` has no row for the digest. The row of the digest in `text_index` is also its index for `aavanam/text/v2`.
2. If not, `same` is 0, and `word_index` has one row. Its document has the form of DEV-FTS-3, with the words of CRD-TXT-11.

**DEV-FTS-8.** The store MUST add the `word_docs` row and the `word_index` row of a digest in each transaction that adds its `text_docs` row (DEV-FTS-2). A file can have a digest in `text_docs` with no row in `word_docs`, for example from an earlier version of this layout. In the usual mode, a search on the device store with the word rule `aavanam/text/v2` can add the rows of such a digest after it scanned the bytes. An import can add them for a digest whose bytes are in the bundle. This is the first use of the derived rows (DEV-LAY-4). A store MUST NOT add these rows in read-only mode (DEV-RO-1) or from the local output store.

**DEV-FTS-9.** For a request with the word rule `aavanam/text/v2`, the FTS5 query is the phrase of DEV-FTS-4, with the words of CRD-TXT-11. The store uses it on `text_index` for a digest with `same` equal to 1, and on `word_index` for a digest with `same` equal to 0. The store MUST scan the bytes of each candidate whose digest has no row in `word_docs`, and of each candidate with `same` equal to 1 and no row in `text_docs`. DEV-FTS-5 applies to the result.

**DEV-FTS-10.** A program with an earlier version of this layout does not know the two tables. It reads and writes the other tables of the file. If its `gc_collect` removes payload bytes, the rows of `word_docs` and `word_index` of that digest stay. They have no effect, because a candidate comes from the read context and its bytes come from `payloads` (DEV-FTS-5). If an import adds the digest again, the rows are correct, because the bytes of a digest do not change. The store MUST NOT add a second row for a digest that has one.

### Output file

**DEV-OUT-1.** (withdrawn) DEV-OUT-5 replaces this clause. This clause did not name the catalog tables of DEV-OUT-4.

**DEV-OUT-2.** A connection to the output file reads the device file through a read-only attachment, for example `ATTACH DATABASE 'file:device.sqlite?mode=ro' AS device`. A call on the local output store MUST NOT write to the device file. The objects and the bytes of the local output store are the rows of the two files (BUN-IMP-8).

**DEV-OUT-3.** A read context of the local output store can have a candidate of `search_text` whose digest is not in `text_docs` of the device file, because only the output file has its descriptor or its bytes. The store MUST scan the bytes of each such candidate. It uses the index only for a digest in `text_docs`. For the word rule `aavanam/text/v2`, DEV-FTS-9 gives the digests that the store scans. Thus the result does not depend on the file that has the candidate.

**DEV-OUT-4.** The local output store keeps its catalog (PUB-HED-1) in the output file. It MUST apply the publication rules of document 13. It uses these tables:

| Table | Columns | A row is |
|---|---|---|
| `candidates` | `id` (key), `snapshot`, `collection`, `policy`, `expected_head` | One candidate (PUB-CND-3, PUB-CND-4) |
| `publications` | `seq` (key), `candidate` (unique), `receipt`, `activation`, `collection`, `previous_head`, `head` | One publication (PUB-LOG-2) |

The IDs and references are 32-byte BLOBs (DEV-LAY-2). The collection and policy names are UTF-8 BLOBs. An absent expected head, activation or previous head is SQL null. The `seq` column is an INTEGER. Its ascending order is the order of the head updates. The head of a collection is the `head` of its last publication. If the collection has no publication, it has no head.

An output file of an earlier version can have no `candidates` table or no `publications` table. The store MUST read each absent table as a table with no rows (DEV-MIG-5). DEV-OUT-6 adds two tables.

**DEV-OUT-5.** The output file has the tables `meta`, `objects`, `edges`, `payloads`, `deferred`, `contexts`, `context_ends`, `closures` and `table_rows`, with the columns of DEV-LAY-3. It also has the catalog tables `candidates` and `publications` of DEV-OUT-4, and it can have the two tables of DEV-OUT-6. An output file of an earlier version can have no catalog table (DEV-OUT-4, DEV-MIG-5). The output file has no `imports`, no `text_docs`, no `text_index`, no `word_docs` and no `word_index`. It keeps only the objects and the bytes that the local output store keeps (BUN-IMP-8), for example the locks of BUN-IMP-7.

**DEV-OUT-6.** From minor version 26 of the base profile, the output file can also have these two catalog tables:

| Table | Columns | A row is |
|---|---|---|
| `conditional_candidates` | `id` (key), `snapshot`, `collection`, `policy`, `expected_head`, `condition` | One candidate with a condition (PUB-CND-6) |
| `required_heads` | `collection` and `name` (the two columns are the key) | One required name of a target collection (PUB-REQ-1) |

A candidate with a condition MUST be in `conditional_candidates`, and not in `candidates` (MIG-STG-8). The columns have the forms of DEV-OUT-4. The `condition` column is a BLOB with the RFC 8785 text of `expected_heads` in UTF-8. The `name` column is a UTF-8 BLOB. The store adds each table in the transaction that adds its first row. It MUST read an absent table as a table with no rows (DEV-MIG-5). For the retained roots of DEV-RMV-3, the store also reads the `conditional_candidates` rows, as it reads the `candidates` rows (rule 5 of BUN-RMV-4).

### Import transaction

**DEV-UPD-1.** Each `import` on the device store is one `BEGIN IMMEDIATE` transaction on the device file. After the checks of BUN-IMP-2 and BUN-UPD-5 pass, the transaction adds these rows, and no other row:

1. The `objects` and `edges` rows of each descriptor of the bundle that the file does not have.
2. The `payloads` row of each digest of the bundle that the file does not have.
3. The changes of `deferred` that BUN-IMP-10 and BUN-IMP-11 give.
4. The `text_docs` and `text_index` rows that DEV-FTS-2 gives, and the `word_docs` and `word_index` rows that DEV-FTS-8 gives.
5. The `closures` rows of each root of the bundle. The store can also add them at the first use of the root (DEV-LAY-4).
6. One `imports` row (DEV-UPD-2).

If the import is not `ok`, the transaction MUST roll back, and the two files do not change (BUN-UPD-6).

**DEV-UPD-2.** The `imports` row of an `ok` import has `seq`, the number of `imports` rows before the call plus 1, and `roots`, the JSON list of the roots of the bundle in the order of the bundle. An import of a bundle whose objects and bytes are all in the store also adds a row. An `imports` row is a record of a call. It is not content of the store in the sense of BUN-UPD-2, and only `gc_collect` reads it (BUN-RMV-4). An application can read the table to find the roots of the newest bundle, because an import does not copy the catalog of the writer store (BUN-CLS-3).

**DEV-UPD-3.** An import MUST NOT delete or change a row of `meta`, `objects`, `edges`, `payloads`, `imports`, `contexts`, `closures`, `table_rows`, `text_docs` or `word_docs` (BUN-UPD-3). Only the transaction of DEV-RMV-3 deletes a row of content. It removes a `deferred` row only as BUN-IMP-10 states. `put`, `create_snapshot`, `create_candidate` and `publish` on the device store give `read_only_store` and change no row (BUN-IMP-6). `open_context` on the device store adds one `contexts` row and can add `closures` rows. For a request with `life`, it also adds one `context_ends` row. It changes no other table. `close_context` changes only the tables `contexts` and `context_ends`.

### Removal transaction

**DEV-RMV-1.** (withdrawn) DEV-RMV-3 replaces this clause. This clause did not name the catalog rows of DEV-OUT-4 as a read for the retained roots of BUN-RMV-4.

**DEV-RMV-2.** The device file can have a `meta` row with the key `removals`. Its value is a decimal integer of 1 or more: the number of transactions of DEV-RMV-3 that removed an object or payload bytes. A file with no such row has the count 0. Each transaction of DEV-RMV-3 that removes an object or payload bytes MUST add 1 to the count in that transaction. More than one program can have the two files open at the same time. A store that keeps a descriptor, a table head or other content of the device file in memory MUST read the count at the start of each call, and it MUST drop that content if the count changed. An update of the device file or of the output file that follows a check of content MUST read the count after it has the write lock of its file. If the count is not the count at the start of the call, the update MUST NOT write, and the store applies the checks of the call again. A reader of an earlier version of this layout does not read the row. That reader does not have this protection.

**DEV-RMV-3.** Each `gc_collect` on the device store is one `BEGIN IMMEDIATE` transaction on the device file. For the retained roots (BUN-RMV-4), the store reads these rows of the output file: the `objects` rows (rule 2), the open read contexts (rule 3), and the `candidates` and `publications` rows of DEV-OUT-4 (rule 5). DEV-OUT-6 adds the `conditional_candidates` rows. An output file with no catalog table has no such row (DEV-OUT-4). The store MUST NOT write to the output file. For each object that the call removes (LIF-GC-5), the transaction deletes its `objects` row, each `edges` row with the object as `src`, each `deferred` row with the object as `ref`, and each `closures` row with the object as `root` or as `member`. For each payload digest that the call removes, the transaction deletes its `payloads` row, its `table_rows` rows, its `text_docs` row and the row of `text_index` with that row ID, and its `word_docs` row and the row of `word_index` with that row ID. The transaction MUST NOT delete an `imports` row or a `meta` row. After the transaction, the derived tables agree with DEV-LAY-4 and DEV-FTS-2. If the call is not `ok`, the transaction MUST roll back.

### Active set

**DEV-SET-1.** The device file can have a `meta` row with the key `active_set`. Its value is the RFC 8785 text of a JSON object with two members: `set_id`, the set ID of the active set, and `roots`, the list of its roots in the order of the active set (BUN-SET-4). Each root is a reference in the text form `sha256:` and 64 lowercase hexadecimal digits. A file with no such row has no active set. The output file has no such row.

**DEV-SET-2.** Each `activate_set` on the device store is one `BEGIN IMMEDIATE` transaction on the device file. The checks of BUN-SET-3 read the two files in this transaction. If each check passes and the row of DEV-SET-1 does not have the new value, the transaction adds or replaces that row, and it changes no other row. If a check fails, or if the row already has the new value, the transaction writes no row, and the two files do not change (DEV-MIG-4). The call MUST NOT write to the output file. `activate_set` removes no content, so it does not change the count of DEV-RMV-2.

**DEV-SET-3.** Only the transaction of DEV-SET-2 adds or changes the row of DEV-SET-1. The transactions of DEV-UPD-1 and DEV-RMV-3 MUST NOT change it. The transaction of DEV-RMV-3 reads the row in its own transaction, and it keeps the closure of each root of the active set (BUN-RMV-4 rule 4). If the device stops during an import, the recovery of SQLite (MIG-STG-6) gives the row of the last committed `activate_set`. `active_set` reads the row and writes no row. A reader of an earlier version of this layout does not read the row, so its `gc_collect` does not keep the active set.

### A file of an earlier version

**DEV-MIG-1.** A file of an earlier version of this layout has the `meta` rows of DEV-PRF-2, with the layout identity `aavanam/device-sqlite/v1`. It can be different from a file of this version only in these points:

| Difference | A store of this version |
|---|---|
| The file has no table `context_ends` | It reads the file as a file whose table `context_ends` has no row (DEV-LAY-6) |
| The device file has no `meta` row `removals` | It reads the count 0 (DEV-RMV-2) |
| The device file has no `meta` row `active_set` | It reads no active set (DEV-SET-1) |
| The device file has no `meta` row `statement_root`, `statement_keys` or `statement_compromised` | A store that declares the profile `aavanam/signed-bundle/v1` reads the file as a file with no root key, no key set and no compromise mark (SGN-DEV-1) |
| The device file has no table `requirement_roots` or `required_roots` | A store that declares the profile `aavanam/signed-bundle/v1` reads an empty requirement record (SGN-DEV-4) |
| The device file has no table `word_docs` and no table `word_index` | It reads `word_docs` as a table with no row, so it scans each candidate for the word rule `aavanam/text/v2` (DEV-FTS-9) |

A store of this version MUST open such a file, and document 25 gives the results of its operations (MIG-VER-2).

**DEV-MIG-2.** (withdrawn) DEV-MIG-5 replaces this clause. It permits the store to add each catalog table in the transaction that adds its first row.

**DEV-MIG-3.** (withdrawn) DEV-MIG-4 replaces this clause. This clause did not permit a recovery by SQLite, which can change a byte of the device file. DEV-MIG-4 keeps the other rules of this clause.

**DEV-MIG-4.** The open of the two files MUST NOT change a byte of the device file or of the output file. A call that adds, changes or removes no row MUST NOT change a byte of the two files either. A recovery by the storage (MIG-STG-6) is not such a change. Thus, if a writer of a file ended with no close, its write-ahead log can have committed data. SQLite can move this data into the file at the close of the last connection, and the file then has its last committed state. Thus a program does not change the content of a file of an earlier version if it only reads through a read context that the file has, and if no read adds a derived row. A read can add a derived row at the first use of a table, as DEV-LAY-4 permits. The files that SQLite keeps beside a database file, for example `device.sqlite-wal`, are not the device file.

**DEV-MIG-5.** A file can have no table `context_ends`. A store adds the table in the transaction that adds its first row. This is the transaction of an `open_context` with `life` (DEV-UPD-3). The store adds the `meta` row `removals` in the first transaction of DEV-RMV-3 that removes an object or payload bytes (DEV-RMV-2). The store adds the `meta` row `active_set` in the first transaction of DEV-SET-2 that writes the row. A store that declares the profile `aavanam/signed-bundle/v1` adds the `meta` rows of SGN-DEV-1 in the transactions that SGN-DEV-2 names, and the tables `requirement_roots` and `required_roots` in the transaction that adds their first rows (SGN-DEV-4). A store adds each catalog table of DEV-OUT-4 in the transaction that adds its first row. It adds the tables `word_docs` and `word_index` together, in the transaction that adds the first row of `word_docs` (DEV-FTS-8). A store MUST NOT add a table or a `meta` row to a file of an earlier version at a different time. It MUST NOT change a row that the earlier version wrote, except as DEV-UPD-3 and DEV-RMV-3 permit.

### Read-only mode

**DEV-RO-1.** If the caller selects read-only mode (BUN-RO-1), a store of this layout MUST open both existing database files with no write access. The mode applies to both files for the life of the open. The store MUST NOT create either database file or change its bytes at the open, in a call or at the close. The permission to write derived rows in DEV-LAY-4 applies only in the usual mode (BUN-RO-2). BUN-RO-3 and BUN-RO-4 give the rules for calls in read-only mode.

SQLite MAY create the `-wal` and `-shm` sidecar files if the folder permits it. In a folder with no write permission, the open MUST fail if SQLite needs sidecar files that it cannot use or create. The open MUST also fail if SQLite cannot read either database file without write access.
