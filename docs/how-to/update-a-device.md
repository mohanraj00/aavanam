# Update a device with more than one bundle

This page describes minor version 16 of the base profile. It is new after release 1.0.0. Contract: [document 11](../contracts/11-bundles-and-closure.md), BUN-SET-1 to BUN-SET-7, and [document 21](../contracts/21-device-stores.md), DEV-SET-1 to DEV-SET-3.

## Problem

One update of a device can have more than one bundle, for example one bundle for each collection. Each `import` is one transaction (DEV-UPD-1). If the device stops between two imports, the store has the new roots of one collection and the old roots of a different collection. The application cannot tell which set of roots was the last complete set.

## Procedure

1. Import each bundle of the update with `import`.
2. If an import fails, stop the update. Do not call `activate_set`. The active set does not change.
3. Call `activate_set` with a set ID and the new roots of each collection. The call checks each root and its closure, then writes the set in one transaction.
4. At each start of the application, call `active_set`.
5. Open the read context with the roots that `active_set` gives.

A read context that is open does not change when a later `activate_set` writes a new set (BUN-SET-7). Thus open a new context to read the new set. `gc_collect` keeps the closure of each root of the active set (BUN-RMV-1, rule 4).

## Example

A library device gets a nightly update with two bundles: one for the collection `sample-catalog` and one for the collection `sample-hours`. The test [tests/test_active_set.py](../../tests/test_active_set.py) runs this example and compares its output.

```python
import base64, hashlib, json, pathlib, tempfile
from aavanam import Store

writer = Store()

def put(kind, text=None, **fields):
    desc, data = {'descriptor_profile': 'aavanam/base/v1', 'kind': kind, **fields}, {}
    if text is not None:
        raw = text.encode()
        digest = 'sha256:' + hashlib.sha256(raw).hexdigest()
        desc['payload'] = {'digest': digest, 'media_type': 'text/plain', 'size': len(raw)}
        data = {digest: base64.b64encode(raw).decode()}
    return writer.call('put', {'descriptors': [json.dumps(desc)], 'payloads': data})['items'][0]['ref']

def bundle(collection, text):
    doc = put('artifact', text, artifact_type='sample/document/v1')
    unit = put('knowledge-unit', binding_set=put('binding-set', bindings={'doc': doc}))
    snap = writer.call('create_snapshot', {'collection': collection, 'units': [unit]})['items'][0]['ref']
    context = writer.call('open_context', {'roots': [snap]})['context']
    return snap, doc, writer.call('export', {'context': context, 'roots': [snap]})['bundle']

folder = pathlib.Path(tempfile.mkdtemp())
open_device = lambda: Store(str(folder / 'device.db'), role='device', output_path=str(folder / 'output.db'))
catalog, catalog_doc, catalog_bundle = bundle('sample-catalog', 'Catalog: the river atlas is on shelf 4.\n')
hours, hours_doc, hours_bundle = bundle('sample-hours', 'Hours: the reading room opens at 9.\n')

# Night 1: import the two bundles, then activate the set.
device = open_device()
for b in (catalog_bundle, hours_bundle):
    print('import', device.call('import', {'bundle': b})['status'])
print('activate', device.call('activate_set', {'set_id': 'night-1', 'roots': [catalog, hours]})['status'])
device.close()

# Night 2: the device stops after the first import, before activate_set.
new_catalog, _, new_bundle = bundle('sample-catalog', 'Catalog: the river atlas is on shelf 7.\n')
device = open_device()
print('import', device.call('import', {'bundle': new_bundle})['status'])
device.close()

# The next start reads the set of night 1. The two collections agree.
device = open_device()
active = device.call('active_set', {})
context = device.call('open_context', {'roots': [i['ref'] for i in active['items']]})['context']
print(active['set_id'], [i['ref'] == r for i, r in zip(active['items'], (catalog, hours))])
print(device.call('read', {'context': context, 'ref': catalog_doc})['status'])
device.close()
```

Output:

```text
import ok
import ok
activate ok
import ok
night-1 [True, True]
ok
```
