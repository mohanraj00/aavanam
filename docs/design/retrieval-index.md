# Design note: a retrieval index derived from a snapshot

Issues: #45 and #287. The normative text is [document 24](../contracts/24-retrieval-indexes.md). This note gives the decisions and their reasons. It is not normative.

## The model

| Subject | Decision | Reason |
|---|---|---|
| Profile | The index is the profile `aavanam/semantic-index/v1`, which document 16 reserved. It has its own kind, field, reason, operation and capability tables in document 24 | The base tables and the base minor version do not change. A store that does not declare the profile keeps the response `reserved_profile` |
| Index object | A new kind `retrieval-index`, written with `put`. It has `snapshot`, `method` and `parameters`, and `vectors` for one method | The descriptor is the full record of the index. It is immutable and citable, and it moves in a bundle |
| Projection | The store makes no index content. The vectors of `aavanam/supplied-vectors/v1` are content that the application supplies. Derived data, for example a table of terms, is not an object, and a result does not depend on it | The index is never a source of truth. A rebuild from the same inputs gives the same items |
| Methods | The profile has two methods, `aavanam/hashed-terms/v1` and `aavanam/supplied-vectors/v1` | Each method is deterministic and needs no model in the store, so CI can run it. It uses integers only |
| External method | An index can name a different method, with opaque parameters. A search through it gives `unsupported_profile` | A model is outside the profile. The store records the name and the parameters, and it does not run the method |
| Read context | The index MUST be a member of the read context. An index can be a root of `open_context` | One context gives each consumer the same exact inputs. The index is an input of the answer |
| Result | Each item has `ref`, `kind`, `logical_id`, `snapshot`, `index` and `score` | A result is a location that a consumer can cite. The consumer reads the value with an exact operation |
| Stale index | An index is stale in a context that has a different snapshot of its collection as a root. The outcome is `index_stale` | The store does not give a result of a different snapshot, and it does not select a different index |
| Lock | The lock kinds get the optional field `indexes` | A lock records the index that a run used. A lock with no index keeps its revision |
| Filter | `semantic_search` permits the `filter` of document 18 | The filter reads only declared metadata. A candidate with unknown metadata gives an item that is not `ok` |

## The method `aavanam/hashed-terms/v1`

- A term is the folded form of a word, as in the text search of document 20.
- The bucket of a term is the first four bytes of its SHA-256 digest, as an integer, modulo `dimensions`.
- The items are the units of the snapshot. The texts of an item are the text artifacts in its closure.
- The score of an item is the number of buckets that the item and the query share.
- The order is the score, then the logical ID, then the reference.

The method is a method of shared terms. It does not use the meaning of a word. The profile makes no statement about its retrieval quality, and no measured quality exists for it. Its purpose is a search path that each implementation can make again with the same result.

## The method `aavanam/supplied-vectors/v1`

The application runs an embedding model, makes one vector of 8-bit integers for each unit, and writes the vectors with the index. The application also makes the query vector. The store gives the exact order of the dot products.

| Subject | Decision | Reason |
|---|---|---|
| Place of the vectors | The field `vectors` of the index, a payload | The bytes are in the byte closure of the index. Thus export, delta export, the raw bundle and the digest check apply with no new rule. The payload of an `artifact` is opaque (KND-OPQ-2), so the store cannot read vectors from it |
| Form | One record for each unit: the 32 bytes of the reference digest, then one byte for each dimension, in the order of the references | The key finds a vector in a wrong position. The order permits one pass with no table in memory |
| Element | `int8` only | The dot product of two integer vectors is exact in each language. A floating point sum can depend on the order of the additions |
| Similarity | `dot` only | The store needs no division and no square root. An application that needs a cosine order normalizes each vector first |
| Largest score | 4096 x 128 x 128 = 67108864 | The value is exact in a signed 32-bit integer and in a JSON number |
| Model | `parameters` has the name of the model and a text that identifies the exact model, in the field `digest`. The text is a digest, or a version if the model has no digest. A search gives the same text | An index and a model file can change at different times. A vector of a different model with the same dimensions gives a wrong order and no fault. The comparison of the two strings finds this |
| No threshold | Each unit is a candidate, also with a negative score | The meaning of a score depends on the model. The application uses `limit` |
| Size | 64 MiB or less, checked on the descriptor | The store refuses a larger payload before it reads the bytes |

An element type or a similarity of a later version is a new value of the parameter. Thus it is a compatible addition.

The size of one record is 32 bytes plus one byte for each dimension:

| Units | Dimensions | Size of `vectors` |
|---|---|---|
| 2000 | 384 | 832000 bytes |
| 20000 | 384 | 8320000 bytes |
| 20000 | 1024 | 21120000 bytes |

The limit of 64 MiB permits 161319 units at 384 dimensions and 63550 units at 1024 dimensions. The JSON form of a bundle encodes the bytes as base64, which adds one third.

## Two indexes of one snapshot

One snapshot can have many indexes, for example an index of a large model for a server and an index of a small model for a device. Each index is a different object with its own `vectors`. A read context can have the two indexes as roots, and each search names one of them. An export with only the small index as a root has no bytes of the large index, because the snapshot does not refer to its indexes.

## An index in a layered context

`open_context` with `layer` can name indexes of the base snapshot in the field `indexes`. The store checks the count of `roots` before it knows the kind of a root, so an index is in its own field and not in `roots`.

The index adds only itself to the context. Its snapshot has the replaced units in its closure, and these units must stay outside the context. A search gives the units of the base that are members. It gives no item for a replaced unit and no item for a unit of the layer, because the index has no vector for it.

## The example of the issue

A reader opens a context with the snapshot S7 and the index of S7. The reader calls `semantic_search` with a query and `limit` 5. The result has five items. Each item has the revision of a unit, its logical ID and the snapshot S7. If more than five items match, the status is `partial` with the reason `bounds_reached`, because the limit is a declared bound.

## Limits

- An index has only the items of its snapshot. A layered context (document 23) has no index for the units of its layer. An application that needs a search through such units publishes them in a collection with its own snapshot and index. Two indexes of `aavanam/supplied-vectors/v1` with equal parameters give comparable scores.
- A new snapshot needs a new index, and its `vectors` payload is new. Thus a delta bundle has all the vectors again, also if one unit changed.
- A filtered bundle has the matched units as its roots, and no snapshot (BUN-FLT-3). Thus it has no index.
- An `export` with `permit` withholds the vectors, because the snapshot has no redistribution statement about its index (IDX-VEC-5).
- An index is not a retained root of `gc_collect` (LIF-GC-3). The application names it in `roots`.
- The store does not make an index for a new snapshot. The application writes the index descriptor for the new snapshot.
- The store does not check that a consumer made a search through an index that its lock records.
- A Go store declares the profile in its field `Profiles` (#132). A Go store that does not declare it keeps the reserved response. The network read binding has `semantic_search` from `api_minor` 3, for a store that declares the profile (NET-SCP-1).
- The Go implementations can keep a list of the items of each bucket in memory, for one read context and one index of `aavanam/hashed-terms/v1`. They keep it only if the store has the bytes of each text, and only in the limit of the memory for read contexts. A removal drops it. If the list is not in memory, a search reads the texts of the snapshot again and gives the same result.
