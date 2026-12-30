# Bundles and closure

State: normative. Prefix: `BUN`. Profile: `aavanam/base/v1`.

## Scope

This document defines capability closure, bundle manifests, export, the filtered export, license and redistribution status, import, the bundle update of a device store, the delta export, the raw bundle form, the removal of content from a device store, excerpt objects and the active set of a device store. A device store takes its content only from `import`. Local outputs stay separate.

This document also defines the optional read-only mode of a device store or its local output store.

## Topics

| Topic | Subject |
|---|---|
| `CLS` | Capability closure obligations |
| `MAN` | Bundle manifests and identity |
| `EXP` | Export |
| `RED` | License and redistribution status in an export |
| `FLT` | The filtered export |
| `IMP` | Import, the store roles and integrity |
| `RO` | Read-only mode |
| `UPD` | The bundle update of a device store |
| `DLT` | The delta export and the import of a delta bundle |
| `RAW` | The raw bundle form |
| `RMV` | The removal of content from a device store |
| `EXC` | Excerpt objects and parent validation |
| `SET` | The active set of a device store |

## Clauses

### Capability closure

**BUN-CLS-1.** An operation in a read context reads only the members of the context (CTX-OPN-2, CTX-OPN-4) and the payload bytes of their byte closure (KND-DEP-3). Thus no capability of the capability table (CTX-PRJ-1) needs an object or bytes outside the closure of the roots of the context. The capability closure of a set of roots is this closure and its byte closure. A bundle has the capability closure of its roots (BUN-EXP-2). An implementation MUST NOT make an operation read an object or bytes outside the capability closure of the roots of its context.

**BUN-CLS-2.** A record refers to its subject, and the subject does not refer to the record (KND-REF-6). Thus a record about an object is in the capability closure only if it is in the closure of a root, for example as a member of a RelationSet of a unit or of a snapshot. If a consumer on a device store needs a record, the application exports a root that has the record in its closure. The store MUST NOT add a record to a bundle because its subject is in the closure.

**BUN-CLS-3.** A device store has an `ok` import of a bundle (BUN-IMP-3) with the roots R. Each root of R has kind `knowledge-unit` or `snapshot`. A read context on the device store with the roots R and the `capabilities` of a read context on the writer store has the same members (CTX-OPN-2). If a request names only members of the context and the bundle withholds no bytes, the operation gives the same status, reasons and items as in the writer context. A read that needs withheld bytes can give `payload_missing` on the device store (BUN-IMP-9). A reference outside the closure of R can give a different reason. On the writer store, it gives `not_in_context` if the store has the object. On the device store, it gives `unknown_ref` (CTX-OPN-4). The envelope field `context` has the identity of the device context (CTX-OPN-3). An import does not copy the catalog of the writer store. Thus a name in `heads` on a device store gives `no_head` (CTX-VIW-2). FMD-CLS-1 replaces this clause for a bundle with the filter metadata of document 27.

**BUN-CLS-4.** With the read contexts of BUN-CLS-3, `execution_inputs` and `build_inputs` give the same status, reasons, items and `lock` on the device store as on the writer store. The device store writes the lock to its local output store (BUN-IMP-7). The `requires` of the request names the capabilities that the consumer needs on the device (LCK-CAP-3). If the device context does not have one of them, the result is `capability_unavailable` (LCK-CAP-2). Thus two consumers that get the same `lock` declared the same inputs and the same covered closure. The lock does not show which objects a consumer read (LCK-EXE-5, LCK-CAP-3).

**BUN-CLS-5.** A device bundle of a Serving context is the bundle of an `export` with no `filter`, where each root is a snapshot of a collection with the section `serving` (PUB-SEC-1). The closure of such a snapshot has no Evidence material (PUB-SEC-3, CRD-SRV-1). Thus the bundle MUST NOT have a descriptor of kind `source`, `reading`, `excerpt` or `evidence`, and it MUST NOT have payload bytes that only such a descriptor names (BUN-EXP-2, PUB-SEC-4). This applies also if the writer store has Evidence material about the members of the snapshot in a different collection (BUN-CLS-2). A device store with only such bundles has no Evidence material. `import` has no check for a section or for a kind. A bundle with a different root, for example a snapshot of a collection with no section, can move Evidence material to a device store (BUN-CLS-3).

### Bundle manifests

**BUN-MAN-1.** A bundle is a JSON object with the fields `format`, `roots`, `descriptors` and `payloads`. It can also have the field `withheld` (BUN-RED-5), the field `filter` (BUN-FLT-4) and the field `base` (BUN-DLT-3). It has no other field. `format` is `aavanam-bundle/v1`. `roots` is a list of one or more references. `descriptors` is a list of descriptor JSON texts. `payloads` is an object. Each key is a payload digest, and each value is the base64 encoding (RFC 4648, section 4) of the bytes. `withheld` is a list of one or more payload digests, with no duplicate. A digest in `withheld` is not a key of `payloads`. `base` is a list of one or more references. For a store that declares the profile `aavanam/signed-bundle/v1`, a bundle can also have the field `statement` (SGN-STM-1).

### Export

**BUN-EXP-1.** The request of `export` has the fields `context` (CTX-OPN-3) and `roots`, a list of one or more references. It can also have the field `permit` (BUN-RED-4), the field `filter` (BUN-FLT-1) and the field `base_context` (BUN-DLT-1). A store that declares the profile of document 27 also permits the field `with_filter_metadata` (FMD-EXP-1). If a root is not in the store, the result has status `not_found` and reason `unknown_ref`. If a root is in the store but not in the read context, the result has status `not_found` and reason `not_in_context`. The result has a reason for each affected root. In these cases, the result has no items and no `bundle`. The check of the read context comes before the check of the roots (CTX-CHK-3, CTX-CHK-4).

**BUN-EXP-2.** This clause and BUN-EXP-3 give the export of a request with no `filter`. BUN-FLT-1 to BUN-FLT-4 give the export of a request with `filter`. BUN-DLT-2 gives the changes for a request with `base_context`. If each root is in the read context, the result has status `ok`, and the envelope field `bundle` is a bundle (BUN-MAN-1). Its `roots` are the roots of the request. Its `descriptors` have the descriptor of each object in the closure of the roots (KND-DEP-3), one time each. Its `payloads` have the bytes of each digest in the byte closure, except a withheld digest (BUN-RED-5). The bundle MUST NOT have a descriptor or bytes outside the closure.

**BUN-EXP-3.** The result has one item for each object in the closure of the roots. Each item has status `ok` and the fields `ref`, `redistribution`, `license` and `withheld` (BUN-RED-6). The order of the items and of `descriptors` is not specified.

### License and redistribution status

**BUN-RED-1.** The base profile defines the observation type `aavanam/redistribution/v1`. An observation of this type is the statement of a producer or an application about the license and the redistribution status of the payload bytes of each of its subjects. Its `values` is an object with these fields, and no other field:

| Field | Value |
|---|---|
| `license` | A string with one or more characters, or null. Null states that the declarer does not know the license. The store compares the string only as a string |
| `redistribution` | One of the declared values `redistributable`, `no_redistribution` and `unknown` |

The store does not read the `scope` of the observation. It does not check that a statement is correct, and it does not interpret a license.

**BUN-RED-2.** The statements of an object in an export are the observations of type `aavanam/redistribution/v1` in the closure of the roots of the request that have the object in their `subjects`. The store gives the redistribution value of the object with the first rule that applies:

1. If the descriptor of the object has no `payload` value type field with a value (KND-DEP-3), the value is `no_payload`.
2. If the `values` of a statement does not agree with BUN-RED-1, the value is `invalid`.
3. If the object has no statement, the value is `undeclared`.
4. If two statements have a different `license` or a different `redistribution`, the value is `conflict`.
5. If not, the value is the `redistribution` of the statements.

The license value is the `license` of the statements for rule 5, and null for the other rules. The closed set of redistribution values is these seven values. No other value is permitted.

**BUN-RED-3.** The store MUST NOT give a declared value to an object with the value `undeclared`, `conflict` or `invalid`. It MUST NOT select one statement of a conflict. A statement applies only to its own subjects. Thus a statement about a `source` does not apply to a `reading` or an `excerpt` of that source, and a statement about a snapshot does not apply to its members. The store reports these values. It does not decide that bytes can be redistributed.

**BUN-RED-4.** The field `permit` of an `export` request is a set (KND-SCH-5) of zero or more declared values of BUN-RED-1. The application selects the values that its target permits. If a value is not a declared value, the result has status `failed` and reason `field_type`. A duplicate value gives status `failed` and reason `field_count`. In these cases, the result has no items and no `bundle`. If the request has `permit`, the store withholds each object whose redistribution value is not `no_payload` and is not in `permit`. Thus an object with the value `undeclared`, `conflict` or `invalid` is always withheld. If the request has no `permit`, the store withholds no object on the basis of its redistribution value. An empty `permit` is not the same as no `permit`. It withholds each object with a payload.

**BUN-RED-5.** The withheld digests are the payload digests of each withheld object. A digest is withheld also if a different object in the closure has the same digest and is not withheld. `payloads` has no key for a withheld digest. The field `withheld` of the bundle lists each withheld digest. If no digest is withheld, the bundle has no field `withheld`. The descriptor of a withheld object stays in `descriptors`. Thus each reference in the bundle keeps its target in the bundle, and the descriptors are the full closure of the roots (BUN-EXP-2).

**BUN-RED-6.** The field `redistribution` of an export item is the redistribution value of the object (BUN-RED-2). The field `license` is its license value. The field `withheld` is `true` if a payload digest of the object is withheld (BUN-RED-5), and `false` if not. The items with `withheld` `true` are the list of the objects that the export left out of `payloads`. A withheld object is not a failure of the export. The result status stays `ok` (STS-SET-4).

**BUN-RED-7.** An export MUST withhold each digest in the byte closure whose bytes the store does not have, also if the request has no `permit` or its `permit` covers the object. The export MUST list each such digest in `withheld`, omit it from `payloads` and keep each descriptor (BUN-RED-5). Each affected item MUST have `withheld` `true`, with its `redistribution` and `license` values from BUN-RED-2 (BUN-RED-6). The result status stays `ok`.

### Filtered export

**BUN-FLT-1.** The field `filter` of an `export` request is a filter (DSC-FLT-8). If the value does not agree with DSC-FLT-8, the result has status `failed` and reason `field_type`, and it has no items and no `bundle`. The store checks the form of the request first, then the roots (BUN-EXP-1), then the candidates. The candidates of a filtered export are the objects of kind `knowledge-unit` in the closure of the request roots (KND-DEP-3). The store checks each candidate against the filter (DSC-FLT-9), with the overlays of the read context of the request (DSC-FLT-2).

**BUN-FLT-2.** `export` is a complete operation (STS-ENV-4). Thus a filtered export gives a bundle only if the store can tell for each candidate if it matches.

1. If a check of DSC-FLT-9 fails for one or more candidates, the result has no items and no `bundle`. The status is the first status of these outcomes in the order of STS-ENV-3 rule 6, and the reasons are the reasons of the outcomes that have that status.
2. If not, and no candidate matches the filter (DSC-FLT-10), the result has status `unresolved` and reason `no_match`, and it has no items and no `bundle`. The `refs` of the reason name the request roots. This applies also if the closure of the roots has no candidate.
3. If not, and the closure of the candidates that match has a candidate that does not match, the result has status `incompatible` and reason `unmatched_dependency`, and it has no items and no `bundle`. The result has one reason for each such candidate, with the candidate in `refs`. A bundle has the closure of its roots (BUN-CLS-1), so the store cannot leave out this candidate. For example, a unit that matches can have an OverlaySet with an overlay about a unit that does not match.

**BUN-FLT-3.** If no rule of BUN-FLT-2 applies, the result has status `ok`, and the envelope field `bundle` is a bundle (BUN-MAN-1).

1. The `roots` of the bundle are the candidates that match the filter, in ascending string order. They are not the roots of the request.
2. The `descriptors`, the `payloads` and the `withheld` of the bundle are those of BUN-EXP-2, BUN-RED-5 and BUN-RED-7 for the closure of these roots. The bundle MUST NOT have a descriptor or bytes outside this closure. By rule 3 of BUN-FLT-2, this closure has no candidate that does not match. Thus the objects of kind `knowledge-unit` in the bundle are exactly its roots, and the bundle does not have a request root that is a snapshot.
3. The result has one item for each object in this closure, with the fields of BUN-EXP-3. Each item also has the field `matched`. It is `true` for a root of the bundle, and `false` for each other object.

An overlay that gives a filter value is in the bundle only if it is in the closure of a matched candidate (BUN-CLS-2). An overlay refers to its subject (BND-OVL-1), so the closure of a `knowledge-unit` does not have the overlays about that unit. Thus the store applies the filter on the writer store, and a device store with the bundle has the content that matched. A store that declares the profile of document 27 can also write these overlays into the bundle (FMD-EXP-2).

**BUN-FLT-4.** The field `filter` of a bundle records the filter of the export. A filtered export writes the `filter` of the request into this field, with no change. A bundle of an export with no filter has no field `filter`. At `import`, a `filter` that does not agree with DSC-FLT-8 gives status `failed` and reason `field_type` (BUN-IMP-1). The import does not apply the filter, and it does not check the roots of the bundle against it. The field is a record of the selection, not a proof of it.

**BUN-FLT-5.** A filtered listing and a filtered export give the same content. In one read context, a `list_items` request with the `kinds` value `knowledge-unit` and a filter gives the items L. An `export` request with the same filter, and with roots whose closure has the same objects of kind `knowledge-unit`, gives the bundle B.

1. If each item of L is `ok`, L has one or more items, and rule 4 does not apply, the `roots` of B are the `ref` values of L.
2. If an item of L is not `ok`, the export is not `ok`, with the status and the reasons of BUN-FLT-2 rule 1.
3. If L has no items, the export has reason `no_match`.
4. If each item of L is `ok`, and the closure of an item of L has an object of kind `knowledge-unit` that is not in L, the export has reason `unmatched_dependency` (BUN-FLT-2 rule 3). The listing gives locations, so it does not have this check.

On a device store with an `ok` import of B, a read context with the roots of B has these roots as its only members of kind `knowledge-unit` (BUN-FLT-3 rule 2, BUN-CLS-3).

### Import

**BUN-IMP-1.** The request of `import` has the field `bundle`. If the value does not agree with BUN-MAN-1, the result has status `failed` and reason `field_type`. It checks only the form of the field `filter` (BUN-FLT-4). BUN-DLT-4 gives the checks of the field `base`. An `import` can take a raw bundle in place of this request (BUN-RAW-4).

**BUN-IMP-2.** The store checks each descriptor of the bundle with the steps of STS-MAL-3, with two changes: a reference target or payload bytes can be in the bundle or in the store, and withheld bytes can be absent (BUN-IMP-9). If a reference target or the bytes of a payload are in neither, the result has status `failed` and reason `bundle_incomplete`, except for withheld bytes as BUN-IMP-9 permits. This exception applies also to a device store. If a root is not a descriptor of the bundle, the result also has status `failed` and reason `bundle_incomplete`. For a delta bundle, BUN-DLT-4 gives the rule for a root. A different check that fails gives its own status and reason. If more than one descriptor fails a check, the store applies rule 6 of STS-ENV-3 to the outcomes of the descriptors, as if each descriptor were an item. A root that is not a descriptor of the bundle is one more `failed` outcome. Thus these outcomes give the status and the reasons of the result, but the result has no items (BUN-IMP-4).

**BUN-IMP-3.** If each check passes, the store adds each object of the bundle, and the result has status `ok`. The result has one item for each descriptor of the bundle. Each item has status `ok` and the field `ref`. The order of the items is not specified.

**BUN-IMP-4.** `import` is a complete operation (STS-ENV-4). If it is not `ok`, the result has no items, and the store does not change.

**BUN-IMP-5.** A store has one of three roles: a writer store, a device store or a local output store. The application selects the role when it creates the store. The role does not change, and a request does not name it. A device store has one local output store, and a local output store belongs to one device store. The application creates the two stores together.

**BUN-IMP-6.** A device store takes its content only from `import`. `put`, `create_snapshot`, `create_candidate` and `publish` on a device store give status `unsupported` with reason `read_only_store`. The store checks the role after the operation (STS-MAL-5) and before the request. The result has no items, and the store does not change (STS-ENV-4). An operation that only reads, for example `open_context`, `get` or `export`, is permitted on a device store. `import` is permitted on a device store, also if the device store has objects (BUN-UPD-1). It does not give `read_only_store`. `gc_collect` is also permitted on a device store (BUN-RMV-4).

**BUN-IMP-7.** `execution_inputs` and `build_inputs` on a device store read in a context of the device store. The store writes the lock to the local output store of the device store, and does not change the device store. Thus in LCK-EXE-4 and LCK-BLD-3, the store that has or does not have the lock is the local output store.

**BUN-IMP-8.** The objects of a local output store are the objects that it keeps and the objects of its device store. Its payload bytes are the bytes that it keeps and the bytes of its device store. Each rule that names an object or bytes in the store uses these sets for a local output store, for example KND-REF-2, KND-DEP-3, BUN-IMP-2 and CTX-OPN-1. A write to a local output store adds objects and bytes only to the local output store. If the device store has an object or bytes, a write of them does not change the local output store (IDN-CAN-3). An import does not remove an object or bytes of a device store (BUN-UPD-3), and each object of the local output store is a retained root of `gc_collect` on the device store (BUN-RMV-4). Thus each target of an object in the local output store stays in one of the two stores.

**BUN-IMP-9.** If the bundle lists a digest in `withheld` and the store does not have its bytes, the store MUST keep each descriptor that names it without the bytes, if the other checks pass. This rule applies to a writer store, a device store and a local output store (BUN-IMP-5), subject to BUN-IMP-6. The store MUST defer the payload bytes step of STS-MAL-3 for this payload. It MUST defer BUN-EXC-3 for an excerpt if the excerpt bytes or its parent bytes are withheld and absent. A read that needs absent bytes MUST give status `not_found` and reason `payload_missing` (QRY-DAT-2, CRD-READ-2). If the store has the bytes, the store MUST check them even if the bundle lists the digest in `withheld`. An export withholds absent bytes as BUN-RED-7 states.

**BUN-IMP-10.** The store MUST keep a record of each deferred payload check and excerpt check (BUN-IMP-9). For an excerpt, the record MUST name each absent digest of the excerpt and its parent, also if an earlier import withheld it. Before a later write adds bytes of a recorded digest, the store MUST do the deferred checks for each affected descriptor with the bytes then in the store or in the write. A check that still needs absent bytes stays deferred. If a check fails, each descriptor of the original write batch that names the added digest in a payload field MUST get the status and reason of the failed check. This applies also if the store already has that descriptor. The write MUST leave the store unchanged (STS-ENV-4, STS-ENV-5). A local output store MUST include the deferred checks of its device store (BUN-IMP-8), before it filters descriptors or bytes that the device store has.

**BUN-IMP-11.** An import MUST check the withheld descriptors again in its write transaction, with the bytes then in the store or in the write. Bytes that arrived after the first absence check MUST pass the payload bytes step of STS-MAL-3, including the digest and size checks, and each deferred excerpt check that these bytes permit. If a check fails, the import MUST give the status and reason of that check and MUST leave the store unchanged (BUN-IMP-4). The store MUST record the checks that remain deferred in the same transaction as the descriptors.

**BUN-IMP-12.** Before a store uses payload bytes of a descriptor in a read operation, it MUST do each deferred check of that descriptor only. A check of a different descriptor MUST NOT affect this read, even if both descriptors name the same payload digest. A local output store MUST include the deferred checks of the descriptor in its device store and use the bytes of both stores (BUN-IMP-8). This rule applies also if the local output store had the bytes before the device import. If a check fails or still needs absent bytes, the store MUST treat the payload bytes as absent for this descriptor. Thus a read that needs these bytes gives status `not_found` and reason `payload_missing`. Search follows its rule for absent bytes. Before an export includes payload bytes, it MUST apply these checks to each descriptor in the closure of its bundle roots that names the digest (BUN-FLT-3 rule 2 for a filtered export). If any descriptor in this closure fails a check or still needs absent bytes, the export MUST withhold each payload digest of that descriptor (BUN-RED-7). This rule applies also if a descriptor that passes its checks shares the digest. A descriptor outside the closure of the bundle roots MUST NOT affect the export. A read MUST NOT remove a deferred check or change either store.

Note: An `ok` import can keep a descriptor of absent bytes. The local output store can already have those bytes. The checks of the descriptor itself run at import (STS-MAL-3, except the payload bytes step). The deferred checks of that descriptor run before new bytes enter the store (BUN-IMP-10) and before the local output store uses bytes for that descriptor that it already has (BUN-IMP-12). Thus the store never serves bytes for a descriptor before each check of that descriptor passes. A different descriptor with the same digest does not block a read. An export has one payload entry per digest, so it withholds a shared digest if any descriptor in its requested closure cannot use those bytes. The importer can find the deferred digests in the `withheld` field of the bundle that it supplied.

### Read-only mode

**BUN-RO-1.** A device store or a local output store MAY offer read-only mode. If a store offers it, the store MUST let the caller select the mode at the open. The rules of BUN-RO-2 to BUN-RO-4 apply for the life of that open. If the caller does not select the mode, the store opens in the usual mode.

**BUN-RO-2.** In read-only mode, a read MUST NOT add, change or remove a derived row. A read MUST give the same result as in the usual mode on the same content and in the same read context. If derived rows are absent, the store MUST read the objects or payload bytes that it needs (MIG-STG-4).

**BUN-RO-3.** In read-only mode, the store MUST refuse an operation that its role permits and that can write a row other than a derived row. The table lists these operations. The result MUST give status `unsupported` with one reason, `read_only_mode`. This includes status `unsupported` for `close_context` in the operation table of document 03. The result MUST have no items and no lock. The store MUST leave the device store and the local output store unchanged (STS-ENV-4). The store MUST apply this check after the operation and role checks of STS-MAL-5 and before it validates the request. The check also applies to a request that would write no row in the usual mode.

| Store | Operations that give `read_only_mode` |
|---|---|
| Device and local output | `import`, `open_context`, `close_context`, `execution_inputs`, `build_inputs` |
| Device only | `activate_set`, `gc_collect` |
| Device with `aavanam/signed-bundle/v1` | `declare_statement_root`, `rotate_statement_keys` |
| Local output only | `put`, `create_snapshot`, `create_candidate`, `publish` |

The trust operations are available only if the store declares that profile (SGN-PRF-4). The usual role refusals apply. For example, `put` on the device store gives `read_only_store` (BUN-IMP-6).

**BUN-RO-4.** For a read that needs a context, the caller MUST give the identity of an open read context that the store already has (CTX-OPN-3). The caller can record the identity when it opens the context in the usual mode. The store MUST apply the usual rules for the life, members and capabilities of that context. When the operation checks the context, an absent or ended context gives `failed` with reason `context_expired` (CTX-LIF-5). An operation that reads without a context, for example `active_set`, uses its usual request.

### Bundle update

**BUN-UPD-1.** A bundle update is an `import` on a device store that has objects. The store applies BUN-IMP-1 and BUN-IMP-2 to the bundle, with no change. Thus a reference target or payload bytes can be in the bundle or in the device store. A bundle update has no other check, except for a delta bundle (BUN-DLT-4). The store does not compare the roots of the bundle with the roots of an earlier import. The bundle can have an object that the store has, and it does not have to contain each object that the store has.

**BUN-UPD-2.** If each check passes, the result is the result of BUN-IMP-3: status `ok`, with one item for each descriptor of the bundle, also for a descriptor that the store has. The store MUST add only the objects and the bytes that it does not have (IDN-CAN-3). Thus an `import` of a bundle whose objects and bytes are all in the store does not change the content of the store.

**BUN-UPD-3.** A bundle update MUST NOT remove or change an object, payload bytes or a read context of the device store or of its local output store. Thus a read context that the store opened before the update has the same roots and the same members after it (CTX-OPN-2). An object that only the update added is not a member of that context, so a request for it gives `not_in_context` (CTX-OPN-4). An operation in that context gives the same status, reasons and items as before the update, with one exception: a read that needed absent bytes can find the bytes that the update added (BUN-UPD-5). Only `gc_collect` removes the content of an earlier import, and only the content that no retained root reaches (BUN-RMV-4).

**BUN-UPD-4.** BUN-CLS-3 and BUN-CLS-4 apply to each `ok` import of a device store, not only to the first. Thus after a bundle update with the roots R, a read context on the device store with the roots R has the members of the closure of R, and it finds the content that the update added. The roots of one read context can come from more than one import (CTX-OPN-1).

**BUN-UPD-5.** A bundle update is a write in the sense of BUN-IMP-10. If the update has the bytes of a digest with a deferred check of an earlier import, the store MUST do each deferred check of that digest before it adds the bytes. If each check passes, the store adds the bytes and removes the records of these checks. Then a read of the affected descriptor gives its bytes (BUN-IMP-12). If a check fails, the result has the status and the reason of the failed check for each descriptor of the bundle that names the digest in a payload field (BUN-IMP-10, BUN-IMP-2), it has no items, and the store does not change (BUN-UPD-6). A bundle update can also withhold a digest (BUN-IMP-9). Then BUN-IMP-9 to BUN-IMP-11 apply to it as to a first import.

**BUN-UPD-6.** A bundle update that is not `ok` MUST leave the device store and its local output store unchanged (BUN-IMP-4). The store keeps each object, the bytes, each deferred check record and each read context of before the call. Thus a failed update of a device store does not affect the content of the earlier imports.

### Delta export and import

**BUN-DLT-1.** The field `base_context` of an `export` request is the identity of a read context of the same store (CTX-OPN-3), the base context. The base context names content that the target store has, for example a read context on the roots of an earlier bundle (DEV-UPD-2). If the value is not a string, the result has status `failed` and reason `field_type`. If the store does not have the base context, the result has status `failed` and reason `context_expired`, as for the field `context`. In these cases, the result has no items and no `bundle`. The store checks the base context after the read context of the request and before the roots (BUN-EXP-1). The base roots are the roots of the base context (CTX-OPN-1), the head snapshot of each name of its `heads` (CTX-VIW-2) and, for a layered context, its layer (LYR-OPN-3) and its `indexes` (IDX-LAY-5). A read context has at most one snapshot of a collection (CTX-CMP-1). Thus the snapshot of an earlier bundle and the snapshot of an update are in two read contexts, and a base root does not have to be a member of the read context of the request. The base context can also be the read context of the request.

**BUN-DLT-2.** An export with `base_context` is a delta export, and its bundle is a delta bundle. The full closure is the closure of the roots of the bundle (BUN-EXP-2, or rule 2 of BUN-FLT-3 for a filtered export). The base closure is the closure of the base roots (KND-DEP-3, LYR-PRE-5), and a base digest is a digest in the byte closure of the base roots. The store reads the base closure only to find the objects and the digests that the bundle leaves out. The bundle and the items have no object and no bytes from outside the full closure (BUN-CLS-1). A delta export gives the result of the same request with no `base_context`, with these changes:

1. `descriptors` has the descriptor of each object of the full closure that is not in the base closure, one time each.
2. `payloads` has the bytes of each digest that a descriptor of the bundle names in a payload field, except a withheld digest and except a base digest.
3. The withheld digests are those of BUN-RED-5 and BUN-RED-7 for the full closure. The field `withheld` lists each withheld digest that a descriptor of the bundle names in a payload field. It also lists each withheld digest of the parent of an `excerpt` of the bundle, because the check of BUN-EXC-3 reads the bytes of the parent. The parent can be an object of the base closure. If the list is empty, the bundle has no field `withheld`.
4. The field `base` of the bundle is the list of the base roots, with no duplicate, in ascending string order.
5. The result has one item for each descriptor of the bundle, with the fields of BUN-EXP-3 and, for a filtered export, the field `matched` (BUN-FLT-3).

The bundle MUST NOT have a descriptor of the base closure or the bytes of a base digest. The `roots` of the bundle do not change. Thus a root can be an object of the base closure, and then the bundle has no descriptor and no item for it. If each object of the full closure is in the base closure, the bundle has no descriptor and no payload, and the result has status `ok` and no items.

**BUN-DLT-3.** The field `base` of a bundle records the base roots of a delta export. A bundle of an export with no `base_context` has no field `base`. A bundle with the field `base` is a delta bundle. The writer store has no record of the content of a target store. Thus the application names a base context only if the target store has each base root. The import checks this (BUN-DLT-4). The export does not.

**BUN-DLT-4.** An `import` of a delta bundle applies BUN-IMP-1 and BUN-IMP-2 to the bundle, with these changes:

1. Each base root MUST be an object in the store. A base root that is not in the store is one more `failed` outcome with reason `bundle_incomplete`, as for a root in BUN-IMP-2. A store that has an object has each object of its closure (KND-REF-2, BUN-IMP-2). Thus each object that the delta export left out is in the store.
2. A root MUST be a descriptor of the bundle or an object in the store. A root that is neither is one more `failed` outcome with reason `bundle_incomplete`.
3. The other checks do not change. A reference target or payload bytes can be in the bundle or in the store. Thus a descriptor of the bundle can name a base digest, and an `excerpt` of the bundle can have a parent with a base digest. If the store does not have the bytes of such a digest, the result has status `failed` and reason `bundle_incomplete`, unless the bundle lists the digest in `withheld` (BUN-IMP-9).

The import does not read the bytes of a base digest that no check of a descriptor of the bundle needs. The store has these bytes, or a record of a deferred check for them, from the import that added their descriptor (BUN-IMP-10). An import of a delta bundle that is not `ok` leaves the store unchanged (BUN-IMP-4, BUN-UPD-6). If each check passes, the result is the result of BUN-IMP-3, with one item for each descriptor of the bundle. A delta bundle with no descriptor gives status `ok` and no items.

**BUN-DLT-5.** A store has each base root of a request. After an `ok` import of the delta bundle of the request, the store has each object of the full closure. It has the bytes of each digest in the byte closure of the roots, except a digest that the bundle lists in `withheld` and a base digest whose bytes the store did not have before the import. Thus the store has the same objects as after an `ok` import of the bundle of the same request with no `base_context`. BUN-CLS-3 and BUN-CLS-4 apply to an `ok` import of a delta bundle (BUN-UPD-4). A read that needs bytes that are absent gives `payload_missing` (BUN-IMP-12). A delta bundle is not a record of a removal. It does not remove an object that only the base closure has (BUN-UPD-3).

### Raw bundle form

**BUN-RAW-1.** A raw bundle is a byte sequence with two parts: the manifest line, then the payload section. The manifest line is the UTF-8 text of one JSON object, the manifest, then one line feed byte (`0A`). The text of the manifest has no line feed byte. The manifest has the fields `format`, `roots`, `descriptors` and `payloads`. It can also have the fields `withheld`, `filter` and `base`. It has no other field. `format` is `aavanam-bundle-raw/v1`. `roots`, `descriptors`, `withheld`, `filter` and `base` have the form of BUN-MAN-1. `payloads` is a list of zero or more entries. An entry is an object with the fields `digest` and `size`, and no other field. `digest` is a payload digest. `size` is an integer that is 0 or more. No two entries have the same `digest`. A digest in `withheld` is not the `digest` of an entry. For a store that declares the profile `aavanam/signed-bundle/v1`, the manifest can also have the field `statement` (SGN-STM-1).

**BUN-RAW-2.** The payload section has the bytes of each entry of `payloads`, in the order of the list. The bytes of an entry are exactly `size` bytes. The section has no other byte: no length, no separator, no padding and no byte after the bytes of the last entry. No payload is base64 text. Thus a reader gets the position of each payload from the manifest. It can read the section one time, from the start to the end, and check each payload when it has the bytes of that payload.

**BUN-RAW-3.** The bundle of a raw bundle is the bundle (BUN-MAN-1) with the same `roots`, `descriptors`, `withheld`, `filter` and `base`, and with one key in `payloads` for each entry: the `digest` of the entry, with the base64 encoding of the bytes of the entry. A raw form of a bundle is a raw bundle whose bundle is that bundle. The `size` of each entry is the number of bytes of its payload. The order of the entries is not specified. An implementation or an application makes a raw form from a bundle with no read of a store. `export` gives a bundle. It does not give a raw bundle.

**BUN-RAW-4.** `import` takes a raw bundle in place of its request. The store does these checks in this order, and it stops at the first check that fails:

1. The byte sequence has a line feed byte, and the bytes before the first line feed byte are the text of one JSON value. If not, the result has status `failed` and the reason of the JSON form step of STS-MAL-3: `malformed_json`, `duplicate_key` or `non_ijson_value`. A byte sequence with no line feed byte gives `malformed_json`.
2. The manifest agrees with BUN-RAW-1. If not, the result has status `failed` and reason `field_type`.
3. For each entry, in the order of the list: the payload section has `size` more bytes, and these bytes have the `digest` of the entry. If the section ends before `size` bytes, the result has status `failed` and reason `field_type`. If the bytes have a different digest, the result has status `failed` and reason `digest_mismatch`.
4. The payload section has no byte after the bytes of the last entry. If it has, the result has status `failed` and reason `field_type`.

In each of these cases, the result has one reason and no items, and the store does not change (BUN-IMP-4). The store MUST check the digest of an entry before it uses the bytes of that entry. A store that reads a raw bundle piece by piece MUST keep each piece apart from its content until each check of this clause and of BUN-RAW-5 passes.

**BUN-RAW-5.** If each check of BUN-RAW-4 passes, the result of the `import` is the result of an `import` of the bundle of the raw bundle (BUN-RAW-3): the checks of BUN-IMP-2, of BUN-IMP-9 to BUN-IMP-11, of BUN-UPD-1 to BUN-UPD-6 and of BUN-DLT-4 apply with no change. Thus a raw bundle can be a delta bundle, and it can withhold a digest. An `ok` import of a raw bundle gives the same items and the same store content as an `ok` import of its bundle. The digest check of BUN-RAW-4 does not replace the payload bytes step of STS-MAL-3. That step compares the bytes with the `digest` and the `size` of each descriptor that names them.

**BUN-RAW-6.** The `size` of an entry of `payloads` (BUN-RAW-1) is less than 2 to the power of 63 (9223372036854775808). A manifest with an entry whose `size` is that value or more does not agree with BUN-RAW-1. Step 2 of BUN-RAW-4 gives `failed` with `field_type` for it, also if the bytes of an earlier entry have a different digest. A payload of a store has fewer bytes than that value, so this rule refuses no raw form that a store makes from its bundle (BUN-RAW-3).

### Excerpt objects

**BUN-EXC-1.** The `ranges` of an `excerpt` is a list of one or more objects. Each object has the fields `start` and `end` and no other field. `start` and `end` are integers, and 0 <= `start` <= `end`. A range gives the bytes of the parent payload from offset `start` up to offset `end`, without the byte at `end`. If `ranges` does not agree with this form, the store MUST reject the write with status `failed` and reason `field_type`.

**BUN-EXC-2.** The ranges MUST be in ascending order, and MUST NOT overlap. Thus the `start` of each range is equal to or more than the `end` of the range before it. If they are not, the store MUST reject the write with status `failed` and reason `field_type`.

**BUN-EXC-3.** The payload bytes of an `excerpt` MUST be equal to the bytes of the parent payload in each range, joined in the order of `ranges`. If a range ends after the parent payload, or the bytes are not equal, the store MUST reject the write with status `failed` and reason `excerpt_mismatch`. The store compares bytes only. It does not parse the parent payload.

**BUN-EXC-4.** The store checks BUN-EXC-3 after the payload bytes step of STS-MAL-3. If the store does not have the bytes of the parent payload, the result is status `not_found` and reason `payload_missing`, and the store does not keep the excerpt, except for a deferred import check (BUN-IMP-9).

### Removal from a device store

**BUN-RMV-1.** (withdrawn) BUN-RMV-4 replaces this clause. It adds the retained roots of the local output catalog.

**BUN-RMV-2.** `gc_collect` on a device store applies LIF-GC-4 to LIF-GC-7 to the objects and the bytes that the device store keeps. A value of `roots` MUST be an object that the device store keeps. If it is not, it gives the outcome of LIF-GC-4. The call MUST NOT remove or change an object, bytes or a read context of the local output store. A device store has no candidate, so the list `candidates` of the result is empty. The call MUST keep the bytes of each payload digest that an object of the local output store names. After the call, each target of an object in the local output store is in one of the two stores (BUN-IMP-8), and a lock in the local output store reads each dependency that it records.

**BUN-RMV-3.** The record of an import stays after `gc_collect` removes one of its roots. That root is not an imported root after the call (BUN-RMV-4). A later bundle update can add the removed content again (BUN-UPD-2). `remove` is not an operation of a device store (REL-RMV-1). A removal on the writer store does not reach a device store. The application imports a bundle with the new roots, and then calls `gc_collect` with these roots.

**BUN-RMV-4.** A device store MUST keep the roots of each `ok` import. An imported root is a root of such an import that the device store has. `gc_collect` on a device store (LIF-GC-1) MUST use these retained roots, and no other retained root:

1. Each value of `roots`. If the request has no `roots`, each imported root.
2. Each object that the local output store keeps, for example a lock (BUN-IMP-7). Thus each dependency that a lock records is in the retained set.
3. Each member of each open read context of the device store and of its local output store (CTX-LIF-6).
4. Each root of the active set of the device store (BUN-SET-6).
5. Each head of the local output catalog (PUB-HED-1). The receipt and the activation of the newest publication of each collection in that catalog (PUB-LOG-2). The snapshot of each unpublished candidate in that catalog (PUB-CND-3).

Thus the content of an earlier import stays until the application names the roots that it keeps and no retained root reaches that content.

### Active set

**BUN-SET-1.** A device store has no active set or one active set. An active set is a set ID and a list of roots, for example the roots of each bundle of one update. `activate_set` writes the active set, and `active_set` reads it. Only a device store supports the two operations. On a writer store and on a local output store, they MUST give status `unsupported` with one reason, `unsupported_role`. The store checks the role after the operation (STS-MAL-5) and before the request. The result has no items, and the store does not change.

**BUN-SET-2.** The request of `activate_set` has two fields. `set_id` is a string with one or more characters. `roots` is a list of one or more references. A value MUST NOT occur two times in `roots`. If the request has a different field, the result is `failed` with `unknown_field`. If a field is absent, if `roots` has no value, or if a value occurs again in `roots`, the result is `failed` with `field_count`. If `set_id` is not a string with one or more characters, or if `roots` is not a list of references, the result is `failed` with `field_type`. The store checks these in this order, as in PUB-CND-1. The result has no items, and the store does not change.

**BUN-SET-3.** If the request form is correct, the store checks each root in the order of `roots`. The first check that fails gives the outcome of the root:

1. If the store does not have the object, the outcome is `not_found` with `unknown_ref`.
2. If the object has a kind that CTX-OPN-1 does not permit for a root of `open_context`, the outcome is `unsupported` with `unsupported_target_kind`.
3. If an object of the closure of the root (KND-DEP-3) names a payload digest whose bytes a read of that object cannot use (BUN-IMP-12), the outcome is `not_found` with `payload_missing`. For example, an import withheld the bytes (BUN-IMP-9), or a deferred check still needs absent bytes (BUN-IMP-10).

If a root fails a check, the store applies rule 6 of STS-ENV-3 to the outcomes of the roots, as if each root were an item. The `refs` of each reason name the root. The result has no items, and the store and its active set do not change. Thus an application can activate a set only if a read context with its roots reads each object and the bytes of each object.

**BUN-SET-4.** If each root passes its checks, the store makes the set ID and the roots of the request the active set, in the order of `roots`. The checks and the write MUST be one transaction, so a `gc_collect` or an `import` at the same time cannot make a check incorrect. The result is `ok`, with one item for each root, in the order of `roots`. Each item has status `ok` and the field `ref`. If the active set already has the same set ID and the same roots in the same order, the store does not change.

**BUN-SET-5.** The request of `active_set` has no field. If it has a field, the result is `failed` with `unknown_field`. The result is `ok`, and it has the envelope field `set_id`: the set ID of the active set, or null if the store has no active set. The result has one item for each root of the active set, in its order, and no item if the store has no active set. Each item has status `ok` and the field `ref`. `active_set` does not change the store.

**BUN-SET-6.** Only an `ok` `activate_set` changes the active set. An `import`, a `gc_collect` and each other operation MUST NOT change it, also if they are not `ok`. Each root of the active set is a retained root of `gc_collect` on the device store (BUN-RMV-4 rule 4), so each object and the bytes of its closure stay in the store. The active set MUST stay after a restart of the application. If the application or the device stops during an `import`, the active set is the set of the last `ok` `activate_set`. The active set is not content of the store in the sense of BUN-UPD-2, and an export does not have it.

**BUN-SET-7.** The active set does not change a read context. To read the active set, the application calls `active_set`, and then `open_context` with its roots. The members of the read context do not change after a later `activate_set` (CTX-OPN-2). Thus the read context has the roots of one set, also if a different program activates a new set between the two calls.
