# Change and impact

State: normative. Prefix: `CHG`. Profile: `aavanam/base/v1`.

## Scope

This document defines comparison of two contexts, change reports scoped to a selector, and declared and inferred dependents. A source change is not a claim that content is false.

## Topics

| Topic | Subject |
|---|---|
| `CMP` | Context comparison |
| `SEL` | Selector-scoped change reports |
| `IMP` | Declared and inferred dependents |
| `STL` | Stale derived inputs |

## Clauses

The topic `CMP` has no clauses yet.

### Selector-scoped change reports

**CHG-SEL-1.** The request of `compare` has the fields `context` (CTX-OPN-3), `before` and `after`, two references, and `selector`, a selector (REL-SEL-1). The result has one item. If `before` or `after` is not in the store, the item has status `not_found` and reason `unknown_ref`. If it is in the store but not in the read context, the item has status `not_found` and reason `not_in_context`. STS-ENV-3 gives the envelope status.

**CHG-SEL-2.** If both references are in the read context, the store applies the selector to `before` and to `after` (REL-SEL-2 to REL-SEL-4, ADP-SEL-4). If it can apply the selector to both, the item has status `ok` and the field `change`. The value is `unchanged` if the two selected byte sequences are equal, and `changed` if they are not.

**CHG-SEL-3.** If the store cannot apply the selector to a target, the item has the status and reason of that outcome. If the outcomes of `before` and `after` have different statuses, the item has the first status in the order of rule 6 of STS-ENV-3, with the reasons of that status. The store MUST NOT report `unchanged` for a selector that it did not apply.

**CHG-SEL-4.** `change` describes the selected bytes only. `unchanged` does not state that the content is true, and `changed` does not state that it is false.

### Declared and inferred dependents

**CHG-IMP-1.** The request of `impact` has the fields `context` (CTX-OPN-3) and `changed`, a list of one or more references. It can also have the fields `dependents`, a string with the default `declared`, and `limit`, an integer of 1 or more. The store checks the request in this order:

1. If a request field does not agree with this clause, the result has status `failed` and reason `field_type`.
2. If `dependents` is not `declared`, the result has status `unsupported` and reason `unsupported_dependents`. The base profile has no inferred dependents.

In these two cases, the result has no items (STS-ENV-3 rule 1).

**CHG-IMP-2.** If a reference of `changed` is not in the store or not in the read context, the result has one item for each such reference, in the order of `changed`, and no other item. QRY-GET-2 gives the status and reason of each item. Each item has the field `ref`. STS-ENV-3 gives the envelope status.

**CHG-IMP-3.** A dependent is an object of the read context that is not in `changed` and whose closure (KND-DEP-3) contains a reference of `changed`. Only the typed reference fields give the closure. The store MUST NOT get a dependent from a payload, from a `json` value or from `ext`, and MUST NOT infer one (BND-RUL-4). A record refers to its subject (KND-REF-6). Thus a record in the read context about a changed object is a dependent.

**CHG-IMP-4.** If each reference of `changed` is in the read context, the result has one item for each dependent. Each item has status `ok` and the fields `ref`, `kind` and `distance`. `distance` is the smallest number of reference steps from the dependent to a reference of `changed`. The order of the items is the distance, smallest first, then the reference, in ascending string order. If the request has `limit` and more dependents than `limit`, the result has the first `limit` items, and a declared bound stopped the operation (STS-ENV-3 rule 2).

**CHG-IMP-5.** An impact item states only that the closure of the dependent contains a changed object. It does not state that the dependent is false or stale (CHG-SEL-4). The store does not report an object outside the read context. An empty item list does not state that no dependent exists outside the read context.

### Stale derived inputs

**CHG-STL-1.** The request of `stale_inputs` has the fields `context` (CTX-OPN-3) and `lock`, one reference. It can also have the field `max_refs`, an integer from 1 to 10000. The default is 10000. It has no other field. If a field does not agree with this clause, the result has status `failed` and reason `field_type`. The operation is in the base profile from minor version 23.

**CHG-STL-2.** If the form is correct, the store checks the read context (CTX-OPN-3, CTX-LIF-2). Then it checks the lock in this order, and stops at the first check that fails:

1. If `lock` is not in the store, the result has status `not_found` and reason `unknown_ref`.
2. If the kind of `lock` is not `execution-lock` or `build-lock`, the result has status `unsupported` and reason `unsupported_target_kind`.

In these cases, the result has one reason, its `refs` name the lock, and the result has no items. The lock does not have to be a member of the read context. A lock is not in the closure of a snapshot, so a later read context does not usually have it. A device store writes a lock to its local output store (BUN-IMP-7). The objects of a local output store include the objects of its device store (BUN-IMP-8). Thus a consumer on a device sends `stale_inputs` to the local output store, with a read context of that store.

**CHG-STL-3.** The roots of a lock are its `binding_set` and each value of its `context_inputs` for an `execution-lock`, and each value of its `inputs` for a `build-lock`. The covered closure of the lock is the closure of its roots (KND-DEP-3). It is the set of LCK-EXE-5 and LCK-BLD-3. It includes an object that a later `remove` removed (REL-RMV-8). The fields `requires`, `view` and `indexes` of the lock are not roots (LYR-LCK-2).

**CHG-STL-4.** The counterparts of an object X in the read context are these objects:

1. If X is a member of the read context (CTX-OPN-2, LYR-PRE-2), X only.
2. If X is not a member and X has a `logical_id`, each member with the kind and the `logical_id` of X. This set can be empty.
3. If X is not a member and X has no `logical_id`, no object.

The store compares logical IDs as exact strings (IDN-LOG-1). It does not select one counterpart (IDN-LOG-3). The store does not keep the descriptor of a removed object (REL-RMV-7), so a removed object has no `logical_id` for this rule. If a root of the lock has no counterpart, the result has status `not_found` with reason `not_in_context`, and no items. The result has one reason for each such root, in ascending string order of the roots, and the `refs` of the reason name the root.

For a store that declares the profile `aavanam/layer/v1`, LYR-ISO-5 can give an outcome before this clause. In a layered context, a root with no counterpart then gives `unknown_ref`, and not `not_in_context`.

**CHG-STL-5.** The current closure of the lock is the smallest set C with these properties:

1. Each counterpart of each root of the lock is in C.
2. For each object Y in C, and for each target T of a typed reference field of Y (KND-DEP-2), each counterpart of T is in C.
3. If a target T of rule 2 is not a member and has no counterpart, T is not in C. Each target of T is then also a target of Y for rule 2.

In a read context with no layer, C is the part of the read context that the counterparts of the roots reach. Rule 3 follows the kept references of a removed object (REL-RMV-8). In a layered context, a base member that a layer member replaces gives that layer member (LYR-PRE-2).

**CHG-STL-6.** If no outcome of CHG-STL-1, CHG-STL-2 or CHG-STL-4 applies, the result has status `ok`. It has one item for each difference between the covered closure L of the lock and the current closure C, and no other item:

1. An object X of L that is not in C, if C has one or more objects with the kind and the `logical_id` of X. The item has the field `change` with the value `revised`, and the field `revisions`, a list of these objects of C, in ascending string order.
2. An object X of L that is not in C, if no item of rule 1 applies to X. The item has the field `change` with the value `removed`.
3. An object Y of C that is not in L, if Y is not in the `revisions` of an item of rule 1. The item has the field `change` with the value `added`.

Each item has status `ok` and the fields `ref`, `kind` and `change`. `ref` is X or Y. The `kind` of a removed object is the `kind` of its removal record (REL-RMV-5). The order of the items is `ref`, in ascending string order. An object in both L and C gives no item. CHG-STL-8 limits the size of this result.

**CHG-STL-7.** A result with status `ok` and no items states only that the covered closure of the lock is the same in the read context. It does not state that a derived output of the lock is correct or current (CHG-SEL-4, CHG-IMP-5, LCK-CMPL-3). `revised` states only that C has a different revision with the same kind and logical ID. It does not state that one revision is later than the other (IDN-LOG-3). The store does not read or run a payload to make the result, and the store does not change. A device store and a writer store give the same result for the same lock and a read context with the same members (BUN-CLS-3).

**CHG-STL-8.** The count of the result of CHG-STL-6 is the number of its items plus the number of the entries of each `revisions` list. If the count is more than `max_refs` (CHG-STL-1), a declared bound stopped the operation. The operation does not permit `partial`, so the result has status `failed` and reason `incomplete_result`, with no items (STS-ENV-3 rule 3). The store does not give a part of the items, because a part of the list can look like a full list (CHG-STL-7). The default makes sure that each result has a bound, also for a request with no `max_refs`.
