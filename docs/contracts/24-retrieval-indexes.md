# Retrieval indexes

State: normative. Prefix: `IDX`. Profile: `aavanam/semantic-index/v1`.

## Scope

This document defines the retrieval index profile `aavanam/semantic-index/v1`. Document 16 reserved this profile and its operation `semantic_search`. A store declares the profile separately from the base profile (IDX-PRF-1).

A retrieval index is a projection of one snapshot. It records its snapshot, its method and the parameters of the method. A search through an index gives locations: each result names its item, the revision of the item and the snapshot. The index is never a source of truth. A rebuild from the same inputs gives the same results.

The profile has two methods. Each method is deterministic, uses integers only and needs no model in the store. The method `aavanam/hashed-terms/v1` compares the terms of a query with the texts of the snapshot. The method `aavanam/supplied-vectors/v1` compares a vector of the request with vectors that the application supplies. The application runs the model that makes the vectors. The model is outside the profile. This document makes no statement about the retrieval quality of a method or of a model.

## Topics

| Topic | Subject |
|---|---|
| `PRF` | The profile and its tables |
| `DEF` | The index object |
| `MTH` | Methods and the method `aavanam/hashed-terms/v1` |
| `VEC` | The method `aavanam/supplied-vectors/v1` |
| `SRC` | The search through an index |
| `STL` | A stale index |
| `LCK` | The indexes of a lock |
| `LAY` | The indexes of a layered context |
| `LOC` | Results are locations, not values |

## Clauses

### The profile and its tables

**IDX-PRF-1.** This document specifies the profile `aavanam/semantic-index/v1`. A store declares it separately from the base profile. The clauses of this document apply only to a store that declares the profile. A sentence of a different document that names a clause of this document applies only to such a store. A store that does not declare it stays a store of the base profile. For such a store, `semantic_search` gives `reserved_profile` (RSV-RSP-1). A descriptor of kind `retrieval-index` gives `unknown_kind` (KND-REG-3). The name `retrieval-index` in the field `kinds` of a request also gives `unknown_kind` (DSC-LST-1, LIF-CHG-1). A lock descriptor with the field `indexes` gives `unknown_field` (KND-SCH-2).

**IDX-PRF-2.** The profile registers the kind `retrieval-index`, and it adds the field `indexes` to the kinds `execution-lock` and `build-lock` (KND-REG-2). The two tables of this clause give the kind and the fields, in the form of the tables of document 02. The kind `retrieval-index` is in no target group. For a store that declares the profile, `retrieval-index` is a kind in the kind table for the field `kinds` of `list_items` and of `snapshot_changes` (DSC-LST-1, LIF-CHG-1). A descriptor of kind `retrieval-index` has the common fields of document 02, and its `descriptor_profile` is `aavanam/base/v1`.

The kind table of the profile:

| Kind | Purpose | Document |
|---|---|---|
| `retrieval-index` | A projection of one snapshot for a search: its snapshot, its method and the parameters of the method | 24 |

The field table of the profile:

| Kind | Field | Value type | Count | Targets |
|---|---|---|---|---|
| `retrieval-index` | `snapshot` | `ref` | `1` | `snapshot` |
| `retrieval-index` | `method` | `string` | `1` | - |
| `retrieval-index` | `parameters` | `json` | `1` | - |
| `retrieval-index` | `vectors` | `payload` | `0..1` | - |
| `execution-lock` | `indexes` | `ref` | `0..n` | `retrieval-index` |
| `build-lock` | `indexes` | `ref` | `0..n` | `retrieval-index` |

**IDX-PRF-3.** The profile has the reason codes of the reason table of this clause, in the form of the reason table of document 03. STS-RSN-3 and STS-RSN-4 apply to them.

The reason table of the profile:

| Code | Status | Meaning |
|---|---|---|
| `index_stale` | `incompatible` | The snapshot of a retrieval index is not the snapshot of its collection in the read context (IDX-STL-1) |
| `index_query_mismatch` | `incompatible` | The query of a search does not agree with the method or the parameters of the retrieval index (IDX-SRC-9) |

**IDX-PRF-4.** For a store that declares the profile, `semantic_search` has the row of the operation table of this clause. The table has the form of the operation table of document 03. This row replaces the row of document 03, and RSV-LST-1 and RSV-RSP-1 do not apply to the operation (RSV-LST-4). The capability table of this clause adds one row to the capability table of CTX-PRJ-1. Thus a read context of such a store with no `capabilities` in its request has this capability also (CTX-PRJ-2).

The operation table of the profile:

| Operation | Document | Statuses |
|---|---|---|
| `semantic_search` | 24 | `ok`, `partial`, `not_found`, `unresolved`, `ambiguous`, `incompatible`, `unsupported`, `failed` |

The capability table of the profile:

| Capability | Operations |
|---|---|
| `aavanam/semantic-index/v1` | `semantic_search` |

**IDX-PRF-5.** The profile has a minor version, as the base profile has (SPEC.md, "Profiles and versions"). The profile is at minor version 1. Minor version 0 is the first version. Minor version 1 adds these elements:

- the method `aavanam/supplied-vectors/v1` (IDX-VEC-1) and the field `vectors` of a `retrieval-index` (IDX-VEC-2);
- the request fields `vector` and `model` of `semantic_search` (IDX-SRC-8) and the reason `index_query_mismatch`;
- the request field `indexes` of `open_context` (IDX-LAY-1).

A store of minor version 0 gives `unknown_field` for a descriptor with `vectors` and for a request with one of these request fields.

### The index object

**IDX-DEF-1.** A retrieval index is an object of kind `retrieval-index`. Its field `snapshot` is the snapshot that it is derived from. Its field `method` is the name of its method. Its field `parameters` is the parameters of the method, a JSON value. The application writes it with `put`. The store checks it in the steps of STS-MAL-3, as each other descriptor.

**IDX-DEF-2.** (withdrawn) IDX-DEF-5 replaces this clause. This clause said that the store keeps no index content as an object. The field `vectors` (IDX-VEC-2) is index content.

**IDX-DEF-3.** An index refers to its snapshot, and the snapshot does not refer to the index (KND-REF-6). Thus the index is not in the closure of its snapshot. A root of `open_context` can have kind `retrieval-index` (CTX-OPN-1). The read context then contains the closure of the index: the index, its snapshot and the closure of the snapshot. An index root is not a snapshot root. It does not take part in CTX-CMP-1 or in the skew check (CTX-SKW-2). An index that is a member can be a root of an `export` (BUN-EXP-1).

**IDX-DEF-4.** (withdrawn) IDX-LAY-1 to IDX-LAY-5 replace this clause. This clause said that an index is not a member of a layered context.

**IDX-DEF-5.** An index descriptor, with the bytes of its `vectors` if it has the field, is the full record of the index. Two index descriptors with the same canonical form are one object (IDN-CAN-3). Two indexes with the same snapshot, method and parameters, but with different `vectors`, are two objects. The bytes of `vectors` are content that the application supplies. The store does not make them. They are in the byte closure of the index (KND-DEP-3). An implementation MAY keep derived data for an index, for example a table of terms. Derived data is not an object. It has no revision, and it is not in a bundle. An implementation MUST be able to make it again from the index and its snapshot. A result MUST NOT depend on the presence of derived data.

### Methods and the method `aavanam/hashed-terms/v1`

**IDX-MTH-1.** (withdrawn) IDX-MTH-6 replaces this clause. This clause said that the profile defines one method. IDX-MTH-6 keeps its rule for `aavanam/hashed-terms/v1`.

**IDX-MTH-2.** The store compares each other method name only as a string, and it keeps its `parameters` as an opaque value. An application can thus record an index of an external method, for example a method with an embedding model. The store does not load or run an external method. `semantic_search` with such an index gives status `unsupported` with reason `unsupported_profile`. The `capabilities` of the reason name the method. The `refs` of the reason name the index. This profile defines no search for an external method.

**IDX-MTH-3.** The items of an index are the references in the field `units` of its snapshot. The texts of an item are the payloads of each `artifact` in the closure of the item that has a text media type (CRD-TXT-2). The store reads these payloads as bytes. It does not decode or parse them (CRD-TXT-7).

**IDX-MTH-4.** Under `aavanam/hashed-terms/v1`, a term is the folded form of a word (CRD-TXT-3). The bucket of a term is a number. The store takes the SHA-256 digest of the bytes of the term. The first four bytes of the digest are an unsigned integer, with the most significant byte first. The bucket is this integer modulo `dimensions`. The bucket set of an item is the set of the buckets of the terms of its texts. The bucket set of a query is the set of the buckets of the terms of the UTF-8 bytes of the query.

**IDX-MTH-5.** The score of an item for a query is a count of buckets. A bucket counts if it is in the bucket set of the item and in the bucket set of the query. A score is an integer. An item with the score 0 does not match. The method uses no floating point value, no time and no random value.

**IDX-MTH-6.** The profile defines two methods, `aavanam/hashed-terms/v1` and `aavanam/supplied-vectors/v1`. Each store that declares the profile MUST support the two methods. IDX-MTH-2 applies to each other method name. The items of an index (IDX-MTH-3) are the same for the two methods. The texts of an item, IDX-MTH-4 and IDX-MTH-5 apply only to `aavanam/hashed-terms/v1`. The `parameters` of an index with the method `aavanam/hashed-terms/v1` MUST be an object with the field `dimensions` and no other field. `dimensions` is an integer from 1 to 65536. If not, the store MUST reject the descriptor with status `failed` and reason `field_type` (STS-MAL-3 step 3).

### The method `aavanam/supplied-vectors/v1`

**IDX-VEC-1.** The `parameters` of an index with the method `aavanam/supplied-vectors/v1` MUST be an object with exactly these fields:

| Field | Value |
|---|---|
| `model` | An object with exactly the fields `name` and `digest`. Each is a model text |
| `dimensions` | An integer from 1 to 4096 |
| `element` | The string `int8` |
| `similarity` | The string `dot` |

If not, the store MUST reject the descriptor with status `failed` and reason `field_type` (STS-MAL-3 step 3). The two strings of `model` are opaque. `digest` is a text that identifies the exact model. It is the digest of the model, or the version of the model if the model has no digest, for example a hosted model. The store requires no digest form. It does not load a model, and it does not check that the text identifies a model.

A model text is a string of 1 to 256 Unicode scalar values. The unit of the length is the scalar value, not the byte and not the UTF-16 code unit. Each scalar value is permitted, and a surrogate code point is not a scalar value. Two model texts are equal only if they have the same sequence of scalar values. The store MUST NOT apply a Unicode normal form, change the case or remove white space before it compares them.

A descriptor also agrees with I-JSON, and a request does not need to. Thus these characters have different results in the two places:

| Character | `name` or `digest` in a descriptor | `model` in a request (IDX-SRC-8) |
|---|---|---|
| A lone surrogate, for example from the JSON text `"\ud800"` | `non_ijson_value` (STS-MAL-3 step 1) | `field_type` |
| A noncharacter, for example U+FDD0 | `non_ijson_value` (STS-MAL-3 step 1) | Permitted |

A store MUST NOT replace a lone surrogate with a different character, for example U+FFFD, before these checks.

**IDX-VEC-2.** The field `vectors` of a `retrieval-index` is a payload. A descriptor whose `method` is `aavanam/supplied-vectors/v1` MUST have the field. Each other `retrieval-index` descriptor MUST NOT have it. If not, the store MUST reject the descriptor with status `failed` and reason `field_count`. The `media_type` of `vectors` MUST be `application/octet-stream`, and its `size` MUST be 67108864 or less. If not, the store MUST reject the descriptor with status `failed` and reason `field_type`. The two checks are in step 3 of STS-MAL-3, so the store makes them before it reads the bytes.

**IDX-VEC-3.** The bytes of `vectors` are a sequence of records, with no header, no separator and no padding. The sequence has one record for each item of the index (IDX-MTH-3), in ascending string order of the reference of the item. A record has these two parts:

1. The key: the 32 bytes of the SHA-256 digest in the reference of the item.
2. The vector: `dimensions` elements. Each element is one byte, a signed integer from -128 to 127 in two's complement form.

**IDX-VEC-4.** A `put` or an `import` with an index of this method MUST check the bytes of `vectors` against IDX-VEC-3, in step 6 of STS-MAL-3. The number of bytes MUST be the number of items multiplied by the sum of 32 and `dimensions`. The keys of the records MUST be the references of the items, in the order of IDX-VEC-3. If not, the store MUST reject the descriptor with status `failed` and reason `payload_form`. Thus a missing record, an extra record and a second record for one item each give `payload_form`. A record for a different object and a record in a wrong position also give `payload_form`. Each sequence of `dimensions` bytes is a valid vector.

**IDX-VEC-5.** An `import` can withhold the bytes of `vectors` (BUN-IMP-9). If the store does not have them, it MUST defer the check of IDX-VEC-4 to the search (IDX-SRC-9 step 7). The check is not a deferred check of BUN-IMP-10, and the store keeps no record for it. Thus BUN-IMP-10 and BUN-IMP-12 apply to the digest and to the size of `vectors`, and not to their form. If the store has the bytes at the time of the import, the store MUST make the check of IDX-VEC-4 (BUN-IMP-11). A snapshot does not refer to its index. Thus a redistribution statement in the closure of the snapshot is not a statement about the index. An `export` with `permit` uses the value `undeclared` for `vectors`, unless a different root of the export has a statement (BUN-RED-4).

**IDX-VEC-6.** The score of an item is the dot product of the `vector` of the request and the vector of the item: the sum of the products of the elements at the same position. A score is an integer from -67108864 to 67108864. Each item matches, also an item with the score 0 or with a negative score. The method uses no floating point value, no time and no random value. The store does not normalize or change a vector. An application that needs the order of a cosine similarity normalizes each vector before it makes the integers.

### The search through an index

**IDX-SRC-1.** (withdrawn) IDX-SRC-8 replaces this clause. IDX-SRC-8 adds the request fields `vector` and `model`. It keeps the rules of this clause for a request with `query`.

**IDX-SRC-2.** (withdrawn) IDX-SRC-9 replaces this clause. IDX-SRC-9 keeps the steps of this clause, and it adds step 5 to step 7.

**IDX-SRC-3.** (withdrawn) IDX-SRC-10 replaces this clause. IDX-SRC-10 adds the candidates of `aavanam/supplied-vectors/v1` and of a layered context.

**IDX-SRC-4.** If the bytes of a text of an item are not in the store, the item has no score. It gives one item with status `not_found` and reason `payload_missing`. The `refs` of the reason name the item. The store does not skip it, and it does not give it a score from its other texts.

**IDX-SRC-5.** If the request has `filter`, the store checks each candidate against the filter (DSC-FLT-9), with the overlays of the read context. A candidate that matches gives the item of IDX-SRC-10. A candidate that does not match gives no item. A candidate with a failed check gives one item with the status and the reasons of DSC-FLT-9, and no other field (DSC-FLT-5). The filter does not change a score.

**IDX-SRC-6.** The candidates are in this order: first the score, highest first. In one score, first the candidates with a logical ID, in ascending string order of the logical ID. Then the reference, in ascending string order. The item of a candidate has the position of the candidate, also if the item is not `ok` (IDX-SRC-5). The items of IDX-SRC-4 come after these items, in ascending string order of the reference of the item. The items start at the position `offset` in this list. If the request has `limit`, the result has `limit` items or fewer. If more items occur after `offset` than `limit`, a declared bound stopped the operation. STS-ENV-3 gives the envelope status.

**IDX-SRC-7.** (withdrawn) IDX-SRC-11 replaces this clause. IDX-SRC-11 adds the bytes of `vectors` and the members of the read context to the inputs.

**IDX-SRC-8.** The request of `semantic_search` has the fields `context` (CTX-OPN-3) and `index`, a reference. It also has a query in one of two forms: the field `query` alone, or the fields `vector` and `model` together.

| Field | Value |
|---|---|
| `query` | A string of 1 to 1024 Unicode scalar values |
| `vector` | A list of 1 to 4096 integers. Each is from -128 to 127 |
| `model` | The text that identifies the model that made `vector`, the same text as the `digest` of the index. A model text (IDX-VEC-1) |

The request can also have these fields:

| Field | Value |
|---|---|
| `offset` | An integer of 0 or more. The default is 0 |
| `limit` | An integer of 1 or more. If it is absent, the request has no bound |
| `filter` | A filter (DSC-FLT-8) |

The store checks the request in this order, and stops at the first check that fails. In each case, the result has no items (STS-ENV-3 rule 1).

1. If the request has a field that is not in this clause, the result has status `failed` and reason `unknown_field`.
2. If the request does not have `context` or `index`, or if it does not have exactly one of the two forms of the query, the result has status `failed` and reason `field_count`. Thus a request with `query` and `model`, or with `vector` and no `model`, gives this reason.
3. If a value does not agree with its type, the result has status `failed` and reason `field_type`. A `query` with no word, or with more than 32 words, does not agree with its type (CRD-TXT-8 step 3).
4. If the read context expired, the result has status `failed` and reason `context_expired`.
5. If the context does not have the capability `aavanam/semantic-index/v1`, CTX-PRJ-4 gives `capability_unavailable`.

**IDX-SRC-9.** If the request passes the checks of IDX-SRC-8, the store checks the index in these steps, in this order. It stops at the first check that fails. The result has the status and the reason of that check, and it has no items. The `refs` of the reason name the index. For step 3, they name the index and then the root (IDX-STL-1).

1. Reference: QRY-GET-2 gives `unknown_ref` or `not_in_context`. Thus the index MUST be a member of the read context.
2. Kind: if the object is not a `retrieval-index`, the result has status `unsupported` and reason `unsupported_target_kind`.
3. Stale index: IDX-STL-1 gives `index_stale`.
4. Method: IDX-MTH-2 gives `unsupported_profile`.
5. Query: the query MUST agree with the index. If not, the result has status `incompatible` and reason `index_query_mismatch`. An index with the method `aavanam/hashed-terms/v1` needs `query`. An index with the method `aavanam/supplied-vectors/v1` needs `vector` and `model`. The number of elements of `vector` MUST be the `dimensions` of the index. The `model` of the request MUST be equal to the `digest` in the `model` parameter of the index, as a model text (IDX-VEC-1). This applies also if the text is a version.
6. Vector bytes: if the method is `aavanam/supplied-vectors/v1` and the bytes of `vectors` are not in the store, the result has status `not_found` and reason `payload_missing` (BUN-IMP-12).
7. Vector form: if the bytes of `vectors` do not agree with IDX-VEC-3, the result has status `failed` and reason `payload_form`. This occurs only if an import deferred the check (IDX-VEC-5).

The check of `model` in step 5 compares two strings. It finds a query vector that the application made with a different model of the same dimensions. It does not prove that the application used the model that it names.

**IDX-SRC-10.** If no check of IDX-SRC-9 fails, the candidates are the items of the index that are members of the read context and that match the query (IDX-MTH-5, IDX-VEC-6). An item that is not a member gives no item in the result. This applies to a replaced unit of a layered context (IDX-LAY-4). A text of an item (IDX-MTH-3) gives terms only if its `artifact` is a member of the read context. Each candidate gives one item with status `ok` and these fields:

| Field | Value |
|---|---|
| `ref` | The revision of the item |
| `kind` | The kind of the item, `knowledge-unit` |
| `logical_id` | The `logical_id` of the item, or null |
| `snapshot` | The snapshot of the index |
| `index` | The index of the request |
| `score` | The score of the item (IDX-MTH-5, IDX-VEC-6) |

**IDX-SRC-11.** The items of a search depend only on these inputs: the index descriptor, the closure of its snapshot, the payload bytes, the members and the overlays of the read context, and the request. They do not depend on the time of the call, on the order of earlier calls or on derived data (IDX-DEF-5). Thus a rebuild of the index from the same snapshot, and from the same `vectors` if it has the field, gives the same items. A device store has an `ok` import of a bundle with an index as a root. A read context on the device store with that root gives the same items as the writer store, if the bundle withholds no bytes (BUN-CLS-3). `semantic_search` does not change the store.

### A stale index

**IDX-STL-1.** An index is stale in a read context if both of these are true:

1. The read context has a snapshot root whose `collection` is the `collection` of the snapshot of the index.
2. That root is not the snapshot of the index.

An operation that uses a stale index gives status `incompatible` with reason `index_stale`. The `refs` of the reason name the index and that root. The store MUST NOT give a result of a stale index, and it MUST NOT use a different index in its place.

**IDX-STL-2.** The store does not make an index for a new snapshot. After a `publish`, the application writes an index descriptor for the new head snapshot. An index of an earlier snapshot stays an object. It is not stale in a read context that has no different snapshot of its collection as a root.

### The indexes of a lock

**IDX-LCK-1.** The request of `execution_inputs` or `build_inputs` can have the field `indexes`, a set of references (KND-SCH-5). A value that is not a list of references gives `field_type`. A reference that occurs again gives `field_count`. An empty list gives a lock with no `indexes` (KND-SCH-3).

**IDX-LCK-2.** The store checks each reference of `indexes` with the other references of the request, in these steps (LCK-EXE-1, LCK-EXE-2, LCK-BLD-1, LCK-BLD-2). If an index is not in the store or not in the read context, the result has status `not_found`, with reason `unknown_ref` or `not_in_context`. If the object is not a `retrieval-index`, the result has status `unsupported` and reason `unsupported_target_kind`. If no outcome of these steps and of LCK-CAP-2 applies, and an index is stale, the result has status `incompatible` and reason `index_stale` (IDX-STL-1). The store checks this before LCK-EXE-3. The result has one reason for each affected index. The store does not check the method of an index for a lock.

**IDX-LCK-3.** If the result is `ok`, the lock has the references in its field `indexes` (LCK-EXE-4, LCK-BLD-3). `indexes` records the indexes that the consumer declares it used. The store does not check that the consumer made a search. The items of the result stay the closure of LCK-EXE-4 or LCK-BLD-3, and the covered set of the lock does not have the indexes (PUB-ACT-2). A device store writes the same lock to its local output store (BUN-IMP-7).

### The indexes of a layered context

**IDX-LAY-1.** This topic applies to a store that declares this profile and the layer profile (LYR-PRF-1). The request of `open_context` can have the field `indexes`, a set of references (KND-SCH-5). Each reference names an index of the base snapshot. The field needs the field `layer` (LYR-OPN-1), because an index is a root in a read context with no layer (IDX-DEF-3). The store checks the form of the field in the steps of CTX-OPN-5:

1. A store that does not declare the two profiles gives `unknown_field` in step 1.
2. A value that is not a list gives `field_type` in step 2. Each value of the list that is not a reference gives `field_type` in step 2.
3. If the request does not have `layer`, the field gives `field_count` in step 3. Each reference that occurs again gives `field_count` in step 3.

An empty list with `layer` adds no item and no member.

**IDX-LAY-2.** The result of `open_context` has one more item for each reference of `indexes`, after the item of the layer (LYR-OPN-2), in the order of `indexes`. The store checks the index in these steps, in this order. It stops at the first check that fails, and the item has the reason of that check only. The `refs` of the reason name the index. For step 3, they name the index and then the base snapshot.

1. Reference: if the index is not in the store, the item has status `not_found` and reason `unknown_ref`.
2. Kind: if the object is not a `retrieval-index`, the item has status `unsupported` and reason `unsupported_target_kind`.
3. Snapshot: this step applies only if the first item of the result is `ok`. If the `snapshot` of the index is not the `ref` of the first item, the item has status `incompatible` and reason `index_stale`.

If no check fails, the item has status `ok` and the field `ref`, the index. STS-ENV-3 gives the envelope status.

**IDX-LAY-3.** If each item is `ok`, each index of `indexes` is a member of the layered context, with the members of LYR-PRE-2. The closure of the index adds no other member. Thus a replaced member stays outside the context. An index that the request does not name is not a member, also if its snapshot is the base snapshot. `semantic_search` with such an index gives `unknown_ref` (LYR-ISO-2).

**IDX-LAY-4.** An index has only the items of its snapshot. In a layered context, `semantic_search` thus gives these outcomes, for each method:

| Unit | Outcome |
|---|---|
| A unit of the base snapshot that is a member of the context | The unit is a candidate (IDX-SRC-10). A `filter` uses the overlays of the context, also an overlay of the layer (LYR-PRE-4) |
| A unit of the base snapshot that the layer replaces | No item. The unit is not a member (LYR-PRE-2) |
| A unit that only the layer has, an added unit or a unit that replaces a unit of the base | No item. The unit is not an item of the index |

A unit with no item does not change the status of the result. This version has no index for the units of a layer. An application that needs a search through such units publishes them in a different collection, with an index of their own snapshot. A read context with no layer can have the two snapshots and the two indexes as roots (IDX-DEF-3, CTX-CMP-1).

**IDX-LAY-5.** In a layered context, a lock can have the index in `indexes` (IDX-LCK-1), and it has the base snapshot and the layer in `view` (LYR-LCK-1). An index of the context can be a root of an `export` (IDX-DEF-3). If the context is the base context of a delta export, each index of its `indexes` is a base root (BUN-DLT-1). Thus the delta bundle does not have the `vectors` of that index again. A device store has an `ok` import of a bundle whose roots are the base snapshot, the layer and the index. A layered context on the device store with the same base snapshot, layer and `indexes` has the same members as the layered context on the writer store (LYR-EXP-3). `semantic_search` then gives the same items, if the bundle withholds no bytes.

### Results are locations, not values

**IDX-LOC-1.** A search item is a location, not a value. It has no payload bytes and no data value. A consumer MUST read a value with `get`, `read` or `query_data`. A consumer MUST NOT use a search item as a value, or in place of an exact lookup that is not `ok` (STS-SET-2). An empty item list does not state that no item of the snapshot applies to the query (STS-ENV-2). The rules of this clause apply to the consumer. A store vector does not test them.

**IDX-LOC-2.** (withdrawn) IDX-LOC-3 replaces this clause. IDX-LOC-3 adds the comparison of scores between two indexes of `aavanam/supplied-vectors/v1` with equal parameters.

**IDX-LOC-3.** A score is a number of the method, not a measure of relevance. The profile makes no statement about the retrieval quality of a method, of an external method or of a model. A consumer MUST NOT use a score from one index as a value for a different index, a different method or different parameters. One exception applies. Two indexes with the method `aavanam/supplied-vectors/v1` and equal `parameters` give comparable scores for the same `vector`. Thus a consumer can merge the items of the two searches in the order of IDX-SRC-6. The rules of this clause apply to the consumer. A store vector does not test them.
