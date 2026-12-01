# `active_set`

This page describes release 0.6.0. The operation is new after that release, in minor version 17 of the base profile. Contract: [document 11](../contracts/11-bundles-and-closure.md), BUN-SET-1, BUN-SET-5 and BUN-SET-7.

Read the active set of a device store. Then open a read context on its roots.

## Request

The request is an empty object.

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session.

```python
device = Store(role='device')
print(device.call('active_set', {})['set_id'])
device.call('import', {'bundle': store.call('export', {'context': agent, 'roots': [snap]})['bundle']})
device.call('activate_set', {'set_id': 'night-1', 'roots': [snap]})
out = device.call('active_set', {})
ctx = device.call('open_context', {'roots': [i['ref'] for i in out['items']]})['context']
print(out['status'], out['set_id'], device.call('read', {'context': ctx, 'ref': manual})['status'])
```

Output:

```text
None
ok night-1 ok
```

## Result

The envelope field `set_id`, and one item for each root, with the field `ref`. If the store has no active set, `set_id` is null and the result has no items.

## Typed reasons

- `unsupported_role`: The store is a writer store or a local output store.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
