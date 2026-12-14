"""Keep a table of room fees, and read the evidence of one cell (ADP-FTB-1 to ADP-FTB-6).

The synthetic page has the fees of three rooms. A producer admits one fact for each fee. The application declares
which fact gives which cell, and the adapter writes one table with the evidence of each cell.
"""
import base64
import hashlib
import json

from aavanam.admitted_table import cell_evidence, put_admitted_table
from aavanam.store import Store

PAGE = '''Room fees for one hour
Garden hall: weekday 20, weekend 26
Music room: weekday 12, weekend 18
Reading room: weekday 8, weekend 12
'''
FEES = [('Garden hall', 20, 26), ('Music room', 12, 18), ('Reading room', 8, 12)]


def sha256(data: bytes) -> str:
    return 'sha256:' + hashlib.sha256(data).hexdigest()


def admitted_item(room: str, day: str, fee: int) -> dict:
    """One fact of the producer, with the span of its text. A real producer also keeps the receipt."""
    quote = f'{day} {fee}'
    start = PAGE.index(quote, PAGE.index(f'{room}:'))
    page = sha256(PAGE.encode('utf-8'))
    return {'field': f'{room} {day}', 'value': fee, 'document_digest': page, 'text_digest': page,
            'span': {'start': start, 'end': start + len(quote)}, 'receipt_digest': sha256(f'{room} {day}'.encode('utf-8'))}


def main() -> None:
    items, cells = [], []
    for room, weekday, weekend in FEES:
        for day, fee in (('weekday', weekday), ('weekend', weekend)):
            cells.append({'row': room, 'column': day, 'item': len(items)})
            items.append(admitted_item(room, day, fee))
    table = {'key': 'room', 'columns': ['weekday', 'weekend'], 'rows': [room for room, _, _ in FEES], 'cells': cells}

    store = Store()
    store.section('room-fees', 'serving')
    store.section('room-fees-evidence', 'evidence')
    page = PAGE.encode('utf-8')
    labels = dict(source=page, reading=page, source_media_type='text/plain', source_locator='https://example.org/rooms',
                  producer='example/page-reader/v1', native_scheme='example/admitted-citation/v1',
                  serving='room-fees', evidence='room-fees-evidence')
    serving, evidence, resource = put_admitted_table(store, json.dumps(items), table, **labels)

    context = store.call('open_context', {'roots': [serving, evidence]})['context']
    key = {'room': 'Reading room'}
    found = store.call('query_data', {'context': context, 'resources': [resource], 'where': key})
    print('row', json.dumps(found['items'][0]['rows'][0], sort_keys=True))
    for item in cell_evidence(store, context, resource, key, 'weekend')['items']:
        excerpt = store.call('read', {'context': context, 'ref': item['supports']})['items'][0]
        print('evidence of', item['column'], repr(base64.b64decode(excerpt['data']).decode('utf-8')))

    try:
        put_admitted_table(store, json.dumps(items), {**table, 'cells': cells[:-1]}, **labels)
    except ValueError as error:
        print('refused:', error)


if __name__ == '__main__':
    main()
