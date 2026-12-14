"""One table of admitted facts with the evidence of each cell (ADP-FTB-1 to ADP-FTB-6)."""
from __future__ import annotations

from .admitted import _Batch, _citations, _collections, _integer, _items, _name
from .jsontext import canonical, digest, is_ijson
from .store import COVERAGE, Store

PROFILE = 'aavanam/admitted-facts-table/v1'
CELL = 'aavanam/table-cell/v1'


def _key_value(value) -> bool:
    return _name(value) or (isinstance(value, (int, float)) and not isinstance(value, bool))


def _cells(table, items: list) -> dict[tuple[str, str], int]:
    """Check the declaration (ADP-FTB-2). Return the item position of each cell."""
    if not isinstance(table, dict) or set(table) != {'key', 'columns', 'rows', 'cells'}:
        raise ValueError('the table declaration needs key, columns, rows and cells')
    if not is_ijson(table):  # the canonical form changes a number that a double cannot keep
        raise ValueError('the table declaration must be I-JSON')
    key, columns, rows, cells = table['key'], table['columns'], table['rows'], table['cells']
    if not _name(key) or not isinstance(columns, list) or not columns or not all(_name(c) for c in columns):
        raise ValueError('the key and the value columns need names')
    if len({key, *columns}) != len(columns) + 1:
        raise ValueError('a column name occurs two times')
    if not isinstance(rows, list) or not rows or not all(_key_value(r) for r in rows):
        raise ValueError('each key value is a nonempty string or a number')
    names = {canonical(r) for r in rows}
    if len(names) != len(rows):
        raise ValueError('two key values are equal')
    if not isinstance(cells, list):
        raise ValueError('the cells must be a list')
    found = {}
    for cell in cells:
        if not isinstance(cell, dict) or set(cell) != {'row', 'column', 'item'}:
            raise ValueError('a cell needs a row, a column and an item')
        row, column, item = cell['row'], cell['column'], cell['item']
        if not _key_value(row) or canonical(row) not in names or not _name(column) or column not in columns:
            raise ValueError('a cell names a row or a column that is not in the table')
        if not _integer(item, 0, len(items) - 1):
            raise ValueError('a cell names an item that is not in the list')
        place = canonical(row), column
        if place in found:
            raise ValueError('two items give one cell')
        found[place] = item
    if len(found) != len(rows) * len(columns):
        raise ValueError('a cell of a value column has no item')
    if set(found.values()) != set(range(len(items))):
        raise ValueError('an admitted item gives no cell')
    if any(item['value'] is None for item in items):
        raise ValueError('an item with a null value gives no cell value')
    return found


def put_admitted_table(store: Store, items_json: str, table: dict, *, source: bytes, reading: bytes,
                       source_media_type: str, source_locator: str, producer: str, native_scheme: str,
                       serving: str, evidence: str) -> tuple[str, str, str]:
    """Write the admitted items of one document and reading pair as one table, in a single put.

    The items and the labels are those of `put_admitted_facts`. `table` is the declaration of
    ADP-FTB-2. Return the serving root, the evidence root and the data resource.
    """
    items = _items(items_json)
    _collections(store, serving, evidence,
                 (serving, evidence, source_media_type, source_locator, producer, native_scheme))
    # ADP-FACT-2, ADP-FTB-2: check the complete pair and the declaration before the put.
    text, citations = _citations(items, source, reading)
    found = _cells(table, items)
    key, columns, rows = table['key'], table['columns'], table['rows']

    batch = _Batch()
    add, payload = batch.add, batch.payload
    source_ref = add('source', payload=payload(source, source_media_type))
    reading_ref = add('reading', source=source_ref, producer=producer, coverage_profile=COVERAGE,
                      payload=payload(reading, 'text/plain'))
    # ADP-FTB-3: one resource for the whole table.
    names = [key, *columns]
    schema = add('schema', schema_profile=PROFILE,
                 payload=payload(canonical({'columns': names, 'key': [key]}).encode('utf-8'), 'application/json'))
    values = [[row, *(items[found[canonical(row), c]]['value'] for c in columns)] for row in rows]
    resource = add('data-resource', schema=schema, data_profile='aavanam/table/v1',
                   payload=payload(canonical({'columns': names, 'key': [key], 'rows': values}).encode('utf-8'),
                                   'application/json'))
    overlay = add('overlay', subject=resource, origin=producer, values={'source_locator': source_locator})

    # ADP-FTB-5: one record for each value cell. The selector names the key value, not the row position.
    records, mappings = set(), set()
    # One pass over the document gives the digests and the byte offsets for all the cells.
    document, offsets, place, size = [digest(source), digest(reading)], {}, 0, 0
    for start in sorted({citation['start'] for _, citation in citations}):
        size += len(text[place:start].encode('utf-8'))
        offsets[start], place = size, start
    for row in rows:
        for column in columns:
            item, citation = citations[found[canonical(row), column]]
            start, end = citation['start'], citation['end']
            byte_start = offsets[start]
            quote = text[start:end].encode('utf-8')
            excerpt = add('excerpt', parent=reading_ref, ranges=[{'start': byte_start, 'end': byte_start + len(quote)}],
                          payload=payload(quote, 'text/plain'))
            record = add('evidence', subject=resource, supports=excerpt, origin=producer,
                         subject_selector={'selector_profile': CELL, 'row': {key: row}, 'column': column},
                         ext={'citation': citation, 'receipt_digest': item['receipt_digest']})
            records.add(record)
            identity = canonical([*document, item['receipt_digest'], start, end,
                                  item['field'], item['value'], row, column])
            mappings.add(add('native-mapping', subject=record, native_scheme=native_scheme, native_id=identity,
                             checked={}))

    # ADP-FACT-5: the serving closure has no link to the citation records.
    unit = add('knowledge-unit', binding_set=add('binding-set', bindings={'table': resource}))
    serving_root = add('snapshot', collection=serving, units=[unit],
                       overlay_sets=[add('overlay-set', members=[overlay])])
    evidence_root = add('snapshot', collection=evidence, relation_sets=[add('relation-set', members=sorted(records))],
                        native_mappings=sorted(mappings))
    batch.put(store)
    return serving_root, evidence_root, resource


def cell_evidence(store, context: str, resource: str, row: dict, column: str | None = None) -> dict:
    """Give the `evidence` items of one row or of one cell of a table (ADP-FTB-6).

    `row` is the key of the row, for example `{'room': 'Music room'}`. Each support item also has
    its `column` and `supports`, the excerpt. A result with no items has no evidence in the context.
    """
    if not is_ijson(row):
        raise ValueError('the row must be I-JSON')
    result = store.call('evidence', {'context': context, 'subject': resource})
    if result['status'] != 'ok':
        return {**result, 'items': []}
    wanted, items, chosen = canonical(row), [], set()
    for item in result['items']:
        if item['relation'] != 'support':
            continue
        found = store.call('read', {'context': context, 'ref': item['ref']})
        if found['status'] != 'ok':
            return {**found, 'items': []}
        record = found['items'][0]['descriptor']
        cell = record.get('subject_selector', {})
        if (cell.get('selector_profile') != CELL or set(cell) != {'selector_profile', 'row', 'column'}
                or canonical(cell['row']) != wanted or column not in (None, cell['column'])):
            continue
        chosen.add(item['ref'])
        items.append({**item, 'column': cell['column'], 'supports': record['supports']})
    items += [item for item in result['items'] if item['relation'] == 'withdrawal' and item['target'] in chosen]
    return {**result, 'items': items}
