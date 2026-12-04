# `stale_inputs`

This page describes release 1.1.0. The operation is new in minor version 23 of the base profile. Contract: [document 12](../contracts/12-change-and-impact.md), CHG-STL-1 to CHG-STL-7.

Compare the covered closure of a lock with a read context, for example the context of a later snapshot.

## Request

| Field | Value |
|---|---|
| `context` | The identity of the context. |
| `lock` | The reference of an `execution-lock` or a `build-lock`. |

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

## Typed reasons

- `unknown_ref`: The lock is not in the store. On a device, send the call to the local output store, which has the lock.
- `unsupported_target_kind`: The reference is not a lock.
- `not_in_context`: A root of the lock has no counterpart in the context.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
