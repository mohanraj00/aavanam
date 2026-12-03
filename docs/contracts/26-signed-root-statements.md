# Signed root statements

State: normative. Prefix: `SGN`. Profile: `aavanam/signed-bundle/v1`.

## Scope

This document defines the signed bundle profile `aavanam/signed-bundle/v1`. A store declares this profile separately from the base profile (SGN-PRF-1). A signed root statement is a field of a bundle. It names the roots of the bundle, and the holder of a signing key signs it. A device store keeps a root key and a key set. Before an import, the store checks the signature of the statement against the key set, and it checks that the bundle agrees with the statement. Thus a reader that gets a bundle through a channel that it does not trust can tell that the holder of a signing key released the roots. A statement can also name the roots that its roots require. A device store then refuses an active set that does not have them.

The store checks a signature. It does not sign, and it keeps no private key. The transport of a bundle and the distribution of the keys are outside this document. A statement is not access control (constitution, Boundaries).

## Topics

| Topic | Subject |
|---|---|
| `PRF` | The signed bundle profile and its tables |
| `STM` | The statement of a bundle |
| `SIG` | The signed bytes and the signature check |
| `KEY` | The root key and the key set of a device store |
| `IMP` | The import checks |
| `SET` | The requirements of a root and the active set |
| `DEV` | The rows of a device file |

## Clauses

### The profile and its tables

**SGN-PRF-1.** This document specifies the profile `aavanam/signed-bundle/v1`. A store declares it separately from the base profile. The clauses of this document apply only to a store that declares the profile. A sentence of a different document that names a clause of this document applies only to such a store. A store that does not declare it stays a store of the base profile. For such a store, `declare_statement_root` and `rotate_statement_keys` give `reserved_profile` (RSV-RSP-1). An `import` of a bundle or of a raw bundle with the field `statement` gives `failed` with `field_type` (BUN-MAN-1, BUN-RAW-1, MIG-TRF-2), and the store does not change.

**SGN-PRF-2.** The profile has the reason codes of the reason table of this clause, in the form of the reason table of document 03. STS-RSN-3 and STS-RSN-4 apply to them.

The reason table of the profile:

| Code | Status | Meaning |
|---|---|---|
| `statement_required` | `failed` | The store has a root key, and the bundle of an `import` has no statement (SGN-IMP-2) |
| `trust_root_absent` | `failed` | The store has no root key, and the call needs one (SGN-IMP-2, SGN-KEY-6) |
| `compromised_key` | `failed` | The key of a statement has a compromise mark (SGN-IMP-2) |
| `unknown_key` | `failed` | The key of a statement is not a key of the key set of the store (SGN-IMP-2) |
| `signature_invalid` | `failed` | The signature of a statement or of a key set does not pass the check of SGN-SIG-2 (SGN-IMP-2, SGN-KEY-6) |
| `statement_mismatch` | `failed` | The roots, the base, the filter or the withheld digests of a bundle are not those of its statement (SGN-IMP-2) |
| `unsigned_content` | `failed` | A bundle with a statement has a descriptor or payload bytes that no root of the statement reaches (SGN-IMP-4) |
| `root_mismatch` | `incompatible` | The store has a root key, and the root key of a `declare_statement_root` request is a different key (SGN-KEY-3) |
| `key_set_version` | `incompatible` | The version of a key set is not more than the version of the key set of the store (SGN-KEY-6) |
| `requirement_missing` | `incompatible` | A root of an `activate_set` request requires a root that is not in the request (SGN-SET-3) |

**SGN-PRF-3.** For a store that declares the profile, `declare_statement_root` and `rotate_statement_keys` have the rows of the operation table of this clause. The table has the form of the operation table of document 03. These rows replace the rows of document 03, and RSV-LST-1 and RSV-RSP-1 do not apply to the two operations (RSV-LST-6). The two operations are complete operations (STS-ENV-4). They need no read context and no capability, and the envelope field `context` is null.

The operation table of the profile:

| Operation | Document | Statuses |
|---|---|---|
| `declare_statement_root` | 26 | `ok`, `incompatible`, `unsupported`, `failed` |
| `rotate_statement_keys` | 26 | `ok`, `incompatible`, `unsupported`, `failed` |

**SGN-PRF-4.** Only a device store keeps a root key and a key set (BUN-IMP-5). `declare_statement_root` and `rotate_statement_keys` on a writer store or on a local output store MUST give status `unsupported` with one reason, `unsupported_role`. The store checks the role after the operation (STS-MAL-5) and before the request. The result has no items, and the store does not change. BUN-IMP-6 does not apply to the two operations: they are permitted on a device store, and they change no object and no bytes. A local output store uses the root key, the key set and the compromise marks of its device store for each check of this document. It does not change them. A writer store has no root key. Thus an `import` of a bundle with a statement on a writer store gives `trust_root_absent` (SGN-IMP-2).

**SGN-PRF-5.** The profile has a minor version, as the base profile has (SPEC.md, "Profiles and versions"). The profile is at minor version 1. Minor version 0 is the first version. Minor version 1 adds the field `requires` of a statement (SGN-STM-5), the reason `requirement_missing`, the requirement record and its check in `activate_set` (SGN-SET-2 to SGN-SET-5), and the tables of SGN-DEV-4. A store of minor version 0 gives `failed` with `field_type` for a statement with the field `requires` (SGN-STM-1).

### The statement of a bundle

**SGN-STM-1.** A bundle (BUN-MAN-1) and the manifest of a raw bundle (BUN-RAW-1) can have the field `statement`. The bundle of a raw bundle has the `statement` of the manifest, with no change (BUN-RAW-3). A statement is a JSON object that agrees with I-JSON (KND-SCH-4). It has the fields of this table, and no other field.

| Field | Value |
|---|---|
| `format` | `aavanam-root-statement/v1` |
| `roots` | A list of one or more references, in the form of the `roots` of BUN-MAN-1 |
| `base` | Optional. A list of one or more references, in the form of the `base` of BUN-MAN-1 |
| `filter` | Optional. A filter (DSC-FLT-8) |
| `withheld` | Optional. A list of one or more payload digests with no duplicate, in the form of the `withheld` of BUN-MAN-1 |
| `requires` | Optional. A list of one or more references with no duplicate (SGN-STM-5) |
| `time` | The UTC time of the export, a string in the form `YYYY-MM-DDTHH:MM:SSZ` (RFC 3339). It is a valid date and time, with a year from `0001` to `9999` and a second from `00` to `59` |
| `key_id` | The key ID of the signing key (SGN-KEY-1) |
| `signature` | The base64 encoding (RFC 4648, section 4) of the 64 bytes of the signature (SGN-SIG-2) |

If the `statement` of a bundle does not agree with this clause, the `import` has status `failed` and reason `field_type` (BUN-IMP-1). For a raw bundle, this is the check of step 2 of BUN-RAW-4.

**SGN-STM-2.** The statement of a bundle is a statement whose `roots` are the `roots` of the bundle, as the same list in the same order. It has the field `base`, `filter` or `withheld` only if the bundle has that field, with the same value. Two lists are the same if they have the same strings in the same order. Two filters are the same if their RFC 8785 encodings are the same bytes. Thus the statement names each field of the bundle except `format`, `descriptors` and `payloads`. A reference is the digest of a descriptor, and a descriptor names the digest of each of its payloads (IDN-CAN-2). Thus the `roots` of the statement fix each descriptor and each payload byte in the closure of the roots (KND-DEP-3).

**SGN-STM-3.** The store does not make a statement. `export` gives a bundle with no `statement` (BUN-EXP-2). The application that releases the bundle makes the statement of the bundle (SGN-STM-2), signs it (SGN-SIG-1) and adds it to the bundle or to the manifest of a raw bundle. This needs no read of a store. An implementation SHOULD give the application a function that returns the signed bytes of a statement.

**SGN-STM-4.** The store checks only the form of `time`. It does not compare `time` with its clock or with the `time` of an earlier import, and a statement has no end of life. Thus an earlier bundle with a statement of a key that is in the key set imports again, and a statement does not show that a bundle is the newest one. An import adds content, and it does not remove content (BUN-UPD-3). The application reads `time` to select the roots that it uses. A key set that does not have the key ends the use of each statement of that key (SGN-KEY-5).

**SGN-STM-5.** The field `requires` of a statement names the roots that each root of the statement requires in an active set (SGN-SET-3). A value of `requires` is a reference in the form of a value of `roots` (BUN-MAN-1). A value can be a root of the statement, and the store does not need to have its object. `requires` is not a field of a bundle. Thus the check of SGN-STM-2 does not compare it with the bundle, and a statement with `requires` can be the statement of a bundle. The signed bytes include `requires` (SGN-SIG-1). Thus a party that adds, changes or removes it makes the signature check fail (SGN-IMP-2, rule 6).

### The signed bytes and the signature check

**SGN-SIG-1.** A statement and a key set (SGN-KEY-4) are signed objects. The signed bytes of a signed object are these three parts, in this order:

1. The UTF-8 bytes of the value of its field `format`.
2. One line feed byte (`0A`).
3. The RFC 8785 encoding, in UTF-8, of the object without the field `signature`.

Each implementation and each signer MUST use these bytes. The first two parts make the signed bytes of a statement different from the signed bytes of a key set, and from each byte sequence that starts with a different text.

**SGN-SIG-2.** A signature is an Ed25519 signature (RFC 8032, section 5.1) of the signed bytes. The store MUST accept a signature only if each of these conditions is true:

1. The signature has 64 bytes. `R` is the first 32 bytes. `S` is the last 32 bytes, as a little-endian integer.
2. `S` is less than the order `L` of the base point.
3. The public key is a valid public key (SGN-SIG-3), with the point `A`.
4. `k` is the SHA-512 digest of `R`, then the 32 bytes of the public key, then the signed bytes, as a little-endian integer modulo `L`. The encoding of the point `[S]B - [k]A` (RFC 8032, section 5.1.2) is equal to `R`, byte for byte. `B` is the base point.

The store does not decode `R`. Thus an `R` that is not the canonical encoding of a point fails condition 4. The store MUST NOT accept a signature by a different rule, for example a rule that multiplies by the cofactor.

**SGN-SIG-3.** A public key is the base64 encoding (RFC 4648, section 4) of 32 bytes. It is a valid public key only if each of these conditions is true:

1. The 32 bytes decode to a point by RFC 8032, section 5.1.3. Thus the integer `y` is less than `p`, the equation of the curve gives a value of `x`, and the encoding does not have `x` equal to 0 with the sign bit 1.
2. The point is not one of the 8 points of small order: `[8]A` is not the neutral point.

The text of a public key MUST be the exact encoding of its bytes: it has the padding character, and each unused bit of its last character is 0. A different text that a decoder reads as the same bytes is not a public key. This rule applies also to the text of a `signature` (SGN-STM-1, SGN-KEY-4), which has two padding characters. Thus one value has one text.

A request or a key set with a public key that is not valid has status `failed` and reason `field_type` (SGN-KEY-2, SGN-KEY-4). Thus the store keeps only valid public keys. A key of 32 zero bytes is a point of small order, and each party can make a signature that passes the check for it.

### The root key and the key set

**SGN-KEY-1.** A device store that declares the profile has a trust state. The trust state has these parts:

1. The root key: one public key, or no key. A store with no root key has no key set.
2. The key set: a version, which is an integer of 1 or more, and a list of zero or more signing keys. A signing key has a key ID and a public key. A key ID is a string of 1 to 128 characters that agrees with I-JSON, as a string of a descriptor (KND-SCH-4). No two signing keys of one key set have the same key ID.
3. The compromise marks: a set of key IDs.

A new store has no root key, no key set and no compromise mark. The trust state is not content of the store: it is in no read context, in no closure and in no bundle. Only `declare_statement_root` and `rotate_statement_keys` change it. `import` and `gc_collect` do not change it.

**SGN-KEY-2.** The request of `declare_statement_root` has the field `root_key`, a public key, and no other field. If the request has a different field, does not have `root_key`, or `root_key` is not a valid public key (SGN-SIG-3), the result has status `failed` with reason `unknown_field`, `field_count` or `field_type`, in this order. The application gets the root key through a channel that it trusts. The store cannot check this.

**SGN-KEY-3.** If the store has no root key, `declare_statement_root` makes the key of the request the root key, and the result is `ok` with no items. If the root key of the store is the key of the request, the result is `ok` with no items, and the store does not change. If the store has a different root key, the result has status `incompatible` and reason `root_mismatch`, and the store does not change. Thus only a key set that the root key signed changes the root key (SGN-KEY-5). If the holder of the root key loses it, or a different party gets it, the application makes a new device store.

**SGN-KEY-4.** A key set document is a JSON object that agrees with I-JSON (KND-SCH-4). It has the fields of this table, and no other field.

| Field | Value |
|---|---|
| `format` | `aavanam-statement-keys/v1` |
| `version` | An integer from 1 to 9007199254740991 |
| `keys` | A list of zero or more objects. Each object has the fields `key_id`, a key ID, and `public_key`, a valid public key (SGN-SIG-3), and no other field. No two objects have the same `key_id` |
| `compromised` | Optional. A list of one or more key IDs, with no duplicate. A key ID in this list is not the `key_id` of an object of `keys` |
| `root` | Optional. A valid public key (SGN-SIG-3): the root key from this key set on |
| `signature` | The base64 encoding of the 64 bytes of a signature of the signed bytes of the document (SGN-SIG-1) |

The request of `rotate_statement_keys` has the field `key_set`, a key set document, and no other field. If the request has a different field or does not have `key_set`, the result has status `failed` with reason `unknown_field` or `field_count`, in this order. If `key_set` does not agree with this clause, the result has status `failed` and reason `field_type`.

**SGN-KEY-5.** An `ok` `rotate_statement_keys` changes the trust state in one update: all of these changes or none (STS-MAL-2).

1. The key set of the store is the `version` and the `keys` of the document. A signing key of the earlier key set that is not in `keys` is not a signing key of the store.
2. Each key ID of `compromised` gets a compromise mark. A compromise mark does not end. A later key set does not remove it, also if its `keys` has an object with that key ID.
3. If the document has `root`, that key is the root key of the store.

The result is `ok` with no items. A key set with no `root` keeps the root key.

**SGN-KEY-6.** `rotate_statement_keys` does these checks in this order, after the checks of SGN-PRF-4 and SGN-KEY-4. It stops at the first check that fails, and the result has one reason and no items. The store does not change (STS-ENV-4).

1. The store has a root key. If not, the result has status `failed` and reason `trust_root_absent`.
2. If the store has a key set, and the RFC 8785 encoding of the document is the encoding of the document of that key set, the result is `ok`, and the store does not change. The store accepted these bytes before, so it does not check them again. Thus an application can send a key set again, also after that key set changed the root key.
3. The `signature` of the document passes the check of SGN-SIG-2 with the root key of the store. If not, the result has status `failed` and reason `signature_invalid`. The check uses the root key of before the call, also if the document has `root`.
4. The `version` of the document is more than the version of the key set of the store. A store with no key set has the version 0. If not, the result has status `incompatible` and reason `key_set_version`. Thus an earlier key set does not replace a later one.

### The import checks

**SGN-IMP-1.** For a device store and a local output store that declare the profile, an `import` has the checks of this topic. The store first does the checks of BUN-IMP-1, or of BUN-RAW-4 for a raw bundle, with the form of SGN-STM-1 for the field `statement`. Then it does the checks of SGN-IMP-2, then the checks of BUN-IMP-2 and of BUN-DLT-4, then the check of SGN-IMP-4. The checks of the write transaction come last (BUN-IMP-10, BUN-IMP-11). The store uses the trust state that its device store has at the start of the call. If a check of this topic fails, the result has one reason and no items, and the store does not change (BUN-IMP-4).

**SGN-IMP-2.** The store does these checks in this order, and it stops at the first check that fails. Each failure has status `failed`.

1. If the bundle has no statement and the store has no root key, the import has no other check of this topic. It is the import of the base profile.
2. If the bundle has no statement and the store has a root key, the reason is `statement_required`. Thus a store with a root key requires a statement for each import, and a bundle with its statement removed does not import.
3. If the bundle has a statement and the store has no root key, the reason is `trust_root_absent`. The store cannot check the statement, so it MUST NOT import the bundle as a bundle with no statement.
4. If the `key_id` of the statement has a compromise mark, the reason is `compromised_key`.
5. If the `key_id` of the statement is not the key ID of a signing key of the key set, the reason is `unknown_key`. A store with no key set has no signing key.
6. If the `signature` of the statement does not pass the check of SGN-SIG-2 with the public key of that signing key, the reason is `signature_invalid`.
7. If the statement is not the statement of the bundle (SGN-STM-2), the reason is `statement_mismatch`.

**SGN-IMP-3.** The store does the check of the signature before it compares the statement with the bundle, and before it reads a descriptor of the bundle. A statement that passes the checks of SGN-IMP-2 does not replace a check of document 11. The store still checks each descriptor and each digest (BUN-IMP-2, BUN-IMP-9 to BUN-IMP-11, BUN-DLT-4).

**SGN-IMP-4.** The signed set of a bundle with a statement is each descriptor of the bundle that is a root of the statement, and each descriptor of the bundle that such a root reaches through the typed reference fields (KND-DEP-1) of descriptors of the bundle only. If a check of BUN-IMP-2 or of BUN-DLT-4 fails, the result has the reasons of that check, and the store does not do the check of this clause. If each of these checks passes, the store does this check before its write transaction:

1. Each descriptor of the bundle MUST be in the signed set.
2. Each key of `payloads`, or the `digest` of each entry of a raw manifest, MUST be a digest that a descriptor of the signed set names in a payload field.

If not, the result has status `failed` and one reason, `unsigned_content`. The `refs` of the reason name each descriptor of the bundle that is not in the signed set, in ascending order. Thus the store adds no object and no bytes that the roots of the statement do not fix (SGN-STM-2). A bundle of `export` agrees with this check: in a full bundle and in a delta bundle, each descriptor of the bundle is on a path from a root in which no object is in the base closure (BUN-EXP-2, BUN-DLT-2).

**SGN-IMP-5.** If each check passes, the result is the result of the same import with no statement on a store with no root key (BUN-IMP-3). The store does not keep the statement, and the result does not have it. A device store that later exports gives a bundle with no `statement` (SGN-STM-3).

**SGN-IMP-6.** A compromise mark and a change of the key set apply to each later import. They do not remove or mark the content of an earlier import. The application knows the key of each bundle that it imported. After a compromise mark, the application decides which content it keeps, and it removes the other content with `gc_collect` (BUN-RMV-4).

### The requirements of a root and the active set

**SGN-SET-1.** (withdrawn) SGN-SET-5 replaces this clause. This clause kept one pair for each root and each required root of a statement. Thus an import of N roots and M required roots added N times M pairs, and a repeated root added the same pairs again.

**SGN-SET-2.** Only an `ok` `import` adds a pair, and only `gc_collect` removes a pair. A `gc_collect` that removes the object of a root (LIF-GC-5) removes each pair of that root in the same update. A later import of a bundle with the same root and a different statement adds pairs, and it removes no pair. Thus an earlier statement with fewer requirements does not remove a requirement of a later statement (SGN-STM-4). The record is not a part of the trust state (SGN-KEY-1), and it is not content of the store: it is in no read context, in no closure and in no bundle. No operation returns it.

**SGN-SET-3.** On a device store that declares the profile, `activate_set` does the check of this clause after the checks of BUN-SET-3, only if each root of the request passes them. A missing requirement of a root of the request is the required root of a pair of that root, if that required root is not a value of `roots`. If one or more roots of the request have a missing requirement, the result has status `incompatible`. It has one reason `requirement_missing` for each such root, in the order of `roots`. The `refs` of a reason are the root, then each missing requirement of that root in ascending order of the reference text. The result has no items, and the store and its active set do not change. The check reads the record in the transaction of BUN-SET-4. If a root fails a check of BUN-SET-3, the store does not do the check of this clause, and BUN-SET-3 gives the result.

**SGN-SET-4.** A root with no pair has no requirement. Thus if no root of the request has a pair, `activate_set` gives the result of BUN-SET-4, as on a store of the base profile. A required root that the store has is still a missing requirement if it is not a value of `roots`. A change of the record does not change the active set or the result of `active_set` (BUN-SET-6). If an import adds a pair for a root of the active set, the active set stays, and the next `activate_set` does the check.

**SGN-SET-5.** A device store that declares the profile has a requirement record. The record is a set of entries. An entry has a statement digest, a set of roots and a set of required roots. Each root and each required root is a reference. The statement digest of a statement is the text `sha256:` and the 64 lowercase hexadecimal digits of the SHA-256 digest of its signed bytes (SGN-SIG-1). No two entries have the same statement digest. The record has the pair of a root and a required root if an entry has that root in its roots and that required root in its required roots. A new store has an empty record.

If an `import` on a device store is `ok`, and its bundle has a statement with the field `requires`, the store adds each value of `roots` of the statement to the roots of the entry of its statement digest. It adds each value of `requires` to the required roots of that entry. If the record has no entry with that statement digest, the store adds the entry. A set has each value one time. Thus a repeated root of the statement is one root of the entry, and a replay of the statement adds no value. The record keeps one value for each different root and each different required root of an entry, and not one value for each pair. The store adds the values in the same update as the content of the import: all of them or none (BUN-UPD-6).

A `gc_collect` that removes the object of a root removes that root from the roots of each entry, in the same update (SGN-SET-2). Then it removes each entry that has no root. A local output store and a writer store have no record. An import on a local output store adds no entry.

### The rows of a device file

**SGN-DEV-1.** A device store of the layout `aavanam/device-sqlite/v1` (document 21) keeps the trust state in these `meta` rows of the device file (DEV-PRF-2). The output file has none of these rows. The local output store reads the rows of the device file (DEV-OUT-2, SGN-PRF-4).

| Key | Value |
|---|---|
| `statement_root` | The root key, as the base64 text of SGN-SIG-3. A file with no such row has no root key |
| `statement_keys` | The RFC 8785 text of the key set document of the last `ok` `rotate_statement_keys` that changed the store, with its `signature`. A file with no such row has no key set |
| `statement_compromised` | The RFC 8785 text of the list of the key IDs with a compromise mark, in ascending order of their code points. A file with no such row has no compromise mark |

**SGN-DEV-2.** A store adds or changes these rows only in the `BEGIN IMMEDIATE` transaction of an `ok` `declare_statement_root` or `rotate_statement_keys` that changes the trust state. The two operations change no other row and no table. An import does not add, change or delete these rows (DEV-UPD-3), and `gc_collect` does not delete them (DEV-RMV-3). A file of an earlier version of the layout has none of these rows (DEV-MIG-1), and a store adds them to such a file only as this clause states (DEV-MIG-5). A reader of an earlier version of the layout does not read these rows. That reader does not do the checks of this document.

**SGN-DEV-3.** (withdrawn) SGN-DEV-4 replaces this clause. This clause kept the requirement record in the table `requirements`, with one row for each pair.

**SGN-DEV-4.** A device store of the layout `aavanam/device-sqlite/v1` keeps the requirement record (SGN-SET-5) in two tables of the device file. The table `requirement_roots` has the columns `statement` and `root`. A row is one root of an entry. The table `required_roots` has the columns `statement` and `required`. A row is one required root of an entry. In each table, `statement` is the statement digest of the entry, and the key is the two columns. Each value is a reference in the text form `sha256:` and 64 lowercase hexadecimal digits. The output file has no such table.

For a store that declares the profile, the transaction of DEV-UPD-1 of an `ok` import also adds the rows of the values that the import adds (SGN-SET-5). The transaction of DEV-RMV-3 also deletes each row of `requirement_roots` whose `root` is an object that the call removes. Then it deletes each row of `required_roots` whose `statement` is in no row of `requirement_roots` (SGN-SET-2). No other transaction adds or deletes a row of the two tables. A file with no such table has an empty record. A store adds the two tables in the transaction that adds their first rows (DEV-MIG-5). The tables are not content of the store (DEV-LAY-3). A reader of an earlier version of the layout does not read the tables, and its `activate_set` does not do the check of SGN-SET-3.
