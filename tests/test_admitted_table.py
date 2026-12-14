"""Check the table extension of admitted facts and the cell evidence helper (ADP-FTB-1 to ADP-FTB-6)."""
import base64
import copy
import json
import unittest
from unittest import mock

from support import ROOT, Store, canonical
from aavanam.admitted_table import cell_evidence, put_admitted_table
from aavanam.jsontext import digest, revision

DATA = json.loads((ROOT / 'tests/vectors/admitted-table.json').read_text(encoding='utf-8'))
SERVING, EVIDENCE = 'room-fees', 'room-fees-evidence'
LOCATOR = 'https://example.org/rooms'


def apply(base, changes):
    value = copy.deepcopy(base)
    for change in changes:
        *path, last = change['path'] if 'append' not in change else [*change['path'], None]
        target = value
        for step in path:
            target = target[step]
        if 'append' in change:
            target.append(change['append'])
        elif 'remove' in change:
            del target[last]
        else:
            target[last] = change['set']
    return value


class AdmittedTableTest(unittest.TestCase):
    def setUp(self):
        self.store = Store()
        self.addCleanup(self.store.close)
        self.store.section(SERVING, 'serving')
        self.store.section(EVIDENCE, 'evidence')

    def put(self, base, **overrides):
        page = base['page'].encode('utf-8')
        args = dict(source=page, reading=page, source_media_type='text/plain', source_locator=LOCATOR,
                    producer='example/page-reader/v1', native_scheme='example/admitted-citation/v1',
                    serving=SERVING, evidence=EVIDENCE)
        return put_admitted_table(self.store, json.dumps(base['items']), base['table'], **(args | overrides))

    def call(self, operation, **request):
        result = self.store.call(operation, request)
        self.assertEqual(result['status'], 'ok', result)
        return result

    def open(self, *roots):
        return self.call('open_context', roots=list(roots))['context']

    def read(self, context, ref):
        found, = self.call('read', context=context, ref=ref)['items']
        return found['descriptor'], None if found['data'] is None else base64.b64decode(found['data'])

    def evidence(self, context, resource, row, column=None):
        result = cell_evidence(self.store, context, resource, row, column)
        self.assertEqual(result['status'], 'ok', result)
        return result['items']

    def test_vectors(self):  # ADP-FACT-2, ADP-FTB-2, ADP-FTB-3, ADP-FTB-5
        # Expected outcomes are from the clauses, before an adapter run. Each refusal has a positive pair.
        by_id = {v['id']: v for v in DATA['vectors']}
        self.assertEqual(len(by_id), len(DATA['vectors']))
        for vector in DATA['vectors']:
            with self.subTest(vector=vector['id']):
                self.assertEqual(vector['provenance']['type'], 'spec')
                base = apply(DATA['base'], vector['changes'])
                if vector['expect'] == 'refused':
                    self.assertEqual(by_id[vector['pair']]['expect'], 'ok')
                    before = self.store.fingerprint()
                    with self.assertRaises(ValueError):
                        self.put(base)
                    self.assertEqual(self.store.fingerprint(), before)
                    continue
                self.assertEqual(vector['expect'], 'ok')
                serving, evidence, resource = self.put(base)
                context = self.open(serving, evidence)
                table, = self.call('query_data', context=context, resources=[resource],
                                   metadata=['source_locator'])['items']
                self.assertEqual(canonical(table['rows']), canonical(vector['rows']))
                self.assertEqual(table['metadata'], {'source_locator': LOCATOR})
                self.assertEqual(len(self.call('evidence', context=context, subject=resource)['items']),
                                 vector['evidence'])
                # Each value cell has evidence, and the key cell has none.
                for row in vector['rows']:
                    key = {'room': row['room']}
                    self.assertEqual({i['column'] for i in self.evidence(context, resource, key)}, set(row) - {'room'})

    def test_each_cell_has_one_record_with_its_excerpt_and_its_identity(self):  # ADP-FTB-4, ADP-FTB-5
        base = DATA['base']
        serving, evidence, resource = self.put(base)
        context = self.open(serving, evidence)
        for item, cell in zip(base['items'], DATA['cells'], strict=True):
            found, = self.evidence(context, resource, cell['row'], cell['column'])
            record, _ = self.read(context, found['ref'])
            self.assertEqual(record['subject_selector'], {'selector_profile': 'aavanam/table-cell/v1',
                                                          'row': cell['row'], 'column': cell['column']})
            self.assertEqual(record['ext'], {'citation': {'selector_profile': 'aavanam/nfc-text/v1', **item['span']},
                                             'receipt_digest': item['receipt_digest']})
            excerpt, quote = self.read(context, found['supports'])
            self.assertEqual(quote.decode('utf-8'), cell['excerpt'])
            self.assertEqual(excerpt['ranges'], [dict(zip(('start', 'end'), cell['bytes']))])
            self.assertEqual(self.read(context, excerpt['parent'])[1].decode('utf-8'), base['page'])
        root, _ = self.read(context, evidence)
        identities = {self.read(context, m)[0]['native_id'] for m in root['native_mappings']}
        self.assertEqual(len(identities), len(base['table']['cells']))

    def test_the_document_digests_do_not_repeat_for_each_cell(self):
        page = DATA['base']['page'].encode('utf-8')
        with mock.patch('aavanam.admitted_table.digest', wraps=digest) as computed:
            self.put(DATA['base'])
        self.assertEqual([call.args[0] for call in computed.call_args_list], [page, page])

    def test_the_serving_root_has_no_evidence(self):  # ADP-FACT-5, PUB-SEC-4
        serving, _, resource = self.put(DATA['base'])
        context = self.open(serving)
        bundle = self.call('export', context=context, roots=[serving])['bundle']
        self.assertEqual({json.loads(d)['kind'] for d in bundle['descriptors']},
                         {'snapshot', 'knowledge-unit', 'binding-set', 'schema', 'data-resource', 'overlay-set', 'overlay'})
        self.assertEqual(self.evidence(context, resource, {'room': 'Music room'}), [])

    def test_the_order_of_the_rows_changes_the_table_and_not_the_selectors(self):  # ADP-FTB-4
        first = self.put(DATA['base'])
        turned = copy.deepcopy(DATA['base'])
        turned['table']['rows'].reverse()
        second = self.put(turned)
        self.assertNotEqual(first[2], second[2])
        selectors = []
        for serving, evidence, resource in (first, second):
            context = self.open(serving, evidence)
            items = self.call('evidence', context=context, subject=resource)['items']
            selectors.append({canonical(self.read(context, i['ref'])[0]['subject_selector']) for i in items})
        self.assertEqual(*selectors)

    def test_reads(self):  # ADP-FTB-6
        serving, evidence, resource = self.put(DATA['base'])
        context = self.open(serving, evidence)
        for read in DATA['reads']:
            with self.subTest(read=read['id']):
                items = self.evidence(context, resource, read['row'], read['column'])
                self.assertEqual({i['column']: self.read(context, i['supports'])[1].decode('utf-8') for i in items},
                                 read['excerpts'])
                self.assertEqual(len(items), len(read['excerpts']))

    def test_a_number_key_is_not_equal_to_a_string_or_a_boolean(self):  # ADP-FTB-6, DAT-TBL-2
        changes = next(v['changes'] for v in DATA['vectors'] if v['id'] == 'number-keys')
        serving, evidence, resource = self.put(apply(DATA['base'], changes))
        context = self.open(serving, evidence)
        self.assertEqual(len(self.evidence(context, resource, {'room': 1.0})), 2)
        self.assertEqual(self.evidence(context, resource, {'room': '1'}), [])
        self.assertEqual(self.evidence(context, resource, {'room': True}), [])

    def test_a_row_with_a_number_that_a_double_cannot_keep_is_refused(self):  # ADP-FTB-4, ADP-FTB-6
        changes = [{'path': ['table', 'rows'], 'set': [2**53, 1, 2]}]
        for number, key in enumerate([1, 1, 2, 2, 2**53, 2**53]):
            changes.append({'path': ['table', 'cells', number, 'row'], 'set': key})
        serving, evidence, resource = self.put(apply(DATA['base'], changes))
        context = self.open(serving, evidence)
        self.assertEqual(len(self.evidence(context, resource, {'room': 2**53})), 2)
        with self.assertRaises(ValueError):
            cell_evidence(self.store, context, resource, {'room': 2**53 + 1})

    def test_an_unknown_resource_gives_the_status_of_evidence(self):  # ADP-FTB-6, REL-EVD-1
        serving, evidence, _ = self.put(DATA['base'])
        result = cell_evidence(self.store, self.open(serving, evidence), 'sha256:' + '0' * 64, {'room': 'Music room'})
        self.assertEqual((result['status'], result['items']), ('not_found', []))
        self.assertEqual(result['reasons'][0]['code'], 'unknown_ref')

    def test_a_different_selector_gives_no_item_and_a_withdrawal_stays(self):  # ADP-FTB-6, REL-EVD-3
        serving, evidence, resource = self.put(DATA['base'])
        context = self.open(serving, evidence)
        row = {'room': 'Music room'}
        found, = self.evidence(context, resource, row, 'weekday')
        record, _ = self.read(context, found['ref'])
        root, _ = self.read(context, evidence)
        relations, _ = self.read(context, root['relation_sets'][0])
        whole = {k: v for k, v in record.items() if k != 'subject_selector'}
        position = {**record, 'subject_selector': {'selector_profile': 'aavanam/row/v1', 'index': 2}}
        base = {'descriptor_profile': 'aavanam/base/v1'}
        retraction = {**base, 'kind': 'retraction', 'target': found['ref'], 'origin': 'example/page-owner', 'reason': 'the page is out of date'}
        refs = [revision(value) for value in (whole, position, retraction)]
        more = {**relations, 'members': sorted(relations['members'] + refs)}
        snapshot = {**root, 'relation_sets': [revision(more)]}
        self.call('put', payloads={}, descriptors=[canonical(v) for v in (whole, position, retraction, more, snapshot)])
        context = self.open(serving, revision(snapshot))
        self.assertEqual(len(self.call('evidence', context=context, subject=resource)['items']), 9)
        items = self.evidence(context, resource, row, 'weekday')
        self.assertEqual([(i['relation'], i['ref']) for i in items], [('support', found['ref']), ('withdrawal', refs[2])])
        self.assertEqual([i['relation'] for i in self.evidence(context, resource, row, 'weekend')], ['support'])


if __name__ == '__main__':
    unittest.main()
