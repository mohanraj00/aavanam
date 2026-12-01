# `search_text`

This page describes release 1.0.0. It also describes the new filter in base profile minor version 18. CRD-TXT-8 and CRD-TXT-9 give the request and filter rules. [Document 20](../contracts/20-content-reads-and-text-search.md)

Find the words of the query, in the same order, in the text artifacts of a read context. The match ignores the separators between words and folds ASCII case. Each match gives a byte selector that `read` accepts. Evidence material is not a candidate.

## Request

| Field | Value |
|---|---|
| `context` | The identity of the context. |
| `query` | The words to find, in order. |
| `filter` | Optional. A filter on the metadata of the knowledge units of a text match (DSC-FLT-8, CRD-TXT-9). |
| `limit`, `offset` | Optional. The page of the result. |

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session.

```python
note = put('artifact', 'Check the seal for wear at each service.', artifact_type='example/narrative')
unit2 = put('knowledge-unit', binding_set=bindings, narratives=[note])
snap2 = store.call('create_snapshot', {'collection': 'pump-manual', 'units': [unit2]})['items'][0]['ref']
ctx = store.call('open_context', {'roots': [snap2]})['context']
out = store.call('search_text', {'context': ctx, 'query': 'Seal for WEAR'})
match = out['items'][0]
print(out['status'], match['ref'] == note, match['selector'])
```

Output:

```text
ok True {'end': 23, 'start': 10, 'selector_profile': 'aavanam/bytes/v1'}
```

## Result

One item for each match, with the fields `ref`, `selector` and `snapshots`.

The store finds text matches before it applies the filter. If a knowledge unit has the artifact in its closure and matches the filter, the store keeps each text match of the artifact. If no filter unit matches and a check fails, the store gives one item for the artifact (CRD-TXT-9 rule 2). The item has the status and reasons of the first failed check in logical ID order. If the artifact has no filter unit, the store gives `unresolved` with `no_metadata`. If all filter units pass the checks and none matches, the store gives no item. The store applies `offset` and `limit` after the filter.

## Typed reasons

- `bounds_reached`: The result stopped at `limit`. The status is `partial`.
- `payload_missing`: The bytes of a candidate are not in the store.
- `no_metadata` has status `unresolved`. The artifact has no filter unit, or no overlay gives a value for a filter key of the unit.
- `missing_value` has status `unresolved`. The applied value of a filter key is `null`.
- `value_type` has status `incompatible`. An applied value fails a filter type check.
- `overlay_conflict` has status `ambiguous`. Overlays give different values for a filter key, and precedence selects no value.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
