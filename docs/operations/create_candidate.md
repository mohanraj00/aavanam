# `create_candidate`

This page describes release 1.4.0. The field `expected_heads` is new in minor version 26 of the base profile. Contract: [document 13](../contracts/13-publication.md), PUB-CND-1 to PUB-CND-8.

Propose a snapshot as the next head of its collection. The application registers the validator of its policy first, with `store.accept(policy, validate)` in the Python reference.

## Request

| Field | Value |
|---|---|
| `snapshot` | A snapshot reference. |
| `checks` | A list of check references. |
| `policy` | The acceptance policy of the application. |
| `expected_head` | The current head, or null. |
| `expected_heads` | Optional. An object from the name of a different collection to its current head, or null. |

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session.

```python
request = {'snapshot': snap, 'checks': [], 'policy': 'example/review/v1', 'expected_head': None}
out = store.call('create_candidate', request)
print(out['status'], out['reasons'][0]['code'])
store.accept('example/review/v1', lambda candidate, receipt, activation: True)
out = store.call('create_candidate', request)
print(out['status'], out['items'][0]['collection'])
```

Output:

```text
unsupported unsupported_profile
ok pump-manual
```

## Result

One item with the fields `candidate` and `collection`.

## A condition on other collections

Use `expected_heads` if the decision of the validator depends on the current content of a different collection. `publish` compares each head again in the step that changes the head. If a head moved, no head changes.

The example also continues the quickstart.

```python
store.accept('example/review/v1', lambda candidate, receipt, activation: True)
request = {'snapshot': snap, 'checks': [], 'policy': 'example/review/v1', 'expected_head': None}
condition = {'part-names': None}
out = store.call('create_candidate', {**request, 'expected_heads': condition})
print(out['status'], out['items'][0]['candidate'] == store.call('create_candidate', request)['items'][0]['candidate'])
out = store.call('create_candidate', {**request, 'expected_heads': {'part-names': snap}})
print(out['status'], out['reasons'][0]['code'])
```

Output:

```text
ok False
incompatible other_head_moved
```

The condition is a part of the candidate, so a different condition gives a different candidate. The validator of such a candidate must give the heads that it read. See [`publish`](publish.md).

## Typed reasons

- `unsupported_profile`: The application did not register a validator for the policy.
- `head_moved`: `expected_head` is not the current head.
- `other_head_moved`: A head of `expected_heads` is not the current head of its collection.
- `check_outside_snapshot`: The subject of a check is not in the closure of the snapshot.
- `unknown_ref`: The snapshot is not in the store.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
