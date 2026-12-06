"""One update from a source document to the head of a gated collection.

Run it with the installed store library and pinned fact producer (examples/library_hours/README.md):

    python3 -I examples/library_hours/library_hours.py

The example does the steps of issue #83:

1. The fact producer admits two facts from a synthetic source document: the opening hours of two library branches.
2. The admitted-facts adapter writes the facts to the store (ADP-FXT-1 to ADP-FXT-7). The application declares the
   branch and the dates of each fact in overlays (DSC-FLT-2), and makes the candidate snapshot.
3. A publish to the gated collection with no activation is refused (PUB-GAT-3). The head does not move.
4. The activation record approves the update. The publish with the activation moves the head (PUB-ACT-3).
5. A filtered read of the head for one branch and one date (DSC-FLT-5, DSC-FLT-8 to DSC-FLT-10, DAT-RNG-2) gives one fact.

The activation record comes from entelos v1.1.0 (first_signed.json). The shared `activation_mapping.py`
checks record rules 1 to 8, checks the manifest and resolves the record.

This example does NOT check the signature, `record_ref`, `key_id` or the key set of `first_signed.json`.
It decodes the record bytes and takes `record_kind` from the envelope without a check.
A real consumer must check the signed record (SIGNED.md) first, for example with
`entelos-verify --keys keyset.json first_signed.json`. It must take the record bytes and the record kind
only from a successful check. The test `tests/test_activation_seam.py` does this check against the pinned entelos.
The table in `activation_of` gives each descriptor value and its typed record field.

An unexpected outcome stops the example with exit status 1.
"""
from __future__ import annotations

import base64
import hashlib
import json
import os
import runpy
import sys
import tempfile
from pathlib import Path

from aavanam import Store
from aavanam.admitted import put_export_facts

HERE = Path(__file__).resolve().parent
MAPPING = runpy.run_path(str(HERE / 'activation_mapping.py'))
resolve = MAPPING['resolve']
manifest_text = MAPPING['manifest_text']
SOURCE = HERE / 'hours.txt'
RECORD_SIGNED = HERE / 'first_signed.json'
SERVING = 'sample-library-hours'
EVIDENCE = 'sample-library-evidence'
POLICY = 'example/library-hours-policy'
BASE = 'aavanam/base/v1'
ORIGIN = 'example/library-policy'
SCHEMA = {'fields': {'north_winter': {'type': 'string'}, 'south_summer': {'type': 'string'}}}
CANDIDATES = [
    {'id': 'c1', 'field': 'north_winter', 'value': '09:00 to 17:00',
     'evidence': {'text': 'North branch, winter season, 2026-01-01 to 2026-04-01: open 09:00 to 17:00'}},
    {'id': 'c2', 'field': 'south_summer', 'value': '10:00 to 20:00',
     'evidence': {'text': 'South branch, summer season, 2026-06-01 to 2026-09-01: open 10:00 to 20:00'}},
]
# The applicability of each fact. The application owns these values. The store compares them, and does not
# interpret them (DSC-FLT-10). The intervals are half-open (DAT-RNG-2).
APPLICABILITY = {
    'north_winter': {'branch': 'north', 'valid_from': '2026-01-01', 'valid_until': '2026-04-01'},
    'south_summer': {'branch': 'south', 'valid_from': '2026-06-01', 'valid_until': '2026-09-01'},
}
# The filtered read: the north branch on one date.
FILTER = {'equals': {'branch': 'north'},
          'ranges': [{'lower': 'valid_from', 'upper': 'valid_until', 'type': 'date', 'match': 'contains',
                      'value': '2026-02-10'}]}
# The reader declaration of facts@1 (ADP-FXT-2). It is the declaration of tests/test_groundgate_seam.py.
DECLARATION = {
    'format': 'facts@1', 'identity_member': 'packet_sha256', 'span_unit': 'utf8-bytes',
    'source_digest': {'form': 'aavanam/prefixed-sha256/v1', 'scheme': 'example/source-object/v1',
                      'prefix': 'groundgate-object/1:source@1\0'},
    'text_digest': {'form': 'aavanam/prefixed-jcs-sha256/v1', 'scheme': 'example/document-digest/v1',
                    'prefix': 'groundgate/1.0:document\0', 'member': 'text'},
}
ROW = {'selector_profile': 'aavanam/row/v1', 'index': 0}


def run_groundgate(folder: str) -> tuple[dict, bytes]:
    """Read the source and admit the candidates. Return the facts@1 export and the reading bytes."""
    from groundgate import verify
    from groundgate.store import FolderStore
    from groundgate.store.export import admitted_facts
    from groundgate.store.packets import admit_packet, load_packet, put_reading

    with FolderStore(os.path.join(folder, 'store')) as store:
        reading, extracted = put_reading(store, SOURCE)
        packet_key, receipt = admit_packet(store, extracted.text, SCHEMA, CANDIDATES, None, reading=reading)
        packet = load_packet(store, packet_key)
        result = verify(packet.receipt, packet.text, packet.schema, packet.candidates, **packet.inputs())
        if not result.ok:
            raise SystemExit(f'groundgate verify failed: {result.problems}')
        for decision in sorted(receipt.to_dict()['decisions'], key=lambda d: d['field']):
            print('producer', decision['field'], decision['outcome'])
        export = admitted_facts(store, packet)
    return export, extracted.text.encode('utf-8')


def call(store: Store, operation: str, request: dict) -> dict:
    result = store.call(operation, request)
    if result['status'] != 'ok':
        raise SystemExit(f'{operation}: {result["status"]} {result["reasons"]}')
    return result


def put(store: Store, descriptor: dict, data: bytes | None = None, media_type: str = 'text/plain') -> str:
    """Write one descriptor, and its payload if it has one. Return the reference."""
    payloads = {}
    if data is not None:
        digest = 'sha256:' + hashlib.sha256(data).hexdigest()
        descriptor = {**descriptor, 'payload': {'digest': digest, 'media_type': media_type, 'size': len(data)}}
        payloads[digest] = base64.b64encode(data).decode('ascii')
    return call(store, 'put', {'descriptors': [json.dumps(descriptor)], 'payloads': payloads})['items'][0]['ref']


def receipt(store: Store, producer: str, text: str) -> str:
    return put(store, {'descriptor_profile': BASE, 'kind': 'receipt', 'producer': producer}, text.encode('utf-8'))


def read(store: Store, context: str, ref: str, selector: dict | None = None) -> dict:
    """Read one member of the context with the read operation (CRD-READ-3). Return the item."""
    request = {'context': context, 'ref': ref}
    if selector is not None:
        request['selector'] = selector
    return call(store, 'read', request)['items'][0]


def facts_of(store: Store, snapshot: str) -> dict[str, str]:
    """The data resource of each admitted fact of the adapter snapshot, by field name."""
    context = call(store, 'open_context', {'roots': [snapshot]})['context']
    out = {}
    for unit in read(store, context, snapshot)['descriptor']['units']:
        bindings = read(store, context, read(store, context, unit)['descriptor']['binding_set'])['descriptor']
        for ref in bindings['bindings'].values():
            out[read(store, context, ref, ROW)['row']['field']] = ref
    return out


def candidate_snapshot(store: Store, adapter_snapshot: str) -> tuple[str, list[str]]:
    """Add the applicability overlays to the adapter snapshot. Return the new snapshot and its members."""
    context = call(store, 'open_context', {'roots': [adapter_snapshot]})['context']
    adapter = read(store, context, adapter_snapshot)['descriptor']
    overlays = sorted(put(store, {'descriptor_profile': BASE, 'kind': 'overlay', 'subject': ref, 'origin': ORIGIN,
                                  'values': APPLICABILITY[field]})
                      for field, ref in facts_of(store, adapter_snapshot).items())
    applicability = put(store, {'descriptor_profile': BASE, 'kind': 'overlay-set', 'members': overlays})
    overlay_sets = sorted(adapter['overlay_sets'] + [applicability])
    snapshot = call(store, 'create_snapshot', {'collection': SERVING, 'units': adapter['units'],
                                               'overlay_sets': overlay_sets})['items'][0]['ref']
    return snapshot, adapter['units'] + overlay_sets


def activation_of(store: Store, record: dict, record_kind: str | None, manifests: dict, consumer: dict) -> str:
    """Write only the descriptor that resolve returns (PUB-ACT-1).

    | Descriptor value | Typed record field and consumer mapping |
    |---|---|
    | candidate | candidate.ref -> store candidate |
    | lock | candidate.ref -> checked manifest -> inputs.lock digest and size -> stored lock |
    | base | base -> published store snapshot; empty gives no base |
    | approval | decision_ref -> receipt wrapper |
    | report | report_ref -> receipt wrapper |
    | partition | partition, checked against the manifest |
    | effective_from, effective_until | from, until |
    | request_key, producer, runner, approver | the record fields with the same names |

    Receipt content stays in the producer. Each wrapper contains only a record reference.
    The store keeps dates and names as strings (PUB-ACT-5). The profile and kind are local constants.
    No removed member needs a reference in this first update (PUB-ACT-2).
    """
    return put(store, resolve(record, record_kind, manifests, consumer))


def head(store: Store) -> str | None:
    """The head of the gated collection, or None (CTX-VIW-2)."""
    entry = store.call('open_context', {'heads': [SERVING]})['items'][0]
    return entry['ref'] if entry['status'] == 'ok' else None


def validate(candidate: str, acceptance: str, activation: str | None) -> bool:
    """The validator of the application (PUB-RCP-2). It accepts a candidate only with an activation."""
    return activation is not None


def main() -> None:
    store = Store()
    store.section(SERVING, 'serving')
    store.section(EVIDENCE, 'evidence')
    store.gate(SERVING)  # PUB-GAT-1: before the first call
    store.accept(POLICY, validate)

    # Steps 1 and 2: the producer admits the facts, and the adapter writes them.
    with tempfile.TemporaryDirectory() as folder:
        export, reading = run_groundgate(folder)
    adapter_snapshot, _ = put_export_facts(
        store, json.dumps(export), DECLARATION, source=SOURCE.read_bytes(), reading=reading,
        source_media_type='text/plain', source_locator='example/hours.txt', producer='example/document-reader/v1',
        native_scheme='example/admitted-citation/v1', serving=SERVING, evidence=EVIDENCE)
    snapshot, members = candidate_snapshot(store, adapter_snapshot)
    candidate = call(store, 'create_candidate', {'snapshot': snapshot, 'policy': POLICY,
                                                 'expected_head': None})['items'][0]['candidate']
    print('adapter wrote', len(facts_of(store, snapshot)), 'facts to', SERVING)
    acceptance = receipt(store, 'example/reviewer', 'accepted by the example')

    # Step 3: no activation. The gate refuses the publish, and the head does not move.
    refused = store.call('publish', {'candidate': candidate, 'receipt': acceptance})
    item = refused['items'][0]
    print('publish with no activation:', item['status'], [r['code'] for r in item['reasons']], 'head', head(store))
    if item['status'] == 'ok' or head(store) is not None:
        raise SystemExit('the gate did not refuse the publish')

    # Step 4: the activation record approves the update. The lock covers each changed member (PUB-ACT-3 check 5).
    # This example does NOT check the signature, record_ref, key_id or the key set. It takes the record bytes
    # and record_kind from the envelope without a check. A real consumer must check the signed record first
    # (SIGNED.md), for example with entelos-verify, and use only the record bytes and kind of a successful check.
    # tests/test_activation_seam.py does this check against the pinned entelos.
    print('signature of the activation record: not checked in this example')
    signed = MAPPING['json_object'](RECORD_SIGNED.read_text(encoding='utf-8'))
    raw_record = base64.b64decode(signed['record'])
    record = MAPPING['json_object'](raw_record.decode('utf-8'))
    record_kind = signed['record_kind']
    lock = put(store, {'descriptor_profile': BASE, 'kind': 'build-lock', 'inputs': sorted(members),
                       'consumer': 'example/library-reader', 'completeness': 'example/declared/v1'})
    objects = {}
    text = manifest_text(store, snapshot, record['partition'], '', lock, objects)
    manifest_ref = 'sha256:' + hashlib.sha256(text.encode('utf-8')).hexdigest()
    if manifest_ref != record['candidate']['ref']:
        raise SystemExit(f'manifest reference {manifest_ref} does not match record candidate reference {record["candidate"]["ref"]}')
    # Receipt content stays in entelos. Each wrapper contains only its typed record reference.
    receipts = {record[key]: receipt(store, 'sample-reference-adapter', record[key])
                for key in ('decision_ref', 'report_ref')}
    consumer = {'objects': objects, 'candidates': {manifest_ref: candidate}, 'published': {},
                'head': None, 'receipts': receipts, 'active': {}}
    activation = activation_of(store, record, record_kind, {manifest_ref: text}, consumer)
    published = call(store, 'publish', {'candidate': candidate, 'receipt': acceptance,
                                        'activation': activation})['items'][0]
    print('publish with the activation:', published['status'], published['disposition'],
          'head is the candidate snapshot', head(store) == snapshot)

    consumer['published'][manifest_ref] = snapshot
    consumer['head'] = snapshot
    consumer['active'][record['function']] = manifest_ref  # a record of another head can name it in requires

    # Step 5: a filtered read of the head for one branch and one date.
    context = call(store, 'open_context', {'heads': [SERVING]})['context']
    listing = call(store, 'list_items', {'context': context, 'kinds': ['data-resource'], 'filter': FILTER})
    when = FILTER['ranges'][0]['value']
    print('filter branch', FILTER['equals']['branch'], 'date', when, 'gives', len(listing['items']), 'of',
          len(facts_of(store, snapshot)), 'facts')
    for entry in listing['items']:
        row = read(store, context, entry['ref'], ROW)['row']
        print('fact', row['field'], repr(row['value']))


if __name__ == '__main__':
    try:
        main()
    except SystemExit as stop:
        print(stop, file=sys.stderr)
        sys.exit(1)
