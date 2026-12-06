"""Consumer mapping of a content record to PUB-ACT-1. This file uses only the standard library.

The shared check_record applies record rules 1 to 8 before resolve checks the manifest.
The consumer tables keep store objects and candidates by their declared byte references.
This file does NOT check the signature, `record_ref`, `key_id` or the key set of a signed record.
The caller gives the record and its record kind. In the example, they come from the envelope without a check.
A real consumer must check the signed record (SIGNED.md) first, for example with `entelos-verify`,
and give only the record bytes and the record kind of a successful check.
The test `tests/test_activation_seam.py` does this check against the pinned entelos.
This file fetches no external receipt content.
"""
from __future__ import annotations

import hashlib
import json
import re
from datetime import date

from aavanam.jsontext import canonical

# The record table and schema of entelos v1.1.0. No schema package is needed.
FIELDS = {'format', 'scope', 'function', 'event_ref', 'request_key', 'candidate', 'base', 'collection', 'partition',
          'from', 'until', 'source_ref', 'snapshot_ref', 'report_ref', 'decision_ref', 'producer', 'runner', 'approver',
          'activator', 'targets', 'supersedes', 'applicability', 'requires'}
REQUIRED = FIELDS - {'collection', 'partition', 'requires'}
HEAD = {'collection', 'partition', 'ref'}  # one entry of requires, and the manifest field upstream

BASE = 'aavanam/base/v1'
REF = r'sha256:[0-9a-f]{64}'
NAME = r'[A-Za-z0-9._-]{1,128}'
MEMBERS = ('units', 'schemas', 'relation_sets', 'overlay_sets', 'observations', 'native_mappings')


def digest(data: bytes) -> str:
    return 'sha256:' + hashlib.sha256(data).hexdigest()


def require(ok, reason: str) -> None:
    if not ok:
        raise ValueError(reason)


def matches(value, pattern: str) -> bool:
    return isinstance(value, str) and re.fullmatch(pattern, value) is not None


def json_object(text: str) -> dict:
    """Refuse duplicate member names, non-JSON numbers and a value that is not an object."""
    def pairs(items):
        out = {}
        for key, value in items:
            require(key not in out, 'json')
            out[key] = value
        return out

    def non_json(value):
        raise ValueError('json')

    try:
        out = json.loads(text, object_pairs_hook=pairs, parse_constant=non_json)
    except (ValueError, RecursionError) as error:
        raise ValueError('json') from error
    require(isinstance(out, dict), 'json')
    return out


def check_head(value) -> None:
    """Apply the closed schema of one content head and its candidate reference."""
    require(isinstance(value, dict) and value.keys() == HEAD, 'schema')
    require(all(matches(value[k], NAME) for k in ('collection', 'partition')) and matches(value['ref'], REF), 'schema')


def check_requires(value) -> None:
    """Apply the schema of requires (PREREQUISITE.md): 1 to 16 entries."""
    require(isinstance(value, list) and 1 <= len(value) <= 16, 'schema')
    for entry in value:
        check_head(entry)


def check_record(record: dict, record_kind: str | None) -> None:
    """Apply consumer rules 1 to 8 of entelos v1.1.0 (ACTIVATION.md). Rule 1 requires the record kind 'activation'.

    A missing kind (None) or another value gives unexpected_record_kind.
    json_object checks duplicate names before this function gets a record object.
    """
    require(record_kind == 'activation', 'unexpected_record_kind')  # rule 1
    require(isinstance(record, dict), 'json')  # rule 2
    require(record.get('format') == 'entelos.record/1', 'unsupported_record_format')  # rule 3
    # Rule 4: check names in text order, including the fields of candidate and of each requires entry.
    # Applicability names are data.
    for key, value in record.items():
        require(key in FIELDS, 'unknown_field:' + key)
        if key == 'candidate' and isinstance(value, dict):
            for field in value:
                require(field in {'kind', 'ref'}, 'unknown_field:candidate.' + field)
        if key == 'requires' and isinstance(value, list):
            for i, entry in enumerate(value):
                for field in entry if isinstance(entry, dict) else ():
                    require(field in HEAD, f'unknown_field:requires[{i}].{field}')
    # Rule 5: the closed schema, including optional names and all applicability levels.
    require(REQUIRED <= record.keys(), 'schema')
    for key in ('scope', 'function', 'producer', 'runner', 'approver', 'activator'):
        require(isinstance(record[key], str) and len(record[key]) >= 1, 'schema')
    require(isinstance(record['request_key'], str), 'schema')
    for key in ('event_ref', 'source_ref', 'snapshot_ref', 'report_ref', 'decision_ref'):
        require(matches(record[key], REF), 'schema')
    require(matches(record['base'], '(' + REF + ')?'), 'schema')
    cand = record['candidate']
    require(isinstance(cand, dict) and set(cand) == {'kind', 'ref'}, 'schema')
    require(cand['kind'] in ('content', 'cel-bundle') and matches(cand['ref'], REF), 'schema')
    for key in ('collection', 'partition'):
        if key in record:
            require(matches(record[key], r'[A-Za-z0-9._-]{1,128}'), 'schema')
    for key in ('from', 'until'):
        require(matches(record[key], r'[0-9]{4}-[0-9]{2}-[0-9]{2}'), 'schema')
    for key in ('targets', 'supersedes'):
        require(isinstance(record[key], list) and all(matches(ref, REF) for ref in record[key]), 'schema')
    require(isinstance(record['applicability'], dict), 'schema')
    for values in record['applicability'].values():
        require(isinstance(values, dict), 'schema')
        for levels in values.values():
            require(isinstance(levels, list) and 1 <= len(levels) <= 8, 'schema')
            require(all(isinstance(level, str) and 1 <= len(level) <= 256 for level in levels), 'schema')
    if 'requires' in record:
        check_requires(record['requires'])
    content = cand['kind'] == 'content'
    require(all((key in record) == content for key in ('collection', 'partition')), 'candidate_fields')  # rule 6
    require(content or 'requires' not in record, 'candidate_fields')  # rule 6
    if content:
        require(record['function'] == 'content:' + record['collection'] + '/' + record['partition'], 'subject')  # rule 7
    try:
        start, end = date.fromisoformat(record['from']), date.fromisoformat(record['until'])
    except ValueError as error:
        raise ValueError('interval') from error
    require(start < end, 'interval')  # rule 8


def check_manifest(text: str) -> dict:
    """Apply the content manifest rules of entelos v1.1.0, without a schema package.

    Rules 4 to 16 are in CONTENT.md, rules 17 to 19 in REBASE.md, and rules 20 and 21 in PREREQUISITE.md.
    The layer fields upstream and items[].depends_on are accepted if they obey their schema and rules 17 to 19.
    They tell the producer how to rebase a layer. They select no store object, and the upstream candidate does not
    need to be active here. A producer that needs an active upstream candidate also names it in requires.
    """
    require(len(text.encode('utf-8')) <= 262144, 'too_large')
    obj = json_object(text)
    require(matches(obj.get('format'), r'entelos.content/[1-9][0-9]*'), 'format')
    require(obj['format'] == 'entelos.content/1', 'unsupported_content_format')
    require(obj.keys() <= {'format', 'collection', 'partition', 'base', 'items', 'metadata', 'evidence', 'upstream',
                           'requires'}, 'unknown_field')
    require({'format', 'collection', 'partition', 'base', 'items'} <= obj.keys(), 'schema')
    require(all(matches(obj[k], NAME) for k in ('collection', 'partition')), 'schema')
    require(matches(obj['base'], '(' + REF + ')?'), 'schema')
    items = obj['items']
    require(isinstance(items, list) and len(items) >= 1, 'schema')
    for item in items:
        require(isinstance(item, dict), 'schema')
        require(item.keys() <= {'item_id', 'digest', 'size', 'media_type', 'applicability', 'depends_on'},
                'unknown_field')
        require({'item_id', 'digest', 'size'} <= item.keys(), 'schema')
        require(matches(item['item_id'], NAME) and matches(item['digest'], REF), 'schema')
        require(type(item['size']) is int and item['size'] >= 0, 'schema')
        if 'media_type' in item:
            require(matches(item['media_type'], r'[a-z0-9][a-z0-9.+-]{0,63}/[a-z0-9][a-z0-9.+-]{0,63}'), 'schema')
        if 'applicability' in item:
            require(isinstance(item['applicability'], dict), 'schema')
            require(1 <= len(item['applicability']) <= 16, 'applicability_count')
            require(all(matches(k, NAME) for k in item['applicability']), 'applicability_name')
            for levels in item['applicability'].values():
                require(isinstance(levels, list) and 1 <= len(levels) <= 8, 'schema')
                require(all(isinstance(level, str) and 1 <= len(level) <= 256 for level in levels), 'schema')
        if 'depends_on' in item:
            depends = item['depends_on']
            require(isinstance(depends, list) and 1 <= len(depends) <= 64, 'schema')
            require(all(matches(name, NAME) for name in depends), 'schema')
    requires = obj.get('requires', [])
    for entry in [obj.get('upstream'), *(requires if isinstance(requires, list) else [])]:
        require(not isinstance(entry, dict) or entry.keys() <= HEAD, 'unknown_field')
    if 'upstream' in obj:
        check_head(obj['upstream'])
    if 'requires' in obj:
        check_requires(requires)
    if 'evidence' in obj:
        evidence = obj['evidence']
        require(isinstance(evidence, dict), 'schema')
        require(evidence.keys() <= {'format', 'digest'}, 'unknown_field')
        require(set(evidence) == {'format', 'digest'} and evidence['format'] == 'entelos.evidence/1'
                and matches(evidence['digest'], REF), 'schema')
    metadata = obj.get('metadata', {})
    require(isinstance(metadata, dict), 'schema')
    require(all(isinstance(v, str) and len(v) <= 1024 for v in metadata.values()), 'schema')
    require(len(items) <= 1024, 'too_many_items')
    names = [item['item_id'] for item in items]
    require(len(names) == len(set(names)), 'duplicate_item')
    require(names == sorted(names), 'item_order')
    require(len(metadata) <= 64, 'too_many_metadata')
    require(all(matches(k, NAME) for k in metadata), 'metadata_name')
    own = (obj['collection'], obj['partition'])
    if 'upstream' in obj:
        require((obj['upstream']['collection'], obj['upstream']['partition']) != own, 'upstream')  # rule 17
    layers = [item['depends_on'] for item in items if 'depends_on' in item]
    require(not layers or 'upstream' in obj, 'depends_on')  # rule 18
    require(all(names == sorted(set(names)) for names in layers), 'depends_order')  # rule 19
    heads = [(entry['collection'], entry['partition']) for entry in requires]
    require(own not in heads, 'requires_self')  # rule 20
    require(heads == sorted(set(heads)), 'requires_order')  # rule 21
    return obj


def stored_item(store, ref: str, item_id: str, objects: dict) -> dict:
    """Read the descriptor in canonical UTF-8 form (IDN-CAN-1, IDN-CAN-2)."""
    descriptor = store.descriptor(ref)
    require(descriptor is not None, 'object_not_found')
    data = canonical(descriptor).encode('utf-8')
    key = digest(data)
    require(key == ref, 'object_mismatch')
    objects[key] = (ref, data)
    return {'item_id': item_id, 'digest': key, 'size': len(data)}


def manifest_text(store, snapshot: str, partition: str, base: str, lock: str, objects: dict,
                  requires: list | None = None) -> str:
    """List the snapshot members and the stored build lock in ascending item_id order.

    A manifest without requires does not have the field, so it keeps its bytes and its reference.
    """
    snap = store.descriptor(snapshot)
    members = {ref for field in MEMBERS for ref in snap.get(field, [])}
    items = [stored_item(store, ref, 'member.' + ref.removeprefix('sha256:'), objects) for ref in sorted(members)]
    items.append(stored_item(store, lock, 'inputs.lock', objects))
    obj = {'format': 'entelos.content/1', 'collection': snap['collection'], 'partition': partition,
           'base': base, 'items': sorted(items, key=lambda item: item['item_id'])}
    if requires:
        obj['requires'] = requires
    return json.dumps(obj, separators=(',', ':'))


def resolve(record: dict, record_kind: str | None, manifests: dict, consumer: dict) -> dict:
    """Check record rules 1 to 8, then resolve each dependency. Refuse before any store call.

    candidate.ref -> manifest -> inputs.lock -> stored lock bytes and reference.
    candidate.ref -> consumer candidate; base -> consumer published snapshot.
    decision_ref -> approval wrapper; report_ref -> report wrapper.
    requires -> the active candidates of the consumer. It selects no descriptor value.
    Receipt content stays in the producer. The wrappers contain only its record references.

    The caller gives consumer['active']: the subject 'content:<collection>/<partition>' of each head that it keeps,
    and the candidate reference that is active there. A head that is not in the table has no active candidate.
    The caller must keep this table current, and must not change it between resolve and the publish call.
    """
    check_record(record, record_kind)
    require(record['candidate']['kind'] == 'content', 'unsupported_candidate_kind')
    ref = record['candidate']['ref']
    require(ref in manifests, 'candidate_unknown')
    text = manifests[ref]
    require(digest(text.encode('utf-8')) == ref, 'candidate_mismatch')
    obj = check_manifest(text)
    for key in ('collection', 'partition', 'base'):
        require(obj[key] == record[key], key + '_mismatch')
    require(obj.get('requires') == record.get('requires'), 'requires_mismatch')
    locks = [item for item in obj['items'] if item['item_id'] == 'inputs.lock']
    require(len(locks) == 1, 'missing_lock')
    item = locks[0]
    stored = consumer['objects'].get(item['digest'])
    require(stored is not None, 'lock_not_found')
    lock, data = stored
    require(digest(data) == item['digest'] and len(data) == item['size'], 'lock_not_found')
    require(json_object(data.decode('utf-8')).get('kind') == 'build-lock', 'lock_kind')
    require(ref in consumer['candidates'], 'candidate_unknown')
    base = record['base']
    require(not base or base in consumer['published'], 'base_unknown')
    snapshot = consumer['published'][base] if base else None
    # A repeat of an earlier publication is safe, also after a later head (PUB-HED-5).
    repeat = ref in consumer['published']
    require(repeat or snapshot == consumer['head'], 'base_not_current')
    # The consumer check of requires (ACTIVATION.md). A consumer must accept a record that it already has, so a repeat
    # does not need it. The store does not publish a candidate two times (PUB-HED-5).
    active = consumer.get('active', {})
    for entry in record.get('requires', []):
        subject = 'content:' + entry['collection'] + '/' + entry['partition']
        require(repeat or active.get(subject) == entry['ref'], 'prerequisite_not_active')
    require(all(record[k] in consumer['receipts'] for k in ('decision_ref', 'report_ref')), 'receipt_unknown')
    out = {'descriptor_profile': BASE, 'kind': 'activation', 'candidate': consumer['candidates'][ref],
           'lock': lock, 'approval': consumer['receipts'][record['decision_ref']],
           'report': consumer['receipts'][record['report_ref']], 'partition': record['partition'],
           'effective_from': record['from'], 'effective_until': record['until'], 'request_key': record['request_key'],
           'producer': record['producer'], 'runner': record['runner'], 'approver': record['approver']}
    if base:
        out['base'] = snapshot
    return out
