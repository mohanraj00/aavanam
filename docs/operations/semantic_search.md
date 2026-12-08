# `semantic_search`

This page describes release 0.6.0. Contract: [document 24](../contracts/24-retrieval-indexes.md), IDX-SRC-8, IDX-MTH-6, IDX-VEC-1.

Search the units of one snapshot through a retrieval index. The method `aavanam/hashed-terms/v1` compares the terms of a query with the texts of the units. The method `aavanam/supplied-vectors/v1` compares a query vector with the vectors that your application put in the index. The two methods are deterministic. The store runs no model. The guide [search-with-vectors.md](../how-to/search-with-vectors.md) shows how to make an index with vectors.

## Request

| Field | Value |
|---|---|
| `context` | The identity of the context. Its roots include the index. |
| `index` | A `retrieval-index` reference. |
| `query` | The words to find. Use it with `aavanam/hashed-terms/v1`. |
| `vector`, `model` | A list of integers from -128 to 127, and the text that identifies the model that made it: the `digest` in the parameters of the index. The text can be a version if the model has no digest. Use them in place of `query` with `aavanam/supplied-vectors/v1`. |
| `offset`, `limit` | Optional. The position of the first item, and the largest number of items. |
| `filter` | Optional. A metadata filter. |

## Example

The example continues the [quickstart](../../README.md#try-it). Run the quickstart first, in the same Python session.

```python
note = put('artifact', 'Check the seal for wear at each service.', artifact_type='example/narrative')
unit2 = put('knowledge-unit', binding_set=bindings, narratives=[note], logical_id='pump-p1')
snap2 = store.call('create_snapshot', {'collection': 'pump-manual', 'units': [unit2]})['items'][0]['ref']
index = put('retrieval-index', snapshot=snap2, method='aavanam/hashed-terms/v1', parameters={'dimensions': 64})
ctx = store.call('open_context', {'roots': [snap2, index]})['context']
out = store.call('semantic_search', {'context': ctx, 'index': index, 'query': 'seal wear'})
print(out['status'], [(i['logical_id'], i['score']) for i in out['items']])
```

Output:

```text
ok [('pump-p1', 2)]
```

## Result

One item for each unit that matches, with the highest score first. With `aavanam/supplied-vectors/v1`, each unit matches, and `limit` gives the number of items. Each item has the fields `ref`, `kind`, `logical_id`, `snapshot`, `index` and `score`.

## Typed reasons

- `index_query_mismatch`: The query does not agree with the method, the dimensions or the model of the index.
- `index_stale`: The index is of a different snapshot of the collection.
- `payload_missing`: The store does not have the bytes of the vectors, or of a text of a unit.
- `reserved_profile`: The store does not declare `aavanam/semantic-index/v1`.
- `unsupported_profile`: The index has an external method.

Each operation can also give the reasons of a malformed request (STS-MAL-1). See [the index](README.md#typed-reasons).
