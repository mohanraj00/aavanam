# Filter metadata

State: normative. Prefix: `FMD`. Profile: `aavanam/filter-metadata/v1`.

## Scope

This document defines the filter metadata profile `aavanam/filter-metadata/v1`. A store declares this profile separately from the base profile (FMD-PRF-1).

A filtered export writes the closure of the matched units (BUN-FLT-3). An overlay refers to its subject (BND-OVL-1), so the closure of a unit does not have the overlays about that unit. Thus a device store with a filtered bundle of the base profile cannot filter its units again (DSC-FLT-9). With this profile, a filtered export can also write one OverlaySet with the overlays that give the filter values of the matched units. A read context can have such an OverlaySet as a root. A device store can then filter the units of the bundle again.

The profile adds no kind, no descriptor field, no reason and no operation.

## Topics

| Topic | Subject |
|---|---|
| `PRF` | The profile |
| `ROT` | An OverlaySet as a root of a read context |
| `EXP` | The export option for the filter metadata |
| `KEY` | One metadata key from two or more OverlaySets |
| `CLS` | The bundle and the read contexts on the device store |
| `DEV` | Device stores and local output stores |

## Clauses

### The profile

**FMD-PRF-1.** This document specifies the profile `aavanam/filter-metadata/v1`. A store declares it separately from the base profile. The clauses of this document apply only to a store that declares the profile. A sentence of a different document that names a clause of this document applies only to such a store. A store that does not declare it stays a store of the base profile. For such a store, a root of kind `overlay-set` of `open_context` or of `activate_set` gives status `unsupported` and reason `unsupported_target_kind` (CTX-OPN-1, BUN-SET-3). The field `with_filter_metadata` of an `export` request gives status `failed` and reason `field_type`, as each other field that BUN-EXP-1 does not name.

**FMD-PRF-2.** The profile adds no kind, no descriptor field, no reason, no operation, no capability and no bundle field. It adds one root kind of a read context (FMD-ROT-1) and one request field of `export` (FMD-EXP-1). Thus the profile does not change a stored form. A store can declare the profile over the data that it wrote before, with no migration (MIG-VER-1). A bundle of an export with the option is a bundle of BUN-MAN-1, so a store of the base profile can import it.

**FMD-PRF-3.** The profile has a minor version, as the base profile has (SPEC.md, "Profiles and versions"). The profile is at minor version 0, the first version.

### An OverlaySet as a root

**FMD-ROT-1.** A root of `open_context` can have kind `overlay-set` (CTX-OPN-1). The read context then contains the closure of the OverlaySet (CTX-OPN-2): the OverlaySet, its members and the closure of the subject of each member (KND-DEP-3, BND-OVL-1). Each member applies in the context (BND-OVL-2). An OverlaySet root is not a snapshot root. It does not take part in CTX-CMP-1 or in the skew check (CTX-SKW-2). An OverlaySet that is a member can be a root of an `export` (BUN-EXP-1). A root of `activate_set` can also have kind `overlay-set`, because the roots of `activate_set` have the kinds of the roots of `open_context` (BUN-SET-3).

### The export option

**FMD-EXP-1.** The request of `export` can have the field `with_filter_metadata`, a boolean. The store checks it with the form of the request (BUN-FLT-1). A value that is not a boolean gives status `failed` and reason `field_type`. The value `true` in a request with no `filter` gives status `failed` and reason `field_count`. In these cases, the result has no items and no `bundle`. The value `false` gives the same result as a request with no `with_filter_metadata`.

**FMD-EXP-2.** If the request has `with_filter_metadata` `true` and no rule of BUN-FLT-2 applies, the store makes one OverlaySet M. The filter keys are the keys of `equals` and of `contains_any`, and the `lower` and the `upper` of each value of `ranges` (DSC-FLT-8). The members of M are each overlay of the read context of the request that has these properties:

1. Its subject is a candidate that matches the filter (BUN-FLT-3 rule 1).
2. Its `values` has one or more filter keys.

Thus M has each candidate of BND-OVL-3 for each matched unit and each filter key. This includes a candidate with a `precedence` value that the filter does not list. M has the `descriptor_profile` `aavanam/base/v1`, the kind `overlay-set` and the field `members`, and no other field. The export does not write M to the store. A store can find M in the bundle.

**FMD-EXP-3.** If the request has `with_filter_metadata` `true`, the store applies BUN-FLT-3 with these changes:

1. The `roots` of the bundle are the candidates that match the filter and M, in ascending string order.
2. The `descriptors`, the `payloads` and the `withheld` of the bundle are those of BUN-EXP-2, BUN-RED-5 and BUN-RED-7 for the closure of these roots. This closure has M, its members and the closure of each matched unit. The subject of each member of M is a matched unit. Thus the objects of kind `knowledge-unit` in the bundle are still the matched units.
3. The item of M and the item of each member of M have `matched` `false`. The item of M has `redistribution` `no_payload` and `withheld` `false`, because M has no payload (BUN-RED-2).

The `filter` of the bundle is the `filter` of the request (BUN-FLT-4). The bundle has no record of the option. For BUN-FLT-5 rule 1, the `roots` of the bundle are the `ref` values of the listing and M. A request with `base_context` gives a delta bundle of these roots (BUN-DLT-2).

**FMD-EXP-4.** A change of the `values` of an overlay gives a different revision (IDN-CAN-2). Thus M has each member as the store has it, and a member of M can have keys in `values` that are not filter keys. The store does not leave out such a key. The profile gives no rule about the values of these keys on a device store. A read of such a key on the device store can give a different result than on the writer store.

### One key from two or more OverlaySets

**FMD-KEY-1.** A read context can have two or more OverlaySets, for example the OverlaySet roots of two bundles. For one subject and one metadata key, the candidates are the overlays in the read context that have that subject and key (BND-OVL-3). An overlay in two OverlaySets is one candidate. An OverlaySet gives no tier and no order to its members. Only the `precedence` of the request gives an order. Thus two overlays with different values for one key give status `ambiguous` and reason `overlay_conflict`, unless the `precedence` of the filter keeps only one value.

### The bundle and the read contexts on the device store

**FMD-CLS-1.** This clause replaces BUN-CLS-3 for a bundle B of FMD-EXP-3. The writer store does not have M (FMD-EXP-2). A device store has an `ok` import of B. A read context on the device store has the roots of B and the `capabilities` of the read context of the export. The store applies these rules:

1. A `list_items` request with the `kinds` value `knowledge-unit` and a filter whose keys are filter keys of the export (FMD-EXP-2) gives, for each matched unit, the same status, reasons and fields as the same request in the read context of the export. The candidates of each filter key of a matched unit are the same in the two contexts.
2. The same applies to a filtered `export` with such a filter (BUN-FLT-5).
3. For other requests, BUN-CLS-3 applies with a read context on the writer store that has the roots of B. The application can make this context after a `put` of the descriptor of M from the bundle.

FMD-EXP-4 limits rule 1 and rule 2 to the filter keys of the export.

### Device stores and local output stores

**FMD-DEV-1.** A device store and a local output store can declare the profile. A device store that does not declare it imports a bundle of FMD-EXP-3, because `import` has no check for a kind (BUN-CLS-5). An `open_context` with M as a root then gives status `unsupported` and reason `unsupported_target_kind` (FMD-PRF-1). A read context with only the matched units as roots does not have the members of M (BUN-CLS-2).

**FMD-DEV-2.** A signed root statement names the roots of its bundle (SGN-STM-2). Thus the statement of a bundle of FMD-EXP-3 names M. The application makes and signs the statement after the export, as for each other bundle (SGN-STM-3). The signed set of the bundle has M, its members and the closure of the subject of each member, because the members and the subjects are reached through typed references (SGN-IMP-4). The profile changes no rule of document 26. A store that declares the profile `aavanam/signed-bundle/v1` and not this profile imports such a bundle with the checks of document 26 (FMD-DEV-1).
