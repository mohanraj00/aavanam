# `activate_set`

This page describes release 0.6.0. The operation is new after that release, in minor version 17 of the base profile. Contract: [document 11](../contracts/11-bundles-and-closure.md), BUN-SET-1 to BUN-SET-4 and BUN-SET-6; [document 21](../contracts/21-device-stores.md), DEV-SET-1 to DEV-SET-3.

Record a set of imported roots as the active set of a device store. The application reads the active set with [`active_set`](active_set.md) after a restart.

## Request

| Field | Value |
|---|---|
| `set_id` | The ID of the set, a string with 1 or more characters. |
| `roots` | A list of 1 or more references with no duplicate. Each root is a root kind of `open_context` (CTX-OPN-1), and the device store has its closure and its payload bytes. |

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session.

```python
bundle = store.call('export', {'context': agent, 'roots': [snap]})['bundle']
device = Store(role='device')
device.call('import', {'bundle': bundle})
out = device.call('activate_set', {'set_id': 'night-1', 'roots': [snap]})
print(out['status'], out['items'][0]['ref'] == snap)
print(store.call('activate_set', {'set_id': 'night-1', 'roots': [snap]})['reasons'][0]['code'])
```

Output:

```text
ok True
unsupported_role
```

## Result

One item for each root, with the field `ref`. If the set ID and the roots are the same as the active set, the call writes nothing.

## Typed reasons

- `unsupported_role`: The store is a writer store or a local output store.
- `unknown_ref`: The device store does not have a root.
- `unsupported_target_kind`: A root is not a root kind of `open_context`.
- `payload_missing`: The device store does not have the payload bytes of a member of the closure of a root.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
