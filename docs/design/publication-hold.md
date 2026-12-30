# Stop a published item before its replacement

Refs #316. The maintainer selected option 3, the application stop list, on [2026-12-15](https://github.com/mohanraj00/aavanam/issues/316#issuecomment-7735195707). This note gives the comparison and the selected application protocol. The protocol changes no Aavanam clause.

A library publishes 40 fee tables. One table has an incorrect amount. Its desk lead determines at 09:10 that readers must stop using that exact revision, T1. At 11:00 the application publishes the corrected revision, T2, with the same logical ID. The other 39 tables stay the same. A replay of a context and its check from 08:00 gives the result of that earlier check.

The application owns the decision and its authority. The store keeps the exact published content and the typed references. A publication in a gated collection still needs an accepted validator decision and an activation (PUB-RCP-2, PUB-RCP-3, PUB-ACT-3). The `remove` operation applies to evidence material (REL-RMV-3).

## Limit of a reader with no connection

A device that last contacted the authority at 08:30 has the same bytes and the same local state at 10:00 in two cases: the authority stopped T1 at 09:10, or it did not stop T1. The device cannot distinguish these cases until it gets an answer from the authority. A server can apply the current list after the stop. A connected device can obtain a fresh check from the authority. An offline device can apply the stops that it knows and report the time of its last confirmed check.

An old signed Serving bundle is still valid for the roots that its statement names. The signature gives no evidence that this is the newest bundle (SGN-STM-4) or that the device has the current stop list.

## Comparison of the three options

| Topic | 1. Hold record in the store | 2. Faster replacement publication | 3. Application stop list |
|---|---|---|---|
| Authority | The application gives an approval receipt for a hold or release. A new catalog operation would check the authority for a gated collection. | The validator accepts the changed candidate under the existing publication rules. | The application authorizes stop and release events and signs the list. A later publication has its usual gate checks. |
| Read and listing | A new profile could give a typed refusal for a held item and give a refused item in a listing. | Reads and listings give the members of the pinned snapshot. They give the old amount until the new publication. | The application refuses a stopped value and reports the stopped item in a listing. |
| Search and query | A new profile would need a rule for affected candidates. The scan could fail if it cannot establish a complete result. | The operations use the pinned snapshot. A new root has the replacement value. | The application checks candidate or resource closures before use. It reports each suppression or a failure to check the complete scope. |
| Export and typed closure | A new profile would refuse an affected complete lock or bundle. | The export and lock have their existing closure rules. A replacement publication changes the closure of the new snapshot. | The application checks the full typed closure. It refuses an affected lock or export for a new action. |
| Pin and replay | The new profile would need to pin the hold sequence with the context. | CTX-OPN-2 pins the snapshot. The replay of the old context gives the old value. | The application pins the context, exact stop-list identity and confirmed time together. |
| Device with no new bundle | A separate signed hold-state transfer would be necessary. | The device has its earlier roots until it gets a new bundle or delta. | The application can send the signed list independently of the Serving bundle. |
| Cost | New store clauses, a catalog, transaction and read changes, server and device implementations, a network binding, migration and vectors. | Existing store clauses. A faster approval and publication workflow and content distribution. | Existing store clauses. Each application reader needs the same stop-list verification and use check. |

A hold-profile option would need changes to the kind and reference rules of document 02, the status and reason rules of document 03, the context rules of document 08, the lock and bundle rules of documents 10 and 11, publication authority in document 13, listing and content reads in documents 18 and 20, the device rules of document 21, layer isolation in document 23, retrieval indexes in document 24, and signed statements in document 26. It stays available as a later design if readers of different owners need one store-enforced protocol.

A faster replacement uses PUB-CND, PUB-RCP, PUB-HED, PUB-ACT and the existing context and bundle rules. It does not stop T1 during the time when a corrected revision is not yet available. The application stop list uses the current store contract.

## Selected protocol: the application stop list

### Stop and release events

The application gives each authority scope a signed list of events. Each stop event has an identity, an exact descriptor reference, a sequence number and an issue time. A release event has its own sequence and issue time and names the identity of one stop event. Each stop applies until a release of that event. For example, if two authorized stops name T1, a release of the first one leaves the second one active.

The target is the revision (IDN-CAN-2). Its logical ID is not the target. The stop of T1 therefore stays active after publication of T2. An old lock or saved result that includes T1 remains affected.

The application defines the signed form of the list, its authority scope and trust key. The list identifies its latest sequence and issue time and gives the complete active state or a complete sequence of events from a verified earlier state. The reader verifies the signature and the scope before it installs the list. It checks the sequence against the latest sequence that it has confirmed. A gap or a list that goes back to an earlier sequence cannot establish the current state. The reader requests a complete current list from the authority.

The signature proves the source and content of that list under the application's trust configuration. A valid signature on an earlier sequence does not establish currentness. Issue time is the time of the event. Confirmed time is the time at which the reader got a current answer from the authority.

### Check before use

A stop check takes the exact references that a use requires and the typed closure of those references (KND-DEP-2, KND-DEP-3). The application uses the declared references of the exact context. It intersects this closure, including its roots, with the active stop references from the verified list. The application can use an existing input lock for the declared inputs of a saved result. The check does not infer additional application dependencies from a payload or a name.

A stop on a table affects a knowledge unit, lock or retrieval index whose typed closure includes that table. A stop on a knowledge unit affects the unit and objects that require it. A direct read of a table that the stopped unit refers to has no dependency on the unit. It can pass the stop check if the table's own closure has no active stop.

The application gives these results over the existing store operations:

| Use | Application result |
|---|---|
| Exact read, including each entry of `read_many` | A reference with a stopped object in its typed closure has a stop refusal and gives no served value. Other independently checked entries can give values. The underlying store envelope stays a result of the base profile. |
| Listing, including a filtered listing | Report a stopped candidate with a stop refusal or an explicit stopped mark. The item must not disappear with no notice. A listing that could not check its full declared scope carries that limitation. |
| Text or semantic search | Check the typed closures of the candidates or matches before using the matches. Report each stopped match, or report that the search cannot establish a complete checked result when the candidate scope is incomplete. |
| Table query | Refuse a stopped resource or a resource whose typed closure has a stopped object. Give no served row value from it. Unaffected resources can give checked results. |
| Execution or build inputs | Check the complete declared input closure of the lock. A new action cannot use an affected lock. |
| Export, including a filtered or delta export | Check the full typed closure of the selected roots. A delta can omit an object already present on the device (BUN-DLT). The stop check still includes that object. Refuse an affected complete export; an export of independently checked unrelated roots can proceed. |

If the application cannot establish the required closure, it reports an unchecked result or refuses the action. It must not turn an incomplete store result into a complete stop check. The application owns each additional dependency that is outside the declared closure (LCK-CMPL-3).

### Two classes of use

The application declares the class of each use.

- **Display:** The reader applies each stop that it knows and shows the time of its last confirmed check. After a maximum age that the application sets, the result carries the mark `not checked since <date>`. If the reader has no confirmed time, its display states that the current stop state is unknown. It does not claim currentness.
- **Action:** A use that changes something needs a fresh check with the authority, for that use. The reader obtains a current answer, verifies it and checks the exact typed closure before the action. If it cannot get or verify that answer, it refuses the action. An earlier display check and a replay do not satisfy this requirement.

A check result names the context, the exact signed stop-list identity (including its authority scope and sequence) and the time of the last confirmed check. For replay, the application keeps these three inputs and uses them again. A new use has a new check. The application owns the validity and retention of the saved context and check records.

### Devices, restore and saved results

A device can obtain the list without importing a new Serving bundle. A restore can put an earlier stop list back on the device. Before it makes a claim of currentness, the reader gets a current answer from the authority. The signature of an old bundle, or of a list in a backup, is not that answer. A display with no new answer follows the Display class. A requested action with no answer is refused.

For a saved result, the application compares each newly received stop list with the exact typed input closure of that result. It can flag a result that used a stopped revision, irrespective of whether the publication head changed. This check is separate from `stale_inputs`. A stop event changes no typed closure, so `stale_inputs` correctly gives no change in the case where the stop is the only event (CHG-STL-7, #317).

## Library fee table example

| Time and use | Option 1 | Option 2 | Selected option 3 |
|---|---|---|---|
| 08:00, initial context and check | T1 gives its published amount. | Same. | Same; the saved check records context, sequence and confirmed time. |
| 09:10, the authority stops T1 | A new store hold would refuse T1 in new contexts. | T1 stays readable until the replacement publication. | The application signs a stop of T1. A reader with this list reports T1 stopped. The 39 unrelated table values remain available for checked use. |
| 10:00, device last contacted at 08:30 | An unseen hold has no effect on its local copy. | Its old bundle still contains T1. | Display applies its known stops and reports 08:30 as the last confirmed time, with the stale mark if the maximum age passed. Action refuses without a fresh answer. |
| 10:00, connected device, old bundle, new stop list | The hypothetical hold transfer could refuse T1. | The old bundle can still give T1. | Display or action sees the signed stop of T1 and gives no served value from it. A saved lock with T1 is flagged. |
| 11:00, corrected T2 published | T2 is a different revision. | A new context on the new snapshot gives T2. | A fresh use of T2 passes if its own closure has no active stop. The stop of T1 and its effect on saved results stay. |
| Replay of the 08:00 context and check | The hypothetical pinned hold state gives the 08:00 result. | The pinned snapshot gives the 08:00 result. | The saved context, stop list and confirmed time give the 08:00 result. A new action still needs a fresh check. |

For example, the application receives a second independent stop of T1 at 09:20, then a release of the first stop at 09:30. It still refuses T1 because the second stop remains active. A delta export that omits T1 because the device already has its bytes still fails the new-action check if its full closure includes T1.

The selected design is an application protocol with no store contract change. Its tests belong to the application or a later agreed protocol issue. The store continues to give its existing exact results.
