# Stop a published item before its replacement

Refs #316. Design choice for milestone v1.4. The owner must select an option. This note gives proposed behavior and cost. The existing clauses stay in effect until the owner selects a change and its specification PR merges.

## Required result

A library publishes 40 fee tables. Its desk lead determines that one published table has a wrong amount. At 09:10 the application stops that exact revision. At 11:00 it publishes the corrected table with the same logical ID. A new live read must identify the stopped item and must give no value from it. The 39 other tables remain the same. A replay of the context that the application opened at 08:00 has its 08:00 result.

The application owns the decision, the authorization of its desk lead and its acceptance policy. Aavanam stores the exact records and reports their declared effects. Access control is outside the store contract.

Today PUB-ACT-3 prevents the removal of a member in a gated collection. PUB-RCP-2 and PUB-RCP-3 require a validator decision and an atomic head check. REL-RMV-3 applies to source, reading, excerpt and evidence material. CTX-OPN-2 pins the roots of a context. BUN-EXP-2 gives the full declared closure of an export. A device imports content under BUN-IMP-6, and signed statements bind bundle roots under SGN-STM-2.

## Option A. Hold and release records in the catalog

Add an optional profile for holds. The application supplies a hold record with a typed subject reference, its collection, an expected head, an expected hold sequence and the reference of its authorization receipt. The store checks the subject and records an accepted hold in one atomic step. A release record names the hold record it releases. Both are immutable. A retry of one record gives its earlier disposition. A release of an already released hold has no new effect.

The subject is one exact published revision. The application can choose to hold a different revision with a second record. A replacement revision is a new object. An accepted hold on its earlier revision continues to apply to that revision. A publication has its existing checks.

### Decision and authority

The application registers a hold validator and a release validator before a write. A gated collection needs an accepted decision from these validators, as a publication needs its acceptance policy. The application can have its desk lead approve a hold and a different person approve a release. The store does not interpret the receipt payload or decide whether the amount is wrong.

The store compares the current head and the current hold sequence again in the transaction after a validator accepts. Two competing operations that expect the same earlier sequence cannot both make a different new sequence. A timed-out validator has no decision. A refusal does not change the head or the hold sequence.

### Reads and closure

The proposed profile adds closed reasons `item_held` and `dependency_held`, with status `failed`. The hold check uses the exact subject reference and the typed closure of a candidate. The store does not infer a dependency from a name or a payload.

| Operation | Result in a live context with a hold |
|---|---|
| `get`, `read`, `read_many` | A stopped member gives a refused item with `item_held`. A member whose required typed closure contains a stopped member gives `dependency_held`. A different member can still give an `ok` item. |
| `list_items` | A held candidate, or a candidate that needs a held member, gives a refused item. It stays in the result order and page. The filter cannot make it disappear before the hold check. With other successful items the envelope has the status `partial`. |
| `search_text`, `semantic_search` | If the declared candidate scope uses a held item, the query gives a whole-operation failure with a hold reason. The store cannot establish the text matches or vector scores for the full scope. A query with a declared scope that excludes each affected item keeps its existing result. |
| `query_data` | Each affected resource gives a refused item with no rows. Other named resources can give their rows under the existing result-status rules. |
| `build_inputs`, `execution_inputs` | If any object of the declared closure is held, the operation refuses the complete lock. The store writes no lock. |
| `export` | If any member of the selected declared closure is held, the operation refuses the complete bundle. If a filter must inspect a held candidate to select roots, the operation also refuses. An export of explicitly unrelated roots keeps the full closure rule. |

The check happens after context membership and before the operation can give a value. The store uses only the pinned hold records. The reason of a failed item names the requested or affected member already in the context. It does not name an object of a different layer or scope (LYR-ISO-1, LYR-ISO-2). A reference outside a layered context still gives `unknown_ref`.

The explicit refusal in a listing avoids a complete-looking listing with a missing member. A broad search that includes a held candidate loses availability until the application narrows its declared scope or publishes a replacement. This is a cost of the option.

### Pin and replay

A context pins the hold state with its roots, by the exact hold sequence and its digest. An open on the current head reads the head and the hold sequence in one consistent operation. The sequence does not change for an open context. The store retains the hold records that it needs for replay while that context remains valid.

A new live context uses the current hold state, also if the requested exact root is an earlier snapshot. A replay uses an already pinned context or an explicitly declared replay mode with its old hold-state identity. The application selects the permitted use of a replay. The result states the pinned state so that the consumer can cite it.

### Device and old statements

The device needs the hold state with no new content bundle. Add a small signed hold-state transfer to the optional profile. It names the trust scope, the applicable collections, the sequence, the exact hold and release records and the digest of the preceding state. The application supplies the authority key. A device checks the signature, the scope, the sequence and the complete state before it makes the state current.

An old bundle statement remains valid for the exact roots it signs. Its signature gives no evidence of the newest hold state. A device that received the new hold state refuses the affected live read even with the old bundle. A device that cannot obtain current hold state can give a result in an explicitly pinned replay context. An application that needs a live result compares the state with its declared freshness requirement and refuses a live context when the requirement is not met. A device disconnected before 09:10 cannot learn the 09:10 hold.

A change of signed hold-state transfer needs its own device spec, vectors and implementation. It must agree with the signed-set sequence work of #329.

### Example and cost

At 09:10 the validator accepts a hold of the exact fee table T1. A read of T1 in a new live context gives `failed` with `item_held`. A listing of the 40 tables has 39 `ok` items and one refused item. A new lock that includes T1 fails before it writes a lock. At 11:00 the application publishes T2 with the same logical ID. A new live context reads T2 with `ok`. The 08:00 context keeps the pre-hold state and gives T1.

This option adds a catalog, atomic revision and sequence checks, a closing status rule for each affected operation, typed closure checks, a context pin and a device transfer. It needs migration and tests for old contexts, concurrent hold and publication, validator refusal, layer isolation, all operation families and old signed statements. It also adds work to a read. Measure that work before choosing a cache.

The clauses that need work are KND-REF and KND-DEP for the typed records, STS-RSN and STS-ENV for the reasons, PUB-RCP/PUB-HED/PUB-ACT for the separate catalog and authority, CTX-VIW/CTX-OPN for the pin, DSC-LST/DSC-FLT, CRD-READ/CRD-MANY/CRD-TXT, the query and index clauses, LCK-EXE/LCK-BLD, BUN-EXP/BUN-FLT, the device clauses of document 21, LYR-ISO and the signed statement clauses of document 26. A change to a clause meaning needs a new clause ID under SPEC.md.

## Option B. Faster replacement publication

Keep publication as the sole state change for served content. The application prepares a small temporary replacement revision with the same kind and logical ID as the wrong item. Its declared meaning is that a corrected value is pending. A dedicated acceptance policy can process this revision with fewer application checks. The store still requires a valid candidate, lock, receipt, activation, expected head and validator decision for a gated collection. It has no fast path that avoids the gate.

A temporary replacement that is merely a valid opaque descriptor gives `ok` under the current read clauses. A store-enforced stop needs a small replacement marker profile. The marker applies only to the revision of an item and has no usable value. Define one proposed closed reason, `replacement_pending`. A new `read`, `read_many` or query of it gives `failed`. A listing names it as a refused item. A search whose declared scope includes it gives a whole-operation refusal. A typed closure that includes the placeholder cannot supply a complete lock or export. The profile must make these effects explicit. It must not represent an unavailable table as a table with zero rows.

The publication writes an ordinary new snapshot. CTX-OPN-2 pins the replacement snapshot in new contexts. An existing context pins the earlier snapshot and keeps its earlier result. A new context on an explicitly named earlier root also gives that root's existing result. An application that needs a live result must open on the current head.

A device obtains the replacement with a new bundle or a delta bundle. A device that receives no bundle has its earlier exact roots and continues to read their current local state. An old signed statement remains valid for those roots. A separate application notice could stop use before the device import, with the same limitations as option C.

In the example, the application needs an approved temporary revision ready to publish by 09:10. It publishes T-pending and the reader gets a typed refusal for it. It publishes T2 at 11:00. The 39 other tables and the 08:00 context are unchanged. If the temporary publication does not finish until 09:20, the store serves T1 until 09:20. A device that has only the 08:00 bundle can still give T1.

This option keeps the catalog and context layout of the current store. It adds the replacement marker semantics to the kind or profile, the closed reason, the read, listing, query, search, lock and export checks, and a prepared application workflow. It requires a publication and bundle distribution for each stop and each replacement. The applicable clauses are PUB-CND, PUB-RCP, PUB-HED, PUB-ACT, CTX-OPN, STS-RSN, the kind table, DSC-LST/DSC-FLT, CRD-READ/CRD-MANY/CRD-TXT, the query and index clauses, LCK-EXE/LCK-BLD, BUN-EXP/BUN-FLT and the existing device import and signed-bundle rules.

## Option C. An application stop list

Keep the store contracts. The application keeps a versioned and signed stop list keyed by exact reference and scope. Its authorization workflow decides which item is stopped and when a new revision clears the stop.

The application opens a live context on the current head and checks the latest applicable stop state. It records the stop-list revision and the exact store context identity together. It verifies each affected reference and the declared closure before it uses a value, sends a complete lock to an executor, or sends a bundle. It gives an application result that reports the stopped item expressly. A listing must report an omitted or refused candidate. A search that cannot check each candidate must give an incomplete application result. An exact read or query of a stopped item gives an application refusal with no value. The application can restrict export to unrelated roots or refuse the complete export.

The store continues to give the results of its current clauses. A reader that uses the store directly and does not have this application layer can still use the wrong item. The pattern must cover every reader, including device readers and background jobs, for the application's live-result claim.

The application pins the signed stop-list revision with the context for replay. A device can receive the list independently of a bundle. An earlier bundle statement stays valid for the exact roots it signs. The device application checks the current stop list for a live result and records its version. If the device is offline and cannot establish the required freshness, the application must refuse the live result under its own policy.

In the example, at 09:10 the application adds T1 to the stop list. Its managed reader gives a typed application refusal on T1. It can read the other 39 tables. At 11:00 the application uses the published T2 and the new stop-list revision. An 08:00 replay uses the earlier stop-list revision. A base-store client that does not use the list can still read T1.

This option changes no normative store clause. It needs a documented application pattern and host conformance tests for each path. The application owns the extra state, signature and freshness policy, the mapping to typed refusals and the list transfer. The cost of adoption applies to each reader.

## Choice

Select option A if the store must enforce a stop of an exact revision before an approved replacement exists, with a separate device state transfer. It has the greatest store change and needs a separate server issue and device issue.

Option B uses a normal publication and is suitable when the application can prepare and approve a temporary replacement promptly. Its device readers need delivery of the new content. A marker that causes a store refusal still needs a specification change and separate server and device work.

Option C uses the existing base profile. It is suitable when the application controls each reader and accepts the duty to enforce the stop list for each live result.

The owner decision is pending. No implementation, deletion or outward notice is authorized by this note.
