# Search with the vectors of an embedding model

This page describes minor version 1 of the profile `aavanam/semantic-index/v1`. It is new in release 1.3.0. Contract: [document 24](../contracts/24-retrieval-indexes.md), IDX-VEC-1 to IDX-VEC-6, IDX-SRC-6 to IDX-SRC-10 and IDX-LAY-1 to IDX-LAY-5.

## Problem

A reader of a library asks "how long can I keep a borrowed book". The correct unit says "The loan period is 21 days." The question and the unit share no word, so a search for words does not find the unit.

An embedding model can give near vectors for two texts with near meanings. Your script runs the model and gives the vectors to the store. The store keeps them in an index and compares integers. It never loads or runs a model.

## Procedure

1. Write the units and make a snapshot.
2. In your script, make one float vector for each unit of the snapshot with the model.
3. Change each float vector to int8 elements with one fixed rule.
4. Write a `retrieval-index` with the vectors.
5. Open a read context with the index as a root. The snapshot of the index is then also in the context.
6. Make the vector of the question with the same model and the same rule. Then call `semantic_search`.
7. To search on a device, export the index as a root and import the bundle.

## Make the vectors

Use one fixed scale for all units and all questions. Do not calculate a scale from the data of one vector, because the scores of two units are then not comparable. This function first gives each vector the length 1. Then the scale 127 clips no element.

```python
import math

def to_int8(vector, scale=127):
    vector = [float(x) for x in vector]
    length = math.sqrt(math.fsum(x * x for x in vector))
    return [max(-127, min(127, math.floor(x / length * scale + 0.5))) for x in vector]
```

The same float vector gives the same int8 elements each time. A vector with only zeros has no direction, and the function stops with an error. A larger scale uses more of the int8 values but can clip a large element. Compare scales with your own questions before you change it.

This script uses the model [`sentence-transformers/all-MiniLM-L6-v2`](https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2). The model has 384 dimensions and the licence Apache-2.0. The package `sentence-transformers` is a dependency of your script, not of the store.

```python
from sentence_transformers import SentenceTransformer

NAME = 'sentence-transformers/all-MiniLM-L6-v2'
REVISION = '<the full commit ID of the model repository>'
MODEL = {'name': NAME, 'digest': f'{REVISION}/unit-length/int8-scale-127'}

model = SentenceTransformer(NAME, revision=REVISION)

def embed(text):
    return to_int8(model.encode(text))
```

The tests of this repository do not run this script, and they do not download the model. The quality of the search with this model was not measured. Measure it with your own questions before you use it.

Two rules keep the vectors reproducible:

- Put each input that can change the vectors into `digest`: the exact revision of the model and the rule that makes the int8 elements. The store compares `digest` as text (IDX-VEC-1). A search with a different text gives `incompatible` with `index_query_mismatch`.
- Keep the int8 vectors that you made. A model can give different float values on a different processor or with a different library version. Then the int8 elements can also be different. The index keeps the exact bytes, so a reader does not make the vectors of the units again.

## Example

The example uses fixed vectors with 4 elements in place of a model. A person selected them to show the calls. Thus the result shows how the store works, not how good a model is. The test [tests/test_vector_how_to.py](../../tests/test_vector_how_to.py) runs this example and compares its output.

```python
import base64, hashlib, json, pathlib, struct, tempfile
from aavanam import Store

QUESTION = 'how long can I keep a borrowed book'
VECTORS = {  # in place of embed(text)
    QUESTION: [20, 120, -10, 30],
    'The loan period is 21 days.': [10, 115, 5, 50],
    'The reading room opens at 9.': [110, 30, 40, 5],
    'Each printed page costs 10 cents.': [-20, 5, 124, 10],
    'Return an atlas before the weekend.': [40, 100, 20, -60],
}
MODEL = {'name': 'sample-model', 'digest': 'sample-revision-1/int8-scale-127'}
PARAMETERS = {'model': MODEL, 'dimensions': 4, 'element': 'int8', 'similarity': 'dot'}

writer = Store()  # the Python store declares the profile aavanam/semantic-index/v1

def put(kind, raw=None, field='payload', media_type='text/plain', **fields):
    desc, data = {'descriptor_profile': 'aavanam/base/v1', 'kind': kind, **fields}, {}
    if raw is not None:
        digest = 'sha256:' + hashlib.sha256(raw).hexdigest()
        desc[field] = {'digest': digest, 'media_type': media_type, 'size': len(raw)}
        data = {digest: base64.b64encode(raw).decode()}
    return writer.call('put', {'descriptors': [json.dumps(desc)], 'payloads': data})['items'][0]['ref']

def collection(name, texts):
    """Write one unit for each text, a snapshot and its index of vectors."""
    units = {}
    for logical_id, text in texts.items():
        doc = put('artifact', text.encode(), artifact_type='sample/document/v1')
        bindings = put('binding-set', bindings={'doc': doc})
        units[put('knowledge-unit', binding_set=bindings, logical_id=logical_id)] = VECTORS[text]
    snap = writer.call('create_snapshot', {'collection': name, 'units': list(units)})['items'][0]['ref']
    # One record for each unit, in ascending order of the references: 32 digest bytes, then the elements.
    records = [bytes.fromhex(ref.removeprefix('sha256:')) + struct.pack('4b', *units[ref]) for ref in sorted(units)]
    return snap, put('retrieval-index', b''.join(records), 'vectors', 'application/octet-stream',
                     snapshot=snap, method='aavanam/supplied-vectors/v1', parameters=PARAMETERS)

def search(store, context, index, limit):
    return store.call('semantic_search', {'context': context, 'index': index, 'vector': VECTORS[QUESTION],
                                          'model': MODEL['digest'], 'limit': limit})

rules, rules_index = collection('sample-rules', {
    'hours': 'The reading room opens at 9.',
    'loans': 'The loan period is 21 days.',
    'printing': 'Each printed page costs 10 cents.'})

# The vectors find the unit. The method that compares words does not find it.
words_index = put('retrieval-index', snapshot=rules, method='aavanam/hashed-terms/v1', parameters={'dimensions': 4096})
context = writer.call('open_context', {'roots': [rules_index, words_index]})['context']
words = writer.call('semantic_search', {'context': context, 'index': words_index, 'query': QUESTION})
print('words  ', words['status'], [i['logical_id'] for i in words['items']])
found = search(writer, context, rules_index, 1)
print('vectors', found['status'], [(i['logical_id'], i['score']) for i in found['items']])

# A device gives the same items after an import of the index.
bundle = writer.call('export', {'context': context, 'roots': [rules_index]})['bundle']
folder = pathlib.Path(tempfile.mkdtemp())
device = Store(str(folder / 'device.db'), role='device', output_path=str(folder / 'output.db'))
print('import ', device.call('import', {'bundle': bundle})['status'])
on_device = device.call('open_context', {'roots': [rules_index]})['context']
print('device ', search(device, on_device, rules_index, 1)['items'] == found['items'])
device.close()

# Two indexes with equal parameters: search each one, then merge the items.
maps, maps_index = collection('sample-maps', {'atlas': 'Return an atlas before the weekend.'})
context = writer.call('open_context', {'roots': [rules_index, maps_index]})['context']
items = [i for index in (rules_index, maps_index) for i in search(writer, context, index, 2)['items']]
items.sort(key=lambda i: (-i['score'], i['logical_id'], i['ref']))
print('merged ', [(i['logical_id'], i['score']) for i in items[:2]])
```

Output:

```text
words   ok []
vectors partial [('loans', 15450)]
import  ok
device  True
merged  [('loans', 15450), ('atlas', 10800)]
```

Each unit matches a vector search, so `limit` gives the number of items. The status `partial` with the reason `bounds_reached` says that more units come after the limit. It is not a fault.

A search item is a location, not a value (IDX-LOC-1). Read the document of the unit with `read` before you quote it.

## The form of the vectors

The field `vectors` of the index is a payload with the media type `application/octet-stream` (IDX-VEC-2). It has one record for each unit in the field `units` of the snapshot, and no other record (IDX-VEC-3):

| Bytes of a record | Content |
|---|---|
| 0 to 31 | The SHA-256 digest of the unit reference, as 32 bytes |
| 32 to 31 + `dimensions` | The elements, one signed byte each |

The records are in ascending order of the references. There is no header and no space between two records. The `put` of the index checks this form, so write the units and the snapshot first.

The score is the dot product of the two integer vectors. The store does not change the length of a vector (IDX-VEC-6).

## Merge two indexes

You can merge the items of two searches only if these conditions are true (IDX-LOC-3):

- The two indexes have the method `aavanam/supplied-vectors/v1` and equal `parameters`.
- The two searches have the same `vector`.

Use the order of IDX-SRC-6: the highest score first, then the logical ID, then the reference. A unit with no logical ID comes after the units of the same score that have one. If you need 10 items, ask each index for 10 items, merge them, and keep the first 10. Do not merge the scores of two methods or of two models.

## Rules that can surprise you

- **A new snapshot needs a new index.** The store does not make an index after a `publish` (IDX-STL-2). You can use the int8 vector of each unit that did not change again.
- **A unit of a layer gives no item.** To search in a context with a `layer`, name the index of the base snapshot in the field `indexes` of `open_context` (IDX-LAY-1). The index has only the units of the base. A unit that only the layer has gives no item, and a unit that the layer replaces gives no item (IDX-LAY-4).
- **The filter uses the overlays of the layer.** In such a context, a `filter` reads the metadata of the context, and the overlays of the layer are part of it. Thus a layer can change which units of the base a filter selects (IDX-LAY-4).
- **`gc_collect` does not keep an index.** A snapshot does not refer to its index, so a head does not keep the index (LIF-GC-2). On a writer store, give the index in `roots` of each `gc_collect`. On a device store, an imported index is a retained root if the request has no `roots`. If the request has `roots`, give the index there also (BUN-RMV-4).
- **One payload has a limit of 64 MiB.** This is 67 108 864 bytes (IDX-VEC-2). With 384 dimensions, one index can have 161 319 units. For more units, use more than one collection and merge the items. The [README](../../README.md#size-of-a-vector-index) gives the size for each unit.

A backend service declares the profile with an option, and it keeps vectors in memory between searches. See [Profiles](../../backend/README.md#profiles) for `--profile` and `--vectors-cache-bytes`. See [Call limit](../../backend/README.md#call-limit) for `--max-calls`.
