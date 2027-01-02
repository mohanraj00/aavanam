# `stale_inputs_many`

This page describes release 1.4.0. That release does not have the operation. It is new in minor version 28 of the base profile. Contract: [document 12](../contracts/12-change-and-impact.md), CHG-BAT-1 to CHG-BAT-5.

Compare the covered closures of many locks with one read context. For one lock, use [`stale_inputs`](stale_inputs.md).

## Request

| Field | Value |
|---|---|
| `context` | The identity of the context. |
| `locks` | A list of 1 to 1000 references. Each one names an `execution-lock` or a `build-lock`. A reference can occur more than one time. |
| `max_refs` | Optional. An integer from 1 to 10000. The default is 10000. The largest count of references for one lock. |
| `max_total_refs` | Optional. An integer from 1 to 100000. The default is 100000. The largest count of references in the full result. |

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session.

```python
lock = store.call('build_inputs', {'context': script, 'inputs': [bindings], 'consumer': 'example/emitter',
                                   'completeness': 'aavanam/closure-only/v1'})['lock']
absent = 'sha256:' + '0' * 64
out = store.call('stale_inputs_many', {'context': script, 'locks': [lock, absent]})
print(out['status'], out['reasons'][0]['code'])
for item in out['items']:
    print(item['status'], item['closure'] if item['status'] == 'ok' else item['reasons'][0]['code'])
```

Output:

```text
partial items_not_ok
ok unchanged
not_found unknown_ref
```

## Result

One item for each entry of `locks`, in the order of the request. The status and the reasons of an item are those of [`stale_inputs`](stale_inputs.md) for the same lock. An `ok` item has these fields:

- `ref`: the lock.
- `closure`: `unchanged` or `changed`.
- `differences`: the changes of the lock. An entry has the fields `ref`, `kind`, `change` and `revisions` of an item of `stale_inputs`.

The status is `partial` if some items are `ok` and some are not. Read the status of each item. An item that is not `ok` is not `unchanged`: the store did not compare the lock, or it does not give the differences.

`unchanged` states only that the covered closure of the lock did not change. It does not state that a saved result is correct.

## More locks than one request permits

Send the locks in more than one request, with the same `context`. A later publication does not change the context, so each part has the same comparison. Do not open a new context between two parts.

## New content

A new object can apply to a saved result and be outside the closure of its lock. For example, a library adds a fee table for a new type of loan. No lock of an earlier plan names the table, so each of these locks stays `unchanged`. The same is true for an object that stays the same but now applies to more cases. To find such content:

1. Call [`snapshot_changes`](snapshot_changes.md) for the two snapshots. It gives the added and the changed objects.
2. Call [`list_items`](list_items.md) with a filter in the new context. It gives the objects that the application can apply to the saved result.

The application decides if an object applies to a saved result.

## Limits

- 1000 entries in `locks`.
- `max_total_refs` for the sum of the counts of the items. The count of an `ok` item is the number of its differences plus the number of entries in each `revisions` list. The count of an item that is not `ok` is the number of references in its reasons. A lock that occurs two times counts two times.

A request above a limit gives `failed` with no items. Send two or more smaller requests. The store has no limit for the time of a direct call. The network read binding stops a call at its deadline (NET-LIM-2), and a server can declare a limit for the size of each result (NET-LIM-3).

## Typed reasons

- `incomplete_result`: With no items, the request is above a limit. In an item, the lock has more references than `max_refs`.
- `unknown_ref`, `unsupported_target_kind` and `not_in_context`: These are the reasons of an item, as in [`stale_inputs`](stale_inputs.md#typed-reasons).

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
