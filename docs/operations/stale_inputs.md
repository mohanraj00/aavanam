# `stale_inputs`

This page describes release 1.1.0. The operation is new in minor version 23 of the base profile. Contract: [document 12](../contracts/12-change-and-impact.md), CHG-STL-1 to CHG-STL-8. For a store with layers, [document 23](../contracts/23-layers.md), LYR-ISO-5 and LYR-ISO-6, also applies. These two clauses are not in a release yet.

Compare the covered closure of a lock with a read context, for example the context of a later snapshot. For many locks, use [`stale_inputs_many`](stale_inputs_many.md).

## Request

| Field | Value |
|---|---|
| `context` | The identity of the context. |
| `lock` | The reference of an `execution-lock` or a `build-lock`. |
| `max_refs` | Optional. An integer from 1 to 10000. The default is 10000. The largest count of references in the result. |

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session.

```python
lock = store.call('build_inputs', {'context': script, 'inputs': [bindings], 'consumer': 'example/emitter',
                                   'completeness': 'aavanam/closure-only/v1'})['lock']
out = store.call('stale_inputs', {'context': script, 'lock': lock})
print(out['status'], out['items'])
```

Output:

```text
ok []
```

## Result

One item for each difference, in reference order, with the fields `ref`, `kind` and `change`:

- `revised`: the context has a different revision with the same kind and logical ID. The field `revisions` has these revisions.
- `removed`: the object is not in the closure in the context.
- `added`: the object is new in the closure in the context.

No items states only that the covered closure did not change. It does not state that a derived output is correct.

The count of the result is the number of items plus the number of entries in each `revisions` list. If the count is more than `max_refs`, the result has no items (CHG-STL-8).

## Typed reasons

- `unknown_ref`: The lock is not in the store. On a device, send the call to the local output store, which has the lock. With the layer profile, the lock can also have an input that only a layer of a different scope reaches. The result does not tell which of these causes applies (LYR-ISO-5).
- `unsupported_target_kind`: The reference is not a lock.
- `not_in_context`: A root of the lock has no counterpart in the context. A layered context gives `unknown_ref` for the lock in its place.
- `incomplete_result`: The result has more references than `max_refs`. The store gives no part of the items.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
