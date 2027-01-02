# Design note: the sealed form of a user store

Issues: #366 (Go device module), #367 (browser module), #321 (the backup file) and #389 (the backup file in the browser module). The normative text is the topics `SEA` and `BAK` of [document 28](../contracts/28-user-stores.md). This note gives the exact bytes, the decisions and their reasons. It is not normative.

State: reviewed. The Python reference, the Go device module (#366) and the browser module (#367) have the sealed form. The Python reference, the Go device module, the backend (#321) and the browser module (#389) have the backup file. **Warning:** No person with knowledge of cryptography outside this project examined the construction. A review by such a person is necessary before an application uses it for real data.

## Scope

Only the content of a user store is sealed. A knowledge store stays unencrypted (constitution, "Boundaries"). Its content is not about a person, and its digests find a changed object.

| Sealed | Visible in the file |
|---|---|
| The type and the value of a revision | Record keys and request keys |
| The type and the input of an intent | Links: sources, affected keys, written and erased revisions |
| The type and the decision of a receipt | States, numbers, counts, the sequence, the generation and the store ID |
| | The size of each content, and the times of the file |

A key is visible, so an application must use neutral keys. USR-ERS-9 already prohibits a personal value in a key. A name of a subject in a key, for example the name of an illness, is also personal.

## Threats

"Stops" is true only if the attacker does not have the key of the application.

| Threat | Result |
|---|---|
| A lost device that is locked | Stops a read of the content |
| A copy of the files, or a cloud copy of them | Stops a read of the content |
| A different person in the same account or browser profile | Stops a read only if the release of the key needs a secret or a check of the user |
| A copied browser profile with the key in IndexedDB | Does not stop it. See "The key of the application" |
| An unlocked device with an open store | Does not stop it |
| Malware with the rights of the user, or a script in the origin | Does not stop it while the store is open |
| Old pages, the write-ahead log, the journal and temporary files | They have only sealed content |
| A changed value, or a value that moved to a different row or store | The read fails |
| A changed link of a row with content | The read of that row fails. An erase does not select the content behind the link, and its result is still `ok` |
| A value from a second copy of the same store, for the same row with the same links | Does not find it. The two copies have one `store_id` and one data key |
| A deleted row, a changed state, a changed counter or a removed cleanup mark | Does not find it |
| A person with the earlier `AK` and an older copy of the file, after a change of `AK` | Does not stop a read of the later content. A restore into a new store stops it |
| An older copy of all the files | Does not find it |
| The file of a different store in the place of the file | The open fails, because each store has its own key (USR-SEA-3). With one key for the two stores, it does not find it |

## The method

The store seals each content before it gives the content to SQLite. Three other methods were examined:

| Method | Why it was not selected |
|---|---|
| A VFS that encrypts pages, in Go | `modernc.org/sqlite` 1.64.0 has the package `vfs/xts`. Its documentation says that it does not find a changed file, that it is deterministic and that it refuses the write-ahead log. A VFS with authentication would be new code of this project |
| A VFS that encrypts pages, in the browser | The VFS calls of the pinned SQLite build are synchronous, and Web Crypto is asynchronous. A cipher in JavaScript or WebAssembly needs the raw bytes of the key |
| A SQLite build with encryption | It replaces the driver in Go and the pinned official build in the browser |

In the browser, a seal is asynchronous and SQLite is synchronous. Thus the transaction of a call stays open while the call waits for a seal, and the store runs the calls one after the other. The store has the only connection to its file.

A user store has no text index and no search of a value, so SQLite does not need the plain content. The Go standard library and Web Crypto both have AES-256-GCM. Thus there is no new dependency.

## The exact bytes

`u32(n)` is the integer n in 4 bytes, big-endian. `utf8(s)` is the UTF-8 form of a string with no normalization. `dec(n)` is the decimal text of an integer with no sign and no leading zero. `jcs(x)` is the RFC 8785 text of a JSON value, in UTF-8.

`fields(a, b, ...)` is, for each byte string in the order of the list, `u32(length)` and then the bytes. The number of the fields is constant for each use, so two different lists cannot give the same bytes.

### The data key and its wrap

- The key of the application, `AK`, has 32 bytes from a secure random source, or from a derivation with a strong secret. A file with `wrapped` permits an offline test of a weak key.
- The data key, `DK`, has 32 bytes from the secure random source of the platform. A create makes it, and a restore makes a new one.
- `wrap_nonce` has 12 new random bytes for each wrap.
- `wrap_aad = fields("aavanam-user-wrap/v1", utf8(store_id), dec(generation.number), utf8(generation.id))`
- `wrapped = wrap_nonce || AES-256-GCM(AK, wrap_nonce, DK, wrap_aad)`. It has 60 bytes: 12 + 32 + 16.

The store keeps only `wrapped`. An open with a wrong key and an open of a damaged `wrapped` have the same failure, so the error cannot tell them apart.

A change of `AK` makes a new `wrapped` and seals no content again. The earlier `wrapped` stays in the write-ahead log until a checkpoint, and the earlier `AK` can open it. Thus the change writes the same mark as an erase, and the store does the same cleanup. It does not protect an older copy of the file: the old `AK` still opens that copy. It also does not protect later content. A person who kept an old `wrapped` and the old `AK` has `DK`, and `DK` opens each content that the store seals after the change. The cleanup does not help, because the old `wrapped` is in the copy of that person.

Thus a change of `AK` is for a key that no other person has, for example a move to a different key storage. After a leak of a key, or to remove the access of a person, the application exports the store and restores it into a new store, which has a new `DK`. Then it deletes the old store. A new `DK` with a new seal of each content at each change of `AK` was examined. It was not selected, because the restore already does this, and because the constitution gives the change with no new encryption as the reason for a data key.

### The seal of a content

A row has one sealed content for each part: `revision`, `intent` or `receipt`. An intent and a receipt of one request are two parts.

- `plain = u32(length of utf8(type)) || utf8(type) || body`. `body` has the bytes of the value, the input or the decision.
- `nonce` has 12 new random bytes for each seal.
- `aad = fields("aavanam-user-seal/v1", utf8(store_id), part, name, number, links)`
- `sealed = nonce || AES-256-GCM(DK, nonce, plain, aad)`. It is 28 bytes longer than `plain`.

| Part | `name` | `number` | `links` |
|---|---|---|---|
| `revision` | `utf8(key)` | `dec(revision)` | `jcs({"request", "sources"})` |
| `intent` | `utf8(request)` | `dec(number)` | `jcs({"affects", "sources"})` |
| `receipt` | `utf8(request)` | `dec(number)`, or no bytes for a request with no intent | `jcs({"erases", "generation", "sequence", "sources", "writes"})` |

`request` in the links of a revision is the request key that wrote it. Each list in `links` is in the ascending order of the `jcs` bytes of its entries, because a set has no order. `writes` and `erases` keep the order of the receipt. Each entry and each object in `links` has the form of USR-REC-6 or USR-REQ-5, so an entry of `writes` has the number of the new revision.

No link of a row with content changes after the write, so a seal is made one time. A state is not in `aad`, because it changes. An erase removes `sealed` and does not seal again.

### Nonces

A nonce is random, so a rollback, a restore or a stop of the process cannot set it back. The limit for a random nonce of 96 bits is 2^32 seals with one key (the documentation of `cipher.NewGCMWithRandomNonce` in Go, and NIST SP 800-38D). At 10,000 seals each day, this is more than 1,000 years. The store keeps the count in the transaction of the write. An older copy of the file has an older count, and a transaction that did not commit is not in the count.

At the limit, an intent and a commit give `seal_limit`. An erase is a commit, and its receipt needs a seal, so an erase also fails at the limit. Reads, `user_ack` and the operations of the writer role continue. The application then exports the store and restores it into a new store, which has a new `DK`.

## The erase

`secure_delete` clears the pages of the database file. It does not clear the write-ahead log. In a test with 50 values, the plain form still had each value in the log after the erase, and a checkpoint with `TRUNCATE` removed them. The sealed form has no plain value there, but a holder of the key can open an old sealed value. Thus USR-SEA-7 applies to the two forms.

An open reader can stop the checkpoint. The process can also stop after the commit and before the checkpoint. Thus the transaction of the erase writes a mark with its `sequence`. After a complete checkpoint with `TRUNCATE`, the store removes the mark only if it still has the value from before the checkpoint. Thus the cleanup of one erase cannot remove the mark of a later erase. While the mark is there, `cleanup` is `pending`, and each open for writes and each later commit with status `ok` tries the checkpoint again. An application can send the same commit again to start a new try. A checkpoint is complete only if its result is not busy.

The mark is necessary only if erased bytes can stay after the commit, as with a write-ahead log. In the journal mode `DELETE`, the end of the commit deletes the journal. An open reader then stops the commit itself: the erase gives `storage_error`, and nothing changes. A stop before the end of the commit gives the state before the erase (USR-CMT-8). Thus a store with this mode and with `secure_delete` has no mark, and `cleanup` is always `complete`. The Python reference, the Go device module and the browser module use this mode.

The cleanup needs two settings. In a test with SQLite 3.55.0 on Linux, the database file kept the erased bytes in each of the journal modes `DELETE`, `TRUNCATE`, `PERSIST` and `WAL` when `secure_delete` was off. With `secure_delete` on, the journal of the mode `PERSIST` kept them. In the same test, a process stopped between the commit and the checkpoint: the mark was there, and the next checkpoint removed the bytes. A browser store and a loss of power were not in the test.

The walk of USR-ERS-2 reads the visible links. A check of the seal of each row in the walk finds a changed link, but not a deleted row. Thus it is not a full protection, and the design does not require it.

## The key of the application

The application owns the release of its key. The store gets 32 bytes, and it does not ask for a check of the user. This list is information for an application:

- **iOS and macOS:** a Keychain item with access control. The system gates the read of the item. A check that gives only a result to the application does not protect a key that the application can read in a different way.
- **Android:** a Keystore key that needs the authentication of the user wraps the key of the application.
- **Browser:** a passkey with the PRF extension and user verification, or a strong secret of the user. WebAuthn does not tell the application if the user gave a biometric or a PIN.
- **A Web Crypto key that is not extractable, in IndexedDB, is not sufficient alone.** In a test with Chromium 159 on Linux, the raw bytes of such a key were in a file of the profile, and a copy of the profile could use the key.
- **The fallback** for a biometric is the passcode of the device. A person who knows the passcode can then open the store.
- **A locked key** stops each operation on the store. An application must not keep content in a plain queue while it waits.

After the release, the key and the open content are in the memory of the process. Go and JavaScript give no guarantee that each copy is removed at the close.

## The cipher of the backup file (#321)

A backup has its own key, `BK`, with 32 bytes. It is not `AK` and not `DK`. Thus a leak of the store key does not open a backup, and a user can keep `BK` outside the device. The body of a backup has the plain content in the canonical form of #321, so the sealed form does not change the backup format.

The construction must stay safe if one file ID is used for two states, and it must give equal bytes for equal inputs. USR-BAK-11 and USR-BAK-12 give the normative form:

1. `mac_key = HKDF-SHA-256(BK, salt = empty, info = "aavanam-user-backup/v1 mac", 32 bytes)`
2. `S = HMAC-SHA-256(mac_key, fields(header, body))`
3. `file_key = HKDF-SHA-256(BK, salt = S, info = "aavanam-user-backup/v1 file", 32 bytes)`
4. `file = header || S || AES-256-GCM(file_key, 12 zero bytes, body, header || S)`

`header` is the format `aavanam-user-backup/v1` and the random file ID. The `store_id`, the generation and the sequence are only in the encrypted body. Thus the header does not show which files are of one user. `user_export` gives these values in its envelope, so the application can keep them next to the file.

Two different inputs give different values of `S`, and thus different file keys. So the constant nonce is used one time for each file key. After the decryption, the restore calculates `S` again and compares it in constant time. Two equal states with one file ID and one key give equal files, and this shows that they are equal. #321 accepts this.

This is a composition of standard parts and not a standard mode. It replaces the HMAC key stream of the earlier analysis in #321.

## The Python reference

The Python standard library has no AES. The proposal is a small AES-256-GCM in the reference, for the conformance vectors only. Its time depends on the data, so its documentation must prohibit production use. The fixed test bytes must come from an independent tool, not from an implementation of this project. They are in `conformance/user-seal/`.

## Measurements

One container with Linux, 4 cores and a Xeon processor at 2.30 GHz, Go 1.27.5 and `modernc.org/sqlite` 1.64.0. Each run has 500 commits of one value of 1 KiB, with `synchronous=FULL` and the write-ahead log. The numbers are the median of 7 runs. They are not numbers of a phone or a browser store.

| Form | Commit | Read |
|---|---|---|
| Plain | 235 µs | 7.7 µs |
| Sealed | 218 µs | 9.8 µs |

The difference between the commits is noise. One seal of 1 KiB with Web Crypto took 6.8 µs in Chromium 159 in the same container.

The backup file, on one container with Linux, 4 cores and Go 1.27.5, from a sealed device store to a different one. There is one run for each row. The memory is the peak of the process, with the request and the result in it.

| Body | Records | Export | Peak of the export | Restore | Peak of the restore |
|---|---|---|---|---|---|
| 25 MB | 16 502, of 1 KiB | 0.5 s | 0.16 GB | 1.3 s | 0.27 GB |
| 255 MB | 168 317, of 1 KiB | 4.6 s | 1.3 GB | 13.4 s | 2.6 GB |
| 255 MB | 2 914, of 64 KiB | 3.0 s | 1.5 GB | 6.9 s | 2.1 GB |

Thus a backup at the limit of USR-BAK-4 is possible on a computer, and a telephone can have too little memory for it.

## Order of the work

1. This review.
2. The plain form of document 28 in the Go module and the browser module (#318), with one place for all reads and writes of content and with a parameter for the key. A key gives `KeyRefused` until the sealed form exists.
3. Vectors and fixed test bytes, then the Python reference, the Go module (#366) and the browser module (#367).
4. The backup file of #321 in the Python reference, the Go device module and the backend. Then the browser module (#389).

No application should keep real data of a user in a user store before step 3 is complete.

## Points for the reviewer

1. Is the encoding of `wrap_aad` and `aad` free of ambiguity, and does it stop each move between rows, parts and stores?
2. Is the life of `DK` correct: the create, the restore and the new wrap?
3. AES-GCM does not commit to its key. Can a prepared `wrapped` or `sealed` that opens with two keys do harm here?
4. Is the random nonce with the limit of 2^32 sufficient, with a count that a rollback can set back?
5. Which facts do the visible fields give, mainly keys, links and sizes? Is a padding of the size necessary?
6. What can a person with write access do with a deleted row, a changed state or a changed counter? Can this stop an erase of a linked content?
7. Is the erase complete with an open reader, and with a stop between the commit and the checkpoint?
8. Is the composition for the backup file safe, also if a caller uses one file ID two times?
9. Can an error, a log or a temporary file have content or a key?
10. Does one key of the application for more than one store cause a problem?

### Answers of the design

These are the answers of the author. The security review of the first answers gave one finding, for point 2, and the text has the correction. The review did not confirm the other answers one by one.

1. Each field has its length, and the number of the fields is constant for each use. A seal does not open for a different key, revision, part, link or `store_id`. The exception is a second copy of the same store (USR-SEA-8).
2. The store writes `wrapped` and the generation in one transaction, before the first seal. A new wrap keeps `DK`, and it needs the cleanup of USR-SEA-7. It does not remove the access of a person who had the earlier `AK`. Only a restore into a new store does this (USR-SEA-3).
3. A text that opens with two keys needs a person who knows the two keys. A person who knows `AK` can already read and write the store. A weak key is the one exception, so USR-SEA-3 requires a strong key.
4. With 2^32 seals, the probability of an equal nonce is approximately 2^-33. With 2^36 seals, it is approximately 2^-25. The seals of all copies of one store count together, and no copy knows this sum. For the data of one user, the sum stays far below these numbers.
5. The file shows the keys, the links, the exact sizes, the number of the changes and their order. It does not show equal values. This version has no padding. An application with a short list of possible values adds its own padding.
6. This person can hide or delete a row, open a request again, stop all writes with a high count of seals, and stop the erase of a linked content (USR-SEA-8).
7. With an open reader, the checkpoint is busy and `cleanup` stays `pending`. After a stop, the mark is still there. The section "The erase" gives the test and its limits.
8. Different inputs give different values of `S`, except for a collision of HMAC-SHA-256. Thus each file key encrypts one input, also if one file ID has two states. The restore gives no byte of the body before the two checks pass. This is an argument and not a proof. A person with knowledge of cryptography must confirm it.
9. SQLite gets only sealed content. An error, a log or a diagnostic of an implementation can still have plain content, and the memory of the process has it. Each implementation needs a test that looks for a known text in all files, errors and logs.
10. `wrap_aad` has the `store_id`, so a `wrapped` does not open for a different store. But `store_id` comes from the same file, so a full file of a different store with the same `AK` opens in the place of the first file. Also, one leaked `AK` opens each store that uses it. Thus USR-SEA-3 requires a different `AK` for each store. The security review of the implementation (#377) gave this finding.

## Accepted decisions

The owner accepted these points on 2027-01-01. Points 1 and 2 were the open questions of the first version of this note. Points 3 to 7 came from the answers to the points for the reviewer.

1. The envelope field `cleanup` shows if the cleanup of USR-SEA-7 is `complete` or `pending`. A change of the status of a committed erase would be wrong, because the commit is complete.
2. At the limit of USR-SEA-4, the reason is `seal_limit` with the status `failed`, and the store does not change. The reason table of document 28 has this code.
3. USR-SEA-8 states that a content of a second copy of the store can pass the check.
4. A change of the key of the application needs the same cleanup as an erase.
5. The key of the application is random or comes from a strong secret.
6. USR-SEA-8 states that a person who can write to the files can stop the erase of a linked content.
7. `secure_delete` is on, and the journal mode `PERSIST` is not permitted.

The owner accepted these points for the backup file on 2027-01-02:

1. The cipher is the construction of this note.
2. The header has only the format and the file ID. This replaces the longer header in the text of #321.
3. The change can merge before a person with knowledge of cryptography confirms the construction. The profile stays experimental, and the documents have the warning at the start of this note.
