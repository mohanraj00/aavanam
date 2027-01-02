# User stores

State: normative. Prefix: `USR`. Profile: `aavanam/user-store/v1`.

## Scope

This document defines the user store profile `aavanam/user-store/v1`. A user store keeps the changed records of one user of an application, for example a preference or a task. It is not a knowledge store (constitution, "The user store"). It has typed records with revisions, requests with an intent and a receipt, one writer at a time, and an erase of one key.

The application owns the meaning of a type, the decision of a change, the access control and the deletion policy. The topic `BAK` gives the encrypted backup file, its export and its restore. The topic `SEA` gives the sealed form, which encrypts the content at rest. The Python reference and the Go device module have the sealed form. The browser module does not have it yet. The form for a server database is outside this version of the document.

The profile is experimental ([COMPATIBILITY.md](../COMPATIBILITY.md)).

## Topics

| Topic | Subject |
|---|---|
| `PRF` | The profile, its tables, the role and the envelope |
| `ISO` | The separation from a knowledge store |
| `ID` | The store identity, the generation and the sequence |
| `REC` | Records and their revisions |
| `REQ` | Requests: intents, receipts and acknowledgments |
| `CMT` | The commit of a decision |
| `ERS` | The erase |
| `WRT` | The writer role |
| `BAK` | The backup file: its body, its encryption, the export, the erase list and the restore |
| `SEA` | The sealed form: the encryption of the content at rest |

## Clauses

### The profile and its tables

**USR-PRF-1.** This document specifies the profile `aavanam/user-store/v1`. A store declares it in place of the base profile, and not together with it. Such a store is a user store. It is not a store of `aavanam/base/v1`, so a clause of a different document applies to it only where this document says so. No clause of this document applies to a store of the base profile. The operations of USR-PRF-3 have no row in the operation table of document 03. Thus a store of the base profile gives `unsupported_operation` for each of them (STS-MAL-5).

**USR-PRF-2.** The profile has the reason codes of the reason table of this clause, in the form of the reason table of document 03. A user store also uses the reason codes of document 03. STS-RSN-1 to STS-RSN-4, STS-SET-1 to STS-SET-4, STS-ENV-1 to STS-ENV-4, STS-MAL-1 and STS-MAL-2 apply to a user store. The operation table of USR-PRF-3 takes the place of the operation table of document 03 in these clauses. For an operation that is not in the table of USR-PRF-3, USR-PRF-4 takes the place of the last sentence of STS-SET-3, and it comes before STS-MAL-1.

The reason table of the profile:

| Code | Status | Meaning |
|---|---|---|
| `unknown_user_key` | `not_found` | The store has no revision of the key (USR-REC-4) |
| `unknown_revision` | `not_found` | The key has no revision with the number (USR-REC-4) |
| `record_erased` | `not_found` | An erase removed the value of the revision (USR-REC-4, USR-ERS-6) |
| `unknown_request` | `not_found` | The store has no request with the request key or with the number (USR-REQ-6, USR-REQ-8) |
| `request_erased` | `not_found` | An erase removed the content of the request (USR-ERS-6) |
| `intent_missing` | `not_found` | The commit names a stored intent, and the store has no request with the request key (USR-CMT-3) |
| `receipt_missing` | `not_found` | The request has no receipt to acknowledge (USR-REQ-8) |
| `source_missing` | `not_found` | A source names a revision or a request that the store does not have (USR-REC-6) |
| `source_erased` | `incompatible` | An erase removed a source, or the commit itself would erase it (USR-REC-6, USR-ERS-5) |
| `request_conflict` | `incompatible` | The store has the request key with different content (USR-REQ-3, USR-CMT-3) |
| `revision_moved` | `incompatible` | The current revision of a key is not the expected revision (USR-CMT-5) |
| `number_moved` | `incompatible` | The next number of an intent is not the number of the call (USR-REQ-9) |
| `writer_busy` | `incompatible` | A different grant has the writer role (USR-WRT-2) |
| `writer_lost` | `incompatible` | The grant of the call does not have the writer role (USR-WRT-3 to USR-WRT-5) |
| `repeated_key` | `failed` | A commit names one key more than one time in `writes` and `erases` (USR-CMT-3) |
| `seal_limit` | `failed` | The data key of a sealed store cannot make the seals that the operation needs (USR-SEA-4) |
| `store_not_empty` | `incompatible` | The store of a restore is not a new store (USR-BAK-7) |
| `store_mismatch` | `incompatible` | The body or an erase entry has the ID of a different store (USR-BAK-7) |
| `backup_too_large` | `failed` | The body of a backup is larger than the limit (USR-BAK-4) |
| `unknown_backup_format` | `incompatible` | The file does not start with the format identity of USR-BAK-11 (USR-BAK-7) |
| `backup_refused` | `failed` | The check of the file failed: the key is wrong, or the file is not complete or changed (USR-BAK-7) |
| `store_superseded` | `incompatible` | The application told the store about a newer generation, so the store is read only (USR-WRT-7) |
| `generation_conflict` | `incompatible` | The store knows a different generation with the same number (USR-WRT-8) |
| `backup_invalid` | `failed` | The body of a backup does not agree with its form (USR-BAK-5) |

**USR-PRF-3.** A user store has the operations of the operation table of this clause. The table has the form of the operation table of document 03. A store can be without `user_export`, `user_restore` and `user_supersede` (USR-BAK-1).

The operation table of the profile:

| Operation | Document | Statuses |
|---|---|---|
| `user_info` | 28 | `ok`, `failed` |
| `user_acquire` | 28 | `ok`, `incompatible`, `failed` |
| `user_release` | 28 | `ok`, `incompatible`, `failed` |
| `user_intent` | 28 | `ok`, `incompatible`, `not_found`, `failed` |
| `user_commit` | 28 | `ok`, `incompatible`, `not_found`, `failed` |
| `user_ack` | 28 | `ok`, `incompatible`, `not_found`, `failed` |
| `user_get` | 28 | `ok`, `partial`, `not_found`, `failed` |
| `user_list` | 28 | `ok`, `partial`, `failed` |
| `user_request` | 28 | `ok`, `not_found`, `failed` |
| `user_requests` | 28 | `ok`, `partial`, `failed` |
| `user_erases` | 28 | `ok`, `partial`, `failed` |
| `user_export` | 28 | `ok`, `failed` |
| `user_restore` | 28 | `ok`, `incompatible`, `failed` |
| `user_supersede` | 28 | `ok`, `incompatible`, `failed` |

**USR-PRF-4.** A user store has the role `user`. The application selects the role when it creates the store. The role does not change, and a request does not name it. A user store has no device store and no local output store. The roles of BUN-IMP-5 are the roles of a store of the base profile. For an operation that is not in the table of USR-PRF-3, a user store MUST give status `unsupported` with one reason, no items and no change of the store. The first line that applies gives the reason:

1. The operation has no row in the operation table of document 03: `unsupported_operation`.
2. The row of the operation gives only `unsupported`: `reserved_profile`, with empty `refs` and the profile of the operation in `capabilities` (RSV-RSP-1).
3. The operation is an operation of document 19: `producer_section_absent`.
4. In all other cases: `unsupported_role`.

The store does not check the input of such a call. Thus an input that is not valid has the same result.

**USR-PRF-5.** The envelope field `operation_profile` of each result of a user store is `aavanam/user-store/v1`, and `context` is null. The result of an operation of USR-PRF-3 has these additional envelope fields, also if it is not `ok`: `store_id`, `generation` and `sequence` (USR-ID-1 to USR-ID-3). They and the items are of one state of the store: the state after the change, or the state at the check for a read or a refusal. If the store cannot read them, for example with `storage_error`, they are null. A result of `user_info`, `user_acquire`, `user_release` and `user_supersede` has no items. A result of `user_intent`, `user_commit`, `user_ack`, `user_export` or `user_restore` that is not `ok` has an empty item list.

**USR-PRF-6.** The profile has a minor version, as the base profile has (SPEC.md, "Profiles and versions"). The profile is at minor version 1. Version 0 is the first version. Version 1 adds the operations `user_export`, `user_restore` and `user_supersede`, the sealed form, and the envelope fields `cleanup` and `superseded_by`.

**USR-PRF-7.** Each request is a JSON object. The store checks its form before all other checks of the operation. For one object, the order is: a field that its clause does not give (`unknown_field`), a required field that is absent (`field_count`), and a value with a different form (`field_type`). The store checks the request first, with each list that must have objects as entries. Then it checks each of these objects in the same way, in the order of the fields in this document and then in the order of the list. The first fault gives the one reason. These forms apply to each value:

- A string has no surrogate code point and no Unicode noncharacter (RFC 7493, section 2.1).
- An integer is from the lowest value that its clause gives to 9007199254740991. `true` and `false` are not integers.
- Bytes are a base64 text (RFC 4648, section 4) with its padding. The text is the one canonical encoding of its bytes.
- A set is a list with no entry two times. The order of the entries has no meaning. Two objects are equal if they have the same fields with the same values. The store checks a set after it checked the form of its entries.

**USR-PRF-8.** The operations of one user store have one serial order, also if they come from different processes. An operation that ended before a different operation started is before it in this order. Each check of stored data, the change, the new `sequence` and the new `number` of an operation are in the same transaction. Thus no other operation can change the data between the check and the change.

### The separation from a knowledge store

**USR-ISO-1.** A user store has no descriptor, no payload, no catalog, no head, no snapshot, no storage section, no read context, no input lock and no bundle. No result of a store of the base profile contains data of a user store. Data of a user store MUST NOT satisfy a reference, a payload or a closure of a store of the base profile (KND-DEP-3).

**USR-ISO-2.** A source (USR-REC-6) names only a record or a request of the same user store. The value of a record can contain the reference of a descriptor. The store does not read the value, so such a reference is not a dependency.

**USR-ISO-3.** The stored form of a user store is separate from the stored form of a store of the base profile. An implementation MUST refuse to open a user store as a store of the base profile, and a store of the base profile as a user store. The refusal is an error of the open, and it does not change the store.

### The store identity, the generation and the sequence

**USR-ID-1.** `store_id` is a string that the store makes at random when the application creates it. Two stores do not have the same `store_id`, except a store and its restored copies. Only a restore changes it: the store gets the ID of the backup (USR-BAK-8).

**USR-ID-2.** `generation` is an object with the fields `number` and `id`. A new store has the number 1 and a random `id`. Only a restore changes the generation: it makes a new one (USR-BAK-8).

**USR-ID-3.** `sequence` is an integer. A new store has the sequence 0. Each `user_intent`, `user_commit` and `user_ack` that changes the store increases it by 1. A refusal, a read, an identical retry, `user_acquire`, `user_release` and `user_supersede` do not change it. A `user_restore` sets it (USR-BAK-8).

**USR-ID-4.** The request of `user_info` has no fields. The result has no items, the envelope fields of USR-PRF-5, the envelope field `cleanup` (USR-SEA-7) and the envelope field `last_number`: the number of the last intent (USR-REQ-4), or 0 if the store has none. A store that has `user_supersede` also gives the envelope field `superseded_by` (USR-WRT-7). An erase does not change `last_number`. The operation needs no writer role, and it changes nothing. The values are for information only: a different process can change the store after the call. The result of `user_acquire` has the values after the caller has the writer role (USR-WRT-2).

### Records

**USR-REC-1.** A record is all revisions of one key. A key is a string with one or more characters. The store compares keys as exact strings, with no change of case or of Unicode normalization. A revision has these fields:

| Field | Value |
|---|---|
| `key` | The key |
| `revision` | The number of the revision, an integer of 1 or more |
| `state` | `live` or `erased` |
| `type` | The declared type of the value, a string with one or more characters |
| `value` | The value, bytes. The store gives back the same bytes |
| `sources` | The declared sources of the value (USR-REC-6) |
| `request` | The request key of the commit that wrote the revision |

A revision with the state `erased` has only the fields `key`, `revision` and `state`. The store does not interpret a type or a value.

**USR-REC-2.** The first revision of a key has the number 1. Each new revision has the number of the current revision plus 1. There is one exception: a restore can make an erased revision with a higher number (USR-BAK-8), and the key then has no revision with the numbers between. The current revision of a key is the revision with the highest number. A write makes a new revision also if the value is the same. It does not change an earlier revision. An earlier revision stays readable until an erase removes its value.

**USR-REC-3.** The request of `user_get` has the field `reads`, a list with one or more objects. Each object has the field `key` and the optional field `revision`, an integer of 1 or more. With no `revision`, the object names the current revision. The operation needs no writer role.

**USR-REC-4.** The result of `user_get` has one item for each object of `reads`, in the order of `reads`. The items come from one state of the store. If the revision has the state `live`, the item is `ok` with the fields of USR-REC-1. If the store has no revision of the key, the reason of the item is `unknown_user_key`. If the key has no revision with the number, the reason is `unknown_revision`. If the revision has the state `erased`, the reason is `record_erased`. The store MUST NOT give an earlier revision in the place of a current revision with the state `erased`.

**USR-REC-5.** The request of `user_list` can have the fields `prefix`, a string, `after`, a string, and `limit`, an integer of 1 or more. The result has one item for the current revision of each key, in the ascending order of the UTF-8 bytes of the key. With `prefix`, only a key that starts with this string has an item. With `after`, only a key that is after this string in the order has an item. Each item is `ok` with the fields of USR-REC-1, also for the state `erased`. With no `limit`, the result has all items. If there are more items than `limit`, the result has the first `limit` items and status `partial` with reason `bounds_reached` (STS-ENV-3). The operation needs no writer role.

**USR-REC-6.** A source states that the application made the content from a different content of this store. It is an object in one of two forms: `{"key", "revision"}` names one revision, and `{"request"}` names the content of one request. An object with the field `request` has the second form, and each other object has the first form. `sources` is a set. The field is always required, so the application states an empty list if the content has no source. If a source names a revision or a request that the store does not have, the reason is `source_missing`. If its state is `erased`, the reason is `source_erased`. The store checks the sources in the order of the list. The application declares each source. The store cannot find a source that the application did not declare, and its results do not claim more.

### Requests

**USR-REQ-1.** A request is the record of one decision of the application. Its request key is a string with one or more characters. A request can have an intent, a receipt and an acknowledgment. The intent keeps the input before the decision. The receipt keeps the decision and names the changes that it made. A request has one of these states:

| State | Meaning | Next state |
|---|---|---|
| `open` | The request has an intent and no receipt | `committed`, `erased` |
| `committed` | The request has a receipt and no acknowledgment | `acknowledged`, `erased` |
| `acknowledged` | The request has a receipt and an acknowledgment | `erased` |
| `erased` | An erase removed the content of the request | None |

**USR-REQ-2.** `user_intent` writes an intent. The request can have the fields `number` (USR-REQ-9) and `grant` (USR-REQ-10). It has these fields, and each one is required:

| Field | Value |
|---|---|
| `request` | The request key |
| `type` | The declared type of the input, a string with one or more characters |
| `input` | The input, bytes |
| `affects` | A set of keys. The input contains a proposed value for each of these keys |
| `sources` | The declared sources of the input (USR-REC-6) |

With no `grant`, the operation needs no writer role. Thus a process can add an intent while a different process has the writer role, and also while no process has it.

**USR-REQ-3.** If the call has a `grant`, the store checks it first (USR-REQ-10). If the store does not have the request key, the store checks `number` (USR-REQ-9), checks the sources and writes the intent. If the store has the request key, the first line that applies gives the result, and nothing changes:

1. The state is `erased`: `request_erased`. An erase does not make a request key free again.
2. The request has an intent with the same `type`, `input`, `affects` and `sources`, and the call has no `number` or the number of this intent: status `ok`. The two sets are equal if they have the same entries in any order.
3. In all other cases: `request_conflict`.

An `ok` result has one item with the fields `request`, `number`, `state` and `repeated`. `repeated` is `false` if this call wrote the intent, and `true` for line 2.

**USR-REQ-4.** `number` is an integer. The first intent of a store has the number 1, and each new intent has the number of the last intent plus 1. The numbers have no gap. An erase does not change a number and does not make it free. The number of an intent is not the sequence of the store, because a commit and an acknowledgment also increase the sequence.

**USR-REQ-5.** The content of a request has these fields:

| Field | Value |
|---|---|
| `request` | The request key |
| `number` | The number of the intent, or null for a request with no intent |
| `state` | The state |
| `intent` | An object with `type`, `input`, `affects` and `sources`, or null |
| `receipt` | An object with the fields of USR-CMT-6, or null |

For the state `erased`, the content has only the fields `request`, `number` and `state`.

**USR-REQ-6.** The request of `user_request` has exactly one of the fields `request`, a request key, and `number`, an integer of 1 or more. If it has both or none, the reason is `field_count`. The result has one item. If the store does not have the request, the reason is `unknown_request`. If the state is `erased`, the reason is `request_erased`. In all other cases, the item is `ok` with the fields of USR-REQ-5. The operation needs no writer role.

**USR-REQ-7.** The request of `user_requests` can have the fields `states`, a set of one or more states of USR-REQ-1, `after`, an integer of 0 or more, and `limit`, an integer of 1 or more. The result has one item for each request with an intent, in the ascending order of `number`. With `states`, only a request in one of these states has an item. With `after`, only a request with a higher number has an item. Each item is `ok` with the fields of USR-REQ-5, also for the state `erased`. `limit` has the rule of USR-REC-5. The operation needs no writer role.

**USR-REQ-8.** The request of `user_ack` has the fields `grant` and `request`. The store checks the grant (USR-WRT-4). If the store does not have the request key, the reason is `unknown_request`. If the state is `erased`, the reason is `request_erased`. If the state is `open`, the reason is `receipt_missing`. If the state is `committed`, the store records the acknowledgment. If the state is `acknowledged`, nothing changes. An `ok` result has one item with the fields `request`, `state` and `repeated`. `repeated` is `true` if the request had the state `acknowledged` before the call.

**USR-REQ-9.** The optional field `number` of `user_intent` is an integer of 1 or more. It is the number that the application expects for the new intent. If the store does not have the request key and `number` is not the number of the last intent plus 1, the reason is `number_moved`, and nothing changes. Thus an input can contain its own number:

1. The application reads `last_number` with `user_info` (USR-ID-4).
2. It makes the input with `last_number` plus 1, and calls `user_intent` with this `number`.
3. If the reason is `number_moved`, a different intent has the number. The application starts again at step 1.

If two calls with different request keys expect the same number, one call at most gets it (USR-PRF-8). The check of the request key comes first. Thus an identical retry gives `ok` also after later intents.

**USR-REQ-10.** The optional field `grant` of `user_intent` states that the application adds this intent only as the holder of the writer role, for example for the result of its own action. The store checks the grant as USR-WRT-4 says, after the form of the request and before the check of the request key. If the grant does not have the role, the reason is `writer_lost`, and nothing changes, also for a known request key. The grant is not a part of the intent. Thus the intent does not keep it, and a retry with a different grant or with no grant is identical (USR-REQ-3).

This check stops a slow holder that lost the role. Without it, this holder could write a value again after a new holder erased it.

### The commit

**USR-CMT-1.** `user_commit` writes one receipt and all changes of its decision. The request has these fields, and each one is required:

| Field | Value |
|---|---|
| `grant` | The grant of the writer role (USR-WRT-1) |
| `request` | The request key |
| `intent` | `stored` if the request has a stored intent, or `none` if it has none |
| `type` | The declared type of the decision, a string with one or more characters |
| `decision` | The decision, bytes |
| `sources` | The declared sources of the decision (USR-REC-6) |
| `writes` | A list of the new revisions. Each entry has the fields `key`, `expected`, `type`, `value` and `sources` |
| `erases` | A list of the keys to erase. Each entry has the fields `key` and `expected` |

`writes` and `erases` can be empty. A commit with two empty lists closes an open intent with no change of a record.

**USR-CMT-2.** With `intent` equal to `none`, the application writes a change that has no input to keep, for example a counter of its progress. The request then has no intent and no number, and `user_requests` does not give it.

**USR-CMT-3.** The store checks a `user_commit` in these steps. The first step that gives a result ends the operation, and nothing changes.

1. The form of the request (USR-PRF-7).
2. The grant: `writer_lost` (USR-WRT-4).
3. The request key. If the state is `erased`, the reason is `request_erased`. If the request has a receipt, USR-CMT-4 gives the result. If the request is `open` and `intent` is `none`, the reason is `request_conflict`. If the store does not have the request key and `intent` is `stored`, the reason is `intent_missing`.
4. A key that occurs two times in `writes` and `erases` together: `repeated_key`.
5. The expected revision of each entry of `writes` and of `erases`: `revision_moved` (USR-CMT-5).
6. The sources of the decision, and then the sources of each entry of `writes`, in the order of the list: `source_missing` or `source_erased` (USR-REC-6, USR-CMT-7).
7. The content that the commit erases and also uses: `source_erased` (USR-ERS-5).
8. In a sealed store, the number of seals that the commit needs (USR-SEA-4).

**USR-CMT-4.** If the request has a receipt, the store compares the call with the commit that wrote it. If `intent`, `type`, `decision`, `sources`, `writes` and `erases` are the same, the result is `ok`, and nothing changes. The item has the present state of the request, the stored receipt and `repeated` equal to `true`. The order of `writes` and of `erases` counts. The grant does not count. In all other cases, the reason is `request_conflict`. The store makes this check before the check of the expected revisions. Thus a retry after a lost answer gives the receipt, and not `revision_moved`. One request key has one receipt at most.

**USR-CMT-5.** `expected` is an integer of 0 or more. It is the number of the current revision of the key, or 0 if the store has no revision of the key. If it is a different number, the reason is `revision_moved`. The current revision can have the state `erased`. An application that writes a new value after an erase thus expects the number of the erased revision.

**USR-CMT-6.** A commit that passes each step of USR-CMT-3 does these actions in one transaction. If one action fails, nothing changes (STS-MAL-2).

1. It erases the content of USR-ERS-2.
2. It writes one new revision for each entry of `writes`, with the state `live`.
3. It writes one new revision for each entry of `erases`, with the state `erased`, and one erase entry (USR-ERS-7).
4. It writes the receipt, and the request gets the state `committed`.

The result has one item with the fields of USR-REQ-5 and the field `repeated` equal to `false`. The receipt has these fields:

| Field | Value |
|---|---|
| `type`, `decision`, `sources` | The values of the request |
| `writes`, `erases` | One object for each entry, with the fields `key` and `revision`: the new revision |
| `sequence` | The sequence of the store after the commit |
| `generation` | The generation of the store at the commit |

**USR-CMT-7.** A source of the decision names only content that the store has before the commit. Thus it can name the request of the commit if the request has a stored intent. A source of an entry of `writes` can also name these two new objects of the same commit:

- The new revision of an earlier entry of `writes`. Its number is `expected` plus 1.
- The request of the commit, also with `intent` equal to `none`. The value then comes from the content of this request.

**USR-CMT-8.** If the process stops, the store has the full state before a transaction or the full state after it. An open store shows no part of a transaction to a reader. An action outside the store, for example a message to a different system, is not in the transaction. The application then uses the request key at the receiver of that action also.

### The erase

**USR-ERS-1.** An entry of `erases` in a commit erases one key. It removes each value of the key and the content that the declared links connect to it. The key can have no revision, with `expected` 0. The erase then removes the content of an intent that names the key in `affects`, and the key gets revision 1 with the state `erased`. There is no operation that erases a part of a value. Thus an application keeps values with different sources in different records.

**USR-ERS-2.** The store finds the content to erase in these steps. The state is the state before the commit.

1. Select each revision of each key in `erases` that has the state `live`.
2. Select each request whose intent has one of these keys in `affects`, in the state `open`, `committed` or `acknowledged`.
3. Select each request that wrote a selected revision.
4. Select each revision and each request with a source that names a selected revision or a selected request. The sources of a request are the sources of its intent and of its receipt.
5. Do steps 3 and 4 again until they select nothing new.

The walk goes from a content to what the application made from it. It does not go in the other direction:

- A selected request does not select the other revisions that it wrote. Such a revision is selected only through its own sources. A value that the application declares with no source thus stays.
- A selected revision does not select its sources. If the content of a request holds a value of a key, the application states this with `affects`, or it writes the key in the same request.

An erased revision has no link. Thus a second erase of a key does not select the request that made the first erase.

**USR-ERS-3.** The store removes the content of each selected revision and of each selected request, and gives it the state `erased`. A revision keeps only `key`, `revision` and `state`. A request keeps only `request`, `number` and `state`. The store MUST also remove the content from each index, each cache and each other copy that it reads for a result. This is a part of the transaction of USR-CMT-6.

**USR-ERS-4.** If step 4 of USR-ERS-2 selects the current revision of a key that is not in `erases`, and `writes` has no entry for the key, the key gets a new revision with the state `erased`. Thus a decision from before the erase gives `revision_moved` for this key also. The earlier revisions of this key that are not selected stay readable. The key gets no erase entry.

**USR-ERS-5.** A commit MUST NOT use content that it erases. The reason is `source_erased` in these cases:

- USR-ERS-2 selects a source of the decision or a source of an entry of `writes`.
- USR-ERS-2 selects the request of the commit, for example because its intent has a key of `erases` in `affects`.

Thus an intent for an erase does not have the key in `affects`, and its input contains no value of the key.

**USR-ERS-6.** After an erase, no operation gives an erased content, and no operation gives a substitute for it. A read gives `record_erased` or `request_erased`, or the state `erased`. If an application must calculate a result again and needs an erased content, this shows that the content is not available.

**USR-ERS-7.** Each entry of `erases` of a committed request makes one erase entry with the fields `key`, `revision`, `sequence` and `generation`. `revision` is the number of the new revision. It shows that no revision of the key up to this number has a value. An erase entry has no value and no digest of a value. A later erase does not remove it, and a restore keeps it. An entry keeps the sequence and the generation of its commit.

**USR-ERS-8.** The request of `user_erases` can have the fields `after`, an integer of 0 or more, and `limit`, an integer of 1 or more. The result has one item for each erase entry, in the ascending order of `sequence` and then of the position in `erases`. After a restore, entries of different commits can have the same sequence. USR-BAK-8 then gives their order. With `after`, only an entry with a higher sequence has an item. `limit` has the rule of USR-REC-5, with one addition: the result also has the other entries of its last sequence. If no entry then stays outside the result, the status is `ok`. Thus an application can use the last sequence of a result as the next `after`, and it misses no entry. The operation needs no writer role.

**USR-ERS-9.** A key and a request key stay in the store after an erase. An application MUST NOT put a personal value in a key or in a request key. An erase removes the content from the results of the store. It does not reach a copy outside the store, for example an earlier backup, and it does not reach storage that a database did not use again (constitution, "Revisions and the erase of a user store").

### The writer role

**USR-WRT-1.** A user store has one writer role. A grant is the right to use the role. One grant at most has the role at one time. `user_commit` and `user_ack` need the role. A grant is a string that the store makes at random, with 128 random bits or more. The store does not give one grant two times, also not after a stop of the process or after a restore. A grant is not authentication.

**USR-WRT-2.** The request of `user_acquire` has the field `life`, an integer of 1 or more, and the optional field `grant`. `life` is the time in seconds after which the grant ends. It starts at the time of the store clock in the transaction of the call. With no `grant`: if a grant has the role, the result has status `incompatible` with reason `writer_busy`, and nothing changes. If no grant has the role, the store makes a new grant and gives it the role. The result has no items and the envelope field `grant`.

**USR-WRT-3.** With `grant`, `user_acquire` sets a new life of this grant. If the grant has the role, its life starts again at the time of the call with the new `life`, which can be shorter. The result has the same `grant`. If the grant does not have the role, the reason is `writer_lost`. The store does not give the role back to it, also if no other grant has the role.

**USR-WRT-4.** `user_commit` and `user_ack` have the field `grant`, and `user_intent` can have it (USR-REQ-10). In the transaction of the change, the store MUST check that this grant has the role. If it does not, the reason is `writer_lost`, and nothing changes. An unknown grant has the same result.

**USR-WRT-5.** A grant loses the role at the first of these events, and at no other event:

- `user_release` with this grant. The request has only the field `grant`. The result has no items. If the grant does not have the role, the reason is `writer_lost`.
- The end of its life: an operation of the writer role finds the store clock at the start of the life plus `life` seconds, or later. The operations of the writer role are `user_acquire`, `user_release`, `user_commit`, `user_ack` and `user_intent` with a `grant`.
- A `user_supersede` that makes the store read only (USR-WRT-7).
- The end of its holder, if the store can know it. For example, a store in a file can hold a lock of the operating system for the process that got the grant. An implementation states if it has this rule.

A new `user_acquire` with no grant does not take the role from a grant. After the event, the grant does not get the role again. An operation that finds the end of a life records it, also if the operation gives `writer_lost`. Thus a clock that goes back does not give the role back. If an operation of the writer role finds that the store clock is before the start of a life, the life starts again at the present time. Thus a clock that goes back makes a life longer by one `life` at most from this operation.

**USR-WRT-6.** The operations with no grant are `user_info`, `user_intent` without the field `grant`, `user_get`, `user_list`, `user_request`, `user_requests`, `user_erases`, `user_export`, `user_restore` and `user_supersede`. Each of them uses one state of the store, or one transaction for `user_intent`, `user_restore` and `user_supersede`. A holder of the role does not stop them, except for `user_restore` (USR-BAK-7).

**USR-WRT-7.** A restore on a second device gives a second store with the same `store_id` and a newer generation (USR-BAK-8). The two stores do not know each other. An application that moves the writer role to the second store tells the first one: it sends `user_supersede` with the generation of the second store. The request has the required fields `store_id`, a string, and `generation`, in the form of USR-BAK-6. If `store_id` is not the ID of the store, the reason is `store_mismatch`.

If the number of `generation` is above the number of the store, the store becomes read only, and the grant that has the writer role loses it. The store keeps the newest generation that it got. This state stays after each new open, and no operation ends it. In this state, `user_acquire`, `user_intent`, `user_commit` and `user_ack` give `store_superseded`. This check is after the check of the form (USR-PRF-7) and before all other checks. Thus an identical retry also gives `store_superseded`. The reads and `user_export` work as before.

The results of `user_supersede` and `user_info` have the envelope field `superseded_by`: the newest generation that the store got and that is newer than its own, or null. `user_supersede` has this field only if the result is `ok`.

**USR-WRT-8.** The number gives the order of two generations. In `user_supersede`, the store compares `generation` with its own generation and with `superseded_by`:

- If one of the two has the same number and a different `id`, the reason is `generation_conflict`, and nothing changes. Two restores of one backup can give this. They have no order, so the application selects one of the two stores. It makes a new backup of this store and restores it with a `newest_generation` that is the number of the two or more (USR-BAK-6).
- If the number is not above each of the two, the result is `ok`, and nothing changes.

**USR-WRT-9.** A store that does not get the newer generation stays writable. Thus a device with no connection can make changes after the move. These changes stay on that device, and the profile does not merge them into the second store. A change in the first store after the export is also not in the second store. An application that must prevent this stops its writes before the export, or it asks its own service before each write. A read-only store makes no erase. Thus an application that must remove a value also from the first device deletes that store. `user_supersede` is not an access control: a person who can write to the files can remove the state.

### The backup and the restore

**USR-BAK-1.** A backup is one encrypted file with the state of one user store. `user_export` makes it, and `user_restore` writes it into a new user store. An implementation has these two operations and `user_supersede` (USR-WRT-7), or none of the three. A store of an implementation that has none gives `unsupported_operation` for the three (USR-PRF-4), and its documentation MUST say this. An implementation MUST NOT give the body of a backup in plain form to an application, to a file or to a log.

**USR-BAK-2.** The body of a backup is the state of one user store. It has no grant, no time and no key. The body is a list of lines in this order:

1. One head line.
2. One line for each revision, with the fields of USR-REC-1. The order is the ascending order of the UTF-8 bytes of the key, and then of the number.
3. One line for each request, with the fields of USR-REQ-5. The order is the ascending order of the UTF-8 bytes of the request key.
4. One line for each erase entry, with the fields of USR-ERS-7, in the order of `user_erases`.

The head line has these fields:

| Field | Value |
|---|---|
| `format` | `aavanam-user-backup-body/v1` |
| `store_id`, `generation`, `sequence` | The values of the store (USR-ID-1 to USR-ID-3) |
| `last_number` | The number of the last intent, or 0 (USR-ID-4) |
| `revisions`, `requests`, `erases` | The number of the lines of each group |

**USR-BAK-3.** Each line is one JSON object in the encoding of RFC 8785, in UTF-8, with one line feed (U+000A) after it. Nothing is before the first line, between the lines or after the last line feed. Bytes are a base64 text (USR-PRF-7). A field with the value null is in the line. The entries of a set are in the ascending order of the bytes of their own encoding. The other lists keep their order. Thus each implementation writes the same bytes for one state. An export reads one state of the store and does not change it.

**USR-BAK-4.** A body has 268435456 bytes (256 MiB) at most. For a larger body, an export and a restore give `backup_too_large`. A store with a larger body has no backup. An application that needs a backup keeps its store below this limit.

**USR-BAK-5.** A restore MUST check the body before it changes the store. If one of these statements is not true, the reason is `backup_invalid`:

1. The bytes have the form of USR-BAK-2 and USR-BAK-3, with the order and the counts. No two lines name the same revision, the same request or the same erase entry.
2. The number of the generation and the sequence are 9007199254740990 at most.
3. The numbers of the intents are the integers from 1 to `last_number`, each one time.
4. The fields of a request agree with its state (USR-REQ-1). A request that is not erased has a number if it has an intent, and null if it has none.
5. The first revision of a key has the number 1, and each next one has the number of the revision before it plus 1. A revision with a different number is erased, and an erase entry names it.
6. The request of each live revision is in the body, and it is not `open`.
7. Each source of a live revision and of a request is in the body and is not erased.
8. For each key with an erase entry, the body has the revision of the highest entry, and the key has no live revision up to this number. A lower entry can name a number that the key does not have, because a restore can add more than one entry of a key. The sequence of each entry and the number of its generation are not above the values of the head line.

**USR-BAK-6.** A restore has these inputs next to the key and the file (USR-BAK-14). Each one is required. The form of USR-PRF-7 applies, and an absent field gives `field_count`.

| Field | Value |
|---|---|
| `expected_store_id` | The ID of the store that the application wants to restore, a string with one or more characters |
| `erase_list` | A list of erase entries. Each one has the field `store_id` and the fields of USR-ERS-7 |
| `newest_generation` | The highest number of a generation that the application knows for the store, an integer of 0 or more |

An empty `erase_list` is the statement of the application that no erase occurred after the backup. The value 0 for `newest_generation` is its statement that it knows no number. The store cannot check these two statements. In the list, `revision`, `sequence` and the number of the generation are integers of 1 or more. The sequence, the number of the generation and `newest_generation` are 9007199254740990 at most, so that a higher number is possible.

**USR-BAK-7.** A restore makes these checks in this order, and the first fault gives the one reason. Nothing changes after a fault.

1. The form of the request (USR-PRF-7).
2. The store is new: its sequence is 0, no grant has the writer role, and it is not read only (USR-WRT-7). If not: `store_not_empty`.
3. The file starts with the format identity of USR-BAK-11. If not: `unknown_backup_format`.
4. The size of the file shows a body of 268435456 bytes at most. If not: `backup_too_large`.
5. The file has 86 bytes or more, and the two checks of USR-BAK-12 pass. If not: `backup_refused`. The result does not tell which check failed, and it has no byte of the body.
6. The body: `backup_invalid` (USR-BAK-5).
7. The `store_id` of the body is `expected_store_id`, and each entry of `erase_list` has the same `store_id`. If not: `store_mismatch`.

**USR-BAK-8.** The restore then does these steps in one transaction. The order of `erase_list` and a repeated entry change nothing in the result.

1. Write the content of the body, with its `store_id` and its `last_number`.
2. For each key of `erase_list`, find `e`, the highest revision of its entries in the list. If the body has an erase entry of this key with the revision `e` or a higher one, this key needs no more erase. The store made that erase before the backup.
3. For each other key of `erase_list`, select each live revision of the key up to `e`. Also select each request with the key in `affects`, except a request that wrote a revision of this key above `e`.
4. Do steps 3 to 5 of USR-ERS-2 from this selection, and then USR-ERS-3.
5. If the current revision of a key of step 3 is below `e`, the key gets the revision `e` with the state `erased`. Thus the next write gets the number `e` plus 1.
6. If step 4 selected the current revision of a key and step 5 made no revision of this key, the key gets a new revision with the state `erased`, as USR-ERS-4 says.
7. Add each entry of `erase_list` that the body does not have with the same `key`, `revision`, `sequence` and `generation`. An added entry comes after the entries of the body with the same sequence. Two added entries with the same sequence have the ascending order of the number of the generation, then of the UTF-8 bytes of its `id`, then of the UTF-8 bytes of the key, and then of the revision.
8. Make a new generation. Its `id` is new and random. Its number is 1 more than the highest number of the head line, of the entries of `erase_list` and of `newest_generation`.
9. Set `sequence` to 1 more than the highest sequence of the head line and of the entries of `erase_list`. Thus `user_erases` with an earlier `after` misses no later entry.

A later revision of an erased key stays, if step 4 does not select it through its sources. The store after a restore has no grant.

**USR-BAK-9.** An entry applies from each generation of the store. An earlier restore with an incomplete list can give a store in which a new value has the same revision as a missing entry, or a lower one. A later restore with the entry erases this new value. Thus a value can be lost. The other choice could bring an erased value back. An application prevents this loss with a complete list at each restore.

**USR-BAK-10.** The application keeps the erase entries outside the store. It reads them with `user_erases`, and it keeps the last sequence together with the entries. After a stop between an erase and the save, `user_erases` with this sequence as `after` gives the entry again. If the device is lost before the save, a restore of an older backup can give the erased value back, and no rule of the store can prevent it. An application can thus tell the user that a deletion is complete only after the save.

**USR-BAK-11.** A backup file has these parts, in this order and with nothing between them:

| Part | Bytes | Value |
|---|---|---|
| Format | 22 | The ASCII text `aavanam-user-backup/v1` |
| `file_id` | 16 | The ID of the file |
| `S` | 32 | The synthetic value of USR-BAK-12 |
| Ciphertext | The size of the body | The encrypted body of USR-BAK-2 |
| Tag | 16 | The tag of AES-GCM |

The first two parts are the header. A file is thus 86 bytes larger than its body. The header has no `store_id`, no generation and no sequence, so a person with no key cannot find from the header which files are of one user. This person can see the size of the file and the format.

**USR-BAK-12.** The cipher uses HMAC-SHA-256, HKDF-SHA-256 (RFC 5869) and AES-256-GCM with a tag of 128 bits. `u32(n)` is the integer n in 4 bytes, with the most significant byte first. `||` puts byte strings together. `K` is the key of the backup (USR-BAK-13). An export makes the file in these steps:

1. `mac_key` is HKDF-SHA-256 of `K` with an empty salt, the info `aavanam-user-backup/v1 mac` and 32 bytes of output.
2. `S` is HMAC-SHA-256 with the key `mac_key` over `u32(38) || header || u32(size of the body) || body`.
3. `file_key` is HKDF-SHA-256 of `K` with the salt `S`, the info `aavanam-user-backup/v1 file` and 32 bytes of output.
4. The ciphertext and the tag are AES-256-GCM of the body with the key `file_key`, a nonce of 12 zero bytes and the authenticated data `header || S`.

A restore calculates `file_key` from the `S` of the file, and it checks the tag. Then it calculates `S` from the header and the decrypted body, and it compares the two values in constant time. The restore MUST NOT use a byte of the body before the two checks pass.

Two different states, or two different values of `file_id`, give different values of `S` and thus different file keys, except for a collision of HMAC-SHA-256. Thus the file stays safe if one `file_id` is used for two states. Two exports of one state with one key and one `file_id` give the same bytes, and a person with no key can see that these two files are equal. The construction has standard parts, but it is not a standard mode of a cipher.

**USR-BAK-13.** The key of a backup has 32 bytes. The application MUST make it with a secure random source, or derive it from a strong secret with a function for the derivation of keys. It MUST NOT be the key of a sealed store (USR-SEA-3). The store cannot check these rules. The store MUST NOT write the key to a file, a log or an error, and no result has it. A person who has the key can read each backup that was made with it, also a backup from before an erase. This person can also make a file that passes each check.

**USR-BAK-14.** The request of `user_export` has the required field `key`, and it can have the field `file_id`. `key` is 32 bytes and `file_id` is 16 bytes, in the form of USR-PRF-7. A different size gives `field_type`. If `file_id` is absent, the store makes a random one. The operation needs no writer role. It reads one state of the store and changes nothing. The result has one item with the fields `file_id` and `file`. `file` has the bytes of the backup file. The envelope gives the `store_id`, the generation and the sequence of the state in the file (USR-PRF-5). Thus an application can keep these values next to the file, for example to find its newest backup.

The request of `user_restore` has the required fields `key`, `file`, `expected_store_id`, `erase_list` and `newest_generation`. `key` is 32 bytes, and `file` is bytes of each size. The other fields are in USR-BAK-6. The operation needs no writer role. The result has one item for each request with the state `open`, in the ascending order of `number`, with the fields `request` and `number`. Thus the application can close each of these intents. The result has the envelope field `cleanup` in the form of USR-SEA-7. A restore into a sealed store seals each content with the new data key of that store.

**USR-BAK-15.** A backup file does not show that it is the newest one. An application that must find this keeps its own record of the generation and the sequence of each export, next to the `file_id` (USR-BAK-14). The result of a restore has a new generation and a new sequence (USR-BAK-8), so it does not show the age of the file. A restore of an older file is not a fault, and the erase list stays necessary (USR-BAK-10). An erase does not change an earlier backup file. An application deletes the files that it does not need, and it keeps the key in a safe place: with no key, no person can restore a file.

### The sealed form

The [design note](../design/user-store-encryption.md) gives the exact bytes, the threats and the reasons.

**USR-SEA-1.** A user store is plain or sealed. The application selects the form when it creates the store, and the form does not change. A sealed store MUST NOT write content in plain form to a file, a log or an error.

**USR-SEA-2.** The content is the type and the value of a revision, the type and the input of an intent, and the type and the decision of a receipt. Keys, request keys, links, states, numbers, counters, the sizes of the content and the times of the files are not sealed. An application MUST NOT put content about a person in a key or in a request key (USR-ERS-9).

**USR-SEA-3.** The application supplies a key of 32 bytes for each open of a sealed store. The application MUST make this key with a secure random source, or derive it from a strong secret with a function for the derivation of keys. The application MUST use a different key for each user store, also for the store of a restore and at a change of the key. If two stores have one key, a person who can write to the files can put the file of one store in the place of the other, and the open gives the content of the wrong store with no error. The store cannot check these rules. The store MUST make a new random data key of 32 bytes at the create and at each restore. It MUST keep the data key only in wrapped form, protected by the key of the application. It MUST NOT write the key of the application, or a value from which a person can find one of the two keys without the key of the application. A change of the key of the application does not change the data key. Thus a person who has the earlier key and an earlier wrapped form can also open content that the store seals after the change. If a different person can have the earlier key, the application MUST restore the content into a new store. A change of the key alone is not sufficient.

**USR-SEA-4.** Each seal uses AES-256-GCM with the data key and a new random nonce of 96 bits. One data key MUST NOT make more than 4294967296 seals. If a `user_intent` or a `user_commit` needs more seals than the data key can still make, the reason is `seal_limit`, and nothing changes. This check is the last check of the operation. Operations that make no seal continue to work. The authenticated data binds the format, `store_id`, the identity of the row, the part of the row and the links of the part.

**USR-SEA-5.** An open of a sealed store with no key or with a wrong key, and an open of a plain store with a key, MUST give the typed error `KeyRefused`. The store does not change. An implementation that has only the plain form MUST give the same error for a create with a key. It MUST NOT make a plain store in its place.

**USR-SEA-6.** If the check of a sealed content fails, the operation gives `storage_error` and no byte of the content.

**USR-SEA-7.** This clause applies to each store, other than a store with the exception of USR-SEA-10. After an erase, the store MUST remove the erased bytes, sealed or plain, from its database file and its log files before it reports the erase as complete. The results of `user_commit`, `user_restore` and `user_info` have the envelope field `cleanup`. Its value is `pending` if bytes of a committed erase or of a changed key can still be in these files, and `complete` in all other cases. These results have this field also if they are not `ok`. If the store cannot read it, for example with `storage_error`, it is null. The result of a `user_commit` has the value after the store tried the cleanup. A cleanup that is not complete does not change the status of the commit. While the value is `pending`, the store MUST try the cleanup again at each open for writes and in each later `user_commit` with status `ok`, also in an identical retry. A cleanup changes no record and does not increase `sequence`. An implementation with SQLite MUST set `secure_delete` to on in each connection that writes, and it MUST NOT use the journal mode `PERSIST`. If the application changes its key, the store MUST remove the earlier wrapped form of the data key from these files in the same way.

**USR-SEA-8.** The sealed form does not show that a store is the newest copy. It does not find a deleted row, a changed state or a changed counter. If two copies of one store continue separately, a content of one copy can pass the check in the other copy, for the same row with the same links. A person who can write to the files can change or remove a link. An erase then does not select the content behind this link, and its result is still `ok`. This person can also remove the record of a cleanup that is not complete. The store cannot find that an application uses one key for two stores (USR-SEA-3). An implementation MUST state these limits in its documentation.

**USR-SEA-9.** The store MUST NOT ask for a check of the user, and it MUST NOT receive or store biometric data. After a close, each operation on that open fails until a new open gets the key.

**USR-SEA-10.** A store can keep its records in a database server that has control of the database files and the log files. If the store cannot find when these files lose the erased bytes, it MAY leave the cleanup to the operator of the server. These rules then replace the removal of the bytes and the repeated cleanup of USR-SEA-7:

- The value of `cleanup` is `pending` from the commit of the first erase entry (USR-ERS-7) or of the first change of a key, and it stays `pending`. Before that, it is `complete`.
- The store MUST NOT give `complete` because of a cleanup that the operator did.
- The documentation of the implementation MUST name the exception, the cleanup that the operator must do, and each copy that this cleanup does not reach.

The other rules of USR-SEA-7 apply: the place of the field, the value null, and the status of the commit. The rules of USR-ERS-3 and USR-ERS-6 also apply, so no result of the store has an erased content. A store that opens its database file itself MUST NOT use this exception. A conformance vector that expects `complete` after an erase does not apply to a store with this exception.

## Limits

These limits are a part of the contract. An application that needs more adds it outside the store.

- A store shows only what its own records show. An older copy of the stored files passes each check of the store. An application that must find such a copy keeps the last generation and sequence in a different place and compares them.
- One receipt for each request key applies in one generation.
- An erase finds only the links that the application declared (USR-REC-6, USR-ERS-2).
- Two processes that use the same grant both have the role. An application gives a grant to one holder only.
- The store does not check that the application commits the intents in the order of `number`. An application that needs this order writes one record with the last number in each commit, and its expected revision then stops a second or an early commit.
- Each revision and each receipt stays in the store until an erase. This version has no operation that removes old revisions.
- The order of `user_list` is the order of the text of the keys. An application that needs the order of a number writes the number in the key with a constant number of digits.

## Example

A library desk keeps the home branch of one reader. The bytes are shown as text here.

1. `user_acquire` with `life` 60 gives the grant `g`.
2. `user_intent` with the request key `req-1`, the input `north` and `affects` `["home-branch"]` gives the number 1. The sequence is 1.
3. `user_commit` of `req-1` writes `home-branch` with `expected` 0, the value `north` and the source `{"request": "req-1"}`. The sequence is 2.
4. `user_commit` of `req-2` with `intent` `none` writes `summary` with the value `collect at north` and the source `{"key": "home-branch", "revision": 1}`. The sequence is 3.
5. The reader asks the desk to forget the branch. `user_commit` of `req-3` has `erases` with `home-branch` and `expected` 1. The sequence is 4.

After step 5, `home-branch` has revision 1 and revision 2, both with the state `erased`. `summary` revision 1 lost its value, because its source is a selected revision, and `summary` revision 2 is new and has no value. `req-1` and `req-2` have the state `erased`, because they wrote these revisions. The receipt of `req-3` stays. A second call of step 5 gives the same receipt.
