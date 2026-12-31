# `publish`

This page describes release 1.4.0. Contract: [document 13](../contracts/13-publication.md), PUB-HED-2, PUB-HED-7, PUB-RCP-1, PUB-RCP-5.

Make a candidate the head of its collection. The validator of the application decides if it accepts the receipt.

## Request

| Field | Value |
|---|---|
| `candidate` | A candidate reference. |
| `receipt` | A `receipt` reference. |
| `activation` | Optional. An activation, for a gated collection. |

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session.

```python
store.accept('example/review/v1', lambda candidate, receipt, activation: True)
cand = store.call('create_candidate', {'snapshot': snap, 'checks': [], 'policy': 'example/review/v1',
                                       'expected_head': None})['items'][0]['candidate']
receipt = put('receipt', '{"decision": "accepted"}', 'application/json', producer='example/review-board')
out = store.call('publish', {'candidate': cand, 'receipt': receipt})
print(out['status'], out['items'][0]['disposition'], out['items'][0]['head'] == snap)
```

Output:

```text
ok published True
```

## Result

One item with the fields `candidate`, `disposition` and `head`. The application registers its validator with `store.accept(policy, validate)` in the Python reference.

## A candidate with a condition

For a candidate with `expected_heads`, the validator must know the condition. Register it with `heads=True`. It then gets the condition, and it returns the heads that it read in place of `True`.

The example also continues the quickstart.

```python
def validate(candidate, receipt, activation, condition):
    if condition is None:
        return True
    return {'part-names': None}  # the heads that the validator read

store.accept('example/review/v1', validate, heads=True)
receipt = put('receipt', '{"decision": "accepted"}', 'application/json', producer='example/review-board')
cand = store.call('create_candidate', {'snapshot': snap, 'checks': [], 'policy': 'example/review/v1',
                                       'expected_head': None, 'expected_heads': {'part-names': None}})['items'][0]['candidate']
out = store.call('publish', {'candidate': cand, 'receipt': receipt})
print(out['status'], out['items'][0]['disposition'])
```

Output:

```text
ok published
```

An application can require a condition. Before the first call of an open, `store.require_heads('pump-manual', ['part-names'])` declares the names that each condition for `pump-manual` must have. The store keeps the declaration.

CAUTION: Stop each program of a release before 1.4.0 that writes to the store before you declare required names. Such a program does not know the declaration.

## Typed reasons

- `head_moved`: The expected head of the candidate is not the current head.
- `other_head_moved`: A head of the condition of the candidate is not the current head of its collection. Read the other collection again, and make a new candidate.
- `condition_mismatch`: The validator did not give the heads of the condition.
- `condition_required`: The condition does not have each required name of the collection.
- `receipt_rejected`: The validator did not accept the receipt.
- `activation_required`: The collection is gated, and the request has no activation.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
