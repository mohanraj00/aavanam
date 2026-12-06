# `producer_keys`

This page describes release 1.2.0. The operation is new in minor version 24 of the base profile. Contract: [document 19](../contracts/19-producer-storage.md), PRD-LST-1 and PRD-LST-3.

List the objects of one producer.

## Request

| Field | Value |
|---|---|
| `producer` | The name of the producer. |

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session.

```python
for key, data in (('page-2', b'second page'), ('page-1', b'first page'), ('page-3', b'third page')):
    store.call('producer_put', {'producer': 'example/lister', 'key': key, 'data': base64.b64encode(data).decode()})
store.call('producer_forget', {'producer': 'example/lister', 'key': 'page-3', 'reason': 'example request'})
out = store.call('producer_keys', {'producer': 'example/lister'})
print(out['status'], [(i['key'], i['size']) for i in out['items']])
```

Output:

```text
ok [('page-1', 10), ('page-2', 11)]
```

## Result

One item for each object of the producer, with the fields `key` and `size`, in ascending order of the code points of the key. A removed object is not in the result. The operation gives no bytes. Read them with [`producer_get`](producer_get.md).

## Typed reasons

- `producer_section_absent`: The store is not a writer store.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
