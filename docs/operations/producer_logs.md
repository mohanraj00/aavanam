# `producer_logs`

This page describes release 1.2.0. The operation is new in minor version 24 of the base profile. Contract: [document 19](../contracts/19-producer-storage.md), PRD-LST-2 and PRD-LST-3.

List the logs of one producer.

## Request

| Field | Value |
|---|---|
| `producer` | The name of the producer. |

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session.

```python
for log, sequence in ((['runs', 'b'], 1), (['runs'], 1), (['runs', 'b'], 2)):
    store.call('producer_append', {'producer': 'example/lister', 'log': log, 'sequence': sequence,
                                   'entry': base64.b64encode(b'run').decode()})
out = store.call('producer_logs', {'producer': 'example/lister'})
print(out['status'], [(i['log'], i['entries']) for i in out['items']])
```

Output:

```text
ok [(['runs'], 1), (['runs', 'b'], 2)]
```

## Result

One item for each log of the producer that has one or more entries, with the fields `log` and `entries`. The store compares two names part by part. A name that is the start of a different name comes first. The removal records are not a log. Read them with [`producer_removals`](producer_removals.md). The operation gives no entry bytes. Read them with [`producer_read`](producer_read.md).

## Typed reasons

- `producer_section_absent`: The store is not a writer store.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
