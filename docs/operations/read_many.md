# `read_many`

This page describes release 1.4.0. The operation is new in minor version 25 of the base profile. Contract: [document 20](../contracts/20-content-reads-and-text-search.md), CRD-MANY-1 to CRD-MANY-6.

Read many members of one context in one call. The caller can ask for the descriptors only.

## Request

| Field | Value |
|---|---|
| `context` | The identity of the context. |
| `refs` | A list of 1 to 1000 references. A reference can occur more than one time. |
| `descriptors_only` | Optional. `true` gives the descriptors with no payload bytes. The default is `false`. |

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session.

```python
absent = 'sha256:' + '0' * 64
out = store.call('read_many', {'context': agent, 'refs': [manual, absent], 'descriptors_only': True})
print(out['status'], out['reasons'][0]['code'])
for item in out['items']:
    print(item['status'], item['descriptor']['kind'] if item['status'] == 'ok' else item['reasons'][0]['code'])
```

Output:

```text
partial items_not_ok
ok source
not_found unknown_ref
```

## Result

One item for each entry of `refs`, in the order of the request. The status and the reasons of an item are those of [`read`](read.md) for the same reference with no selector. An `ok` item has the fields `ref`, `kind`, `descriptor`, `selector`, `data` and `row`. With `descriptors_only`, it has only `ref`, `kind` and `descriptor`.

The status is `partial` if some items are `ok` and some are not. Read the status of each item.

## Limits

- 1000 entries in `refs`.
- 16777216 bytes for the sum of the payload sizes of the `ok` items. This limit does not apply with `descriptors_only`.
- 16777216 bytes for the sum of the descriptor sizes of the `ok` items, in the canonical form.

An entry that occurs two times counts two times in each limit.

A request above a limit gives `failed` with no items. Send two or more smaller calls. For one large payload, use `read` with a selector. A server can also declare a limit for the size of each result (NET-LIM-3).

## Typed reasons

- `incomplete_result`: The request is above a limit. The store gives no part of the items.
- `not_in_context`: The object is not a member of the context.
- `unknown_ref`: The store does not have the object.
- `payload_missing`: The store does not have the payload bytes. An item has this reason also with `descriptors_only`.
- `descriptor_mismatch`: The stored descriptor does not agree with its reference. If the store needs a different damaged descriptor to check the payload bytes of an entry, the operation gives `failed` with no items.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
