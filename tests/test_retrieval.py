"""The retrieval index rules of document 24 that the vectors do not express: the example of issue 45, a store with
no profile, a layered context, a store file that opens again, the order of items with no logical ID, the work of a
search on units that share one closure, and the form check of vectors whose bytes an import did not have."""
import base64
import hashlib
import json
import sqlite3
import tempfile
import unittest
from pathlib import Path

from support import BASE, Store, payload, put, put_ref

from aavanam.jsontext import canonical, revision

COLLECTION = 'sample-notes'
INDEX = 'aavanam/semantic-index/v1'
METHOD = 'aavanam/hashed-terms/v1'


def desc(kind, **fields):
    return {'descriptor_profile': BASE, 'kind': kind, **fields}


def unit(store, text, name=None, data=None):
    """A unit with one note. `data` gives the bytes of a note that is not UTF-8 text."""
    if data is None:
        obj, bytes_of = payload(text)
    else:
        key = 'sha256:' + hashlib.sha256(data).hexdigest()
        obj, bytes_of = {'digest': key, 'media_type': 'text/plain', 'size': len(data)}, {key: base64.b64encode(data).decode()}
    note = put_ref(store, desc('artifact', artifact_type='sample/note/v1', payload=obj), bytes_of)
    binding = put_ref(store, desc('binding-set', parameters={'text': text}))
    return put_ref(store, desc('knowledge-unit', binding_set=binding, narratives=[note], **({'logical_id': name} if name else {})))


def snapshot(store, units, collection=COLLECTION):
    result = store.call('create_snapshot', {'collection': collection, 'units': sorted(units)})
    assert result['status'] == 'ok', result
    return result['items'][0]['ref']


def index(store, snap, dimensions=65536):
    return put_ref(store, desc('retrieval-index', snapshot=snap, method=METHOD, parameters={'dimensions': dimensions}))


def opened(store, *roots, **fields):
    result = store.call('open_context', {'roots': list(roots), **fields})
    assert result['status'] == 'ok', result
    return result['context']


def codes(result):
    return result['status'], [r['code'] for r in result['reasons']]


class ExampleTest(unittest.TestCase):
    def test_the_example_of_the_issue_gives_five_items_of_one_snapshot(self):  # IDX-SRC-10, IDX-SRC-6
        store = Store(debug=True)
        units = [unit(store, f'Torque note {n}: tighten bolt {n} of the frame.', f'note-{n:02}') for n in range(30)]
        snap = snapshot(store, units)
        idx = index(store, snap)
        context = opened(store, snap, idx)
        before = store.fingerprint()
        result = store.call('semantic_search', {'context': context, 'index': idx, 'query': 'tighten bolt 7', 'limit': 5})
        self.assertEqual(codes(result), ('partial', ['bounds_reached']))  # 30 items match, and the limit is a declared bound
        self.assertEqual([i['logical_id'] for i in result['items']], ['note-07', 'note-00', 'note-01', 'note-02', 'note-03'])
        self.assertEqual([i['score'] for i in result['items']], [3, 2, 2, 2, 2])
        for i in result['items']:
            self.assertEqual((i['snapshot'], i['index'], i['kind']), (snap, idx, 'knowledge-unit'))
            self.assertEqual(store.descriptor(i['ref'])['logical_id'], i['logical_id'])  # the revision of the item
        full = store.call('semantic_search', {'context': context, 'index': idx, 'query': 'tighten bolt 7'})
        self.assertEqual((codes(full), len(full['items'])), (('ok', []), 30))
        self.assertEqual(full['items'][:5], result['items'])
        self.assertEqual(store.fingerprint(), before)  # IDX-SRC-11: a search does not change the store
        store.close()

    def test_items_with_no_logical_id_come_after_the_others_in_one_score(self):  # IDX-SRC-6
        store = Store(debug=True)
        named = unit(store, 'Clean the lens.', 'lens')
        others = [unit(store, 'Clean the mirror.'), unit(store, 'Clean the prism.')]
        snap = snapshot(store, [named, *others])
        idx = index(store, snap)
        result = store.call('semantic_search', {'context': opened(store, idx), 'index': idx, 'query': 'clean'})
        self.assertEqual([(i['ref'], i['logical_id']) for i in result['items']], [(named, 'lens'), *((r, None) for r in sorted(others))])
        store.close()

    def test_a_word_comparison_is_a_byte_comparison(self):  # IDX-MTH-4, CRD-TXT-3: only A to Z have a folded form
        store = Store(debug=True)
        word = unit(store, 'bytes', 'cafe', data='Open the CAFé door.'.encode('utf-8'))
        raw = unit(store, 'raw', 'raw', data=b'\xff\xfe valve \xff')  # not UTF-8: the store reads bytes and does not decode them
        snap = snapshot(store, [word, raw])
        idx = index(store, snap)
        context = opened(store, idx)

        def found(query):
            return [i['logical_id'] for i in store.call('semantic_search', {'context': context, 'index': idx, 'query': query})['items']]

        self.assertEqual(found('café'), ['cafe'])
        self.assertEqual(found('CAFÉ'), [])  # the bytes of É are not the bytes of é
        self.assertEqual(found('VALVE'), ['raw'])
        store.close()

    def test_two_stale_indexes_give_two_reasons(self):  # IDX-LCK-2, IDX-STL-1
        store = Store(debug=True)
        first = unit(store, 'Check the belt.', 'belt')
        old, new = snapshot(store, [first]), snapshot(store, [first, unit(store, 'Check the chain.', 'chain')])
        stale = sorted([index(store, old), index(store, old, 8)])
        context = opened(store, new, *stale)
        request = {'context': context, 'binding_set': store.descriptor(first)['binding_set'], 'indexes': stale,
                   'consumer': 'sample-consumer', 'completeness': 'sample/declared/v1'}
        before = store.fingerprint()
        result = store.call('execution_inputs', request)
        self.assertEqual(codes(result), ('incompatible', ['index_stale', 'index_stale']))
        self.assertEqual([r['refs'] for r in result['reasons']], [[i, new] for i in stale])
        self.assertIsNone(result.get('lock'))
        self.assertEqual(store.fingerprint(), before)
        # A context of a different collection does not make the index stale.
        other = snapshot(store, [first], 'sample-other')
        ok = store.call('semantic_search', {'context': opened(store, other, stale[0]), 'index': stale[0], 'query': 'belt'})
        self.assertEqual((codes(ok), [i['logical_id'] for i in ok['items']]), (('ok', []), ['belt']))
        store.close()


class SharedClosureTest(unittest.TestCase):
    """N units share one relation set of N evidence records, so each unit closure has more than 2N objects."""

    @staticmethod
    def shared(store, n, outside=0):
        """The N units. The store also has `outside` units that are not in the snapshot and refer to the note
        that the queries match."""
        obj, data = payload('Source text.')
        source = put_ref(store, desc('source', payload=obj), data)
        reading = put_ref(store, desc('reading', source=source, producer='sample/reader/v1',
                                      coverage_profile='sample/coverage/v1', payload=obj), data)
        notes = []
        for k in range(n):
            obj, data = payload(f'Shared note word{k:04}.')
            notes.append(put_ref(store, desc('artifact', artifact_type='sample/note/v1', payload=obj), data))
        records = [put_ref(store, desc('evidence', subject=note, supports=reading, origin='sample/editor/v1')) for note in notes]
        shared = put_ref(store, desc('relation-set', members=sorted(records)))
        for k in range(outside):
            put_ref(store, desc('knowledge-unit', binding_set=put_ref(store, desc('binding-set', parameters={'outside': k})),
                                narratives=[notes[3]]))
        return [put_ref(store, desc('knowledge-unit', binding_set=put_ref(store, desc('binding-set', parameters={'k': k})),
                                    narratives=[notes[k]], relation_sets=[shared], logical_id=f'unit-{k:04}'))
                for k in range(n)]

    def work(self, n, outside=0):
        """The edges that a filtered search_text and a semantic_search read, the number of reads of the edges of
        the filtered search_text, and the results."""
        store = Store(debug=True)
        snap = snapshot(store, self.shared(store, n, outside))
        idx = index(store, snap)
        context = opened(store, snap, idx)
        count, reads = [0], [0]
        for name in ('targets', 'sources'):
            def counted(ref, read=getattr(store, name)):
                out = read(ref)
                count[0] += 1 + len(out)
                reads[0] += 1
                return out
            setattr(store, name, counted)
        found = store.call('search_text', {'context': context, 'query': 'word0003', 'filter': {'equals': {'part': 'seal'}}})
        text_work, text_reads, count[0] = count[0], reads[0], 0
        scored = store.call('semantic_search', {'context': context, 'index': idx, 'query': 'word0003'})
        store.close()
        return (text_work, count[0]), text_reads, found, scored

    def test_the_work_does_not_grow_with_n_squared(self):  # CRD-TXT-9, IDX-MTH-3
        (text20, semantic20), _, found20, scored20 = self.work(20)
        (text40, semantic40), _, found40, scored40 = self.work(40)
        # Each unit closure has each note, so each item has a score of 1 (IDX-SRC-6), and the filtered search
        # gives one item of no_metadata: no overlay gives a value (DSC-FLT-9).
        for found, scored, n in ((found20, scored20, 20), (found40, scored40, 40)):
            self.assertEqual(codes(found), ('unresolved', ['no_metadata']))
            self.assertEqual([i['status'] for i in found['items']], ['unresolved'])
            self.assertEqual((codes(scored), [i['score'] for i in scored['items']]), (('ok', []), [1] * n))
        # A walk of each unit closure reads about 4N squared edges: 3.7 times the work for 2 times the units.
        self.assertLess(text40, 2.2 * text20)
        self.assertLess(semantic40, 2.2 * semantic20)

    def test_units_outside_the_context_add_no_work(self):  # CRD-TXT-9, CTX-OPN-4
        (edges, _), reads, found, _ = self.work(20)
        (outside_edges, _), outside_reads, outside_found, _ = self.work(20, outside=40)
        self.assertEqual({**outside_found, 'context': None}, {**found, 'context': None})  # each store opens its own context
        # No read gives the edges of a unit outside the context, and no read gives a reference to such a unit.
        self.assertEqual((outside_reads, outside_edges), (reads, edges))

    def test_the_walk_back_goes_through_a_removed_object(self):  # CRD-TXT-9, REL-RMV-8
        """The evidence record in the relation set of a unit is removed. The closure of the unit keeps the subject of
        the record, a note, so the overlay of the unit keeps the note in a filtered search_text. A later `put` that adds
        the record again does not change the context (REL-RMV-13)."""
        store = Store(debug=True)
        obj, data = payload('Source text.')
        source = put_ref(store, desc('source', payload=obj), data)
        reading = put_ref(store, desc('reading', source=source, producer='sample/reader/v1',
                                      coverage_profile='sample/coverage/v1', payload=obj), data)
        obj, data = payload('Removed path word9999.')
        note = put_ref(store, desc('artifact', artifact_type='sample/note/v1', payload=obj), data)
        record = put_ref(store, desc('evidence', subject=note, supports=reading, origin='sample/editor/v1'))
        relations = put_ref(store, desc('relation-set', members=[record]))
        item = put_ref(store, desc('knowledge-unit', binding_set=put_ref(store, desc('binding-set')), relation_sets=[relations]))
        overlay = put_ref(store, desc('overlay', subject=item, origin='sample/editor/v1', values={'part': 'seal'}))
        made = store.call('create_snapshot', {'collection': COLLECTION, 'units': [item],
                                              'overlay_sets': [put_ref(store, desc('overlay-set', members=[overlay]))]})
        self.assertEqual(made['status'], 'ok', made)
        self.assertEqual(store.call('remove', {'ref': record, 'reason': 'sample request'})['status'], 'ok')
        context = opened(store, made['items'][0]['ref'])
        query = {'context': context, 'query': 'word9999'}
        for again in (False, True):
            if again:
                self.assertEqual(put_ref(store, desc('evidence', subject=note, supports=reading, origin='sample/editor/v1')), record)
            for value, refs in (('seal', [note]), ('gasket', [])):
                found = store.call('search_text', {**query, 'filter': {'equals': {'part': value}}})
                self.assertEqual((codes(found), [i.get('ref') for i in found['items']]), (('ok', []), refs), (again, value))
        store.close()


class ProfileTest(unittest.TestCase):
    def test_a_store_that_does_not_declare_the_profile_keeps_the_reserved_response(self):  # IDX-PRF-1, RSV-LST-4, RSV-RSP-1
        for profiles in ((), ('aavanam/layer/v1',)):
            store = Store(debug=True, profiles=profiles)
            first = unit(store, 'Check the belt.', 'belt')
            snap = snapshot(store, [first])
            context = opened(store, snap)
            before = store.fingerprint()
            result = store.call('semantic_search', {'context': context, 'index': snap, 'query': 'belt'})
            self.assertEqual(codes(result), ('unsupported', ['reserved_profile']))
            self.assertEqual(result['reasons'][0]['capabilities'], [INDEX])
            self.assertEqual(codes(put(store, desc('retrieval-index', snapshot=snap, method=METHOD, parameters={'dimensions': 8}))),
                             ('unsupported', ['unknown_kind']))
            lock = desc('build-lock', inputs=[first], consumer='sample-consumer', completeness='sample/declared/v1')
            self.assertEqual(codes(put(store, {**lock, 'indexes': [snap]})), ('failed', ['unknown_field']))
            request = {'context': context, 'inputs': [first], 'consumer': 'sample-consumer', 'completeness': 'sample/declared/v1'}
            self.assertEqual(store.call('build_inputs', {**request, 'indexes': []})['status'], 'failed')
            self.assertEqual(codes(store.call('open_context', {'roots': [snap], 'capabilities': [INDEX]})), ('unsupported', ['unsupported_profile']))
            listed = store.call('list_items', {'context': context, 'kinds': ['retrieval-index']})  # DSC-LST-1: not a registered kind
            self.assertEqual((codes(listed), listed['items']), (('unsupported', ['unknown_kind']), []))
            self.assertEqual(store.fingerprint(), before)
            self.assertNotIn(INDEX, store.capabilities)
            store.close()

    def test_a_store_with_the_profile_lists_the_indexes_of_a_context(self):  # IDX-PRF-2, DSC-LST-1
        store = Store(debug=True, profiles=(INDEX,))
        snap = snapshot(store, [unit(store, 'Check the belt.', 'belt')])
        idx = index(store, snap)
        listed = store.call('list_items', {'context': opened(store, idx), 'kinds': ['retrieval-index']})
        self.assertEqual((codes(listed), [(i['ref'], i['kind']) for i in listed['items']]), (('ok', []), [(idx, 'retrieval-index')]))
        self.assertEqual(codes(put(store, desc('layer', base=COLLECTION, scope='scope-1'))), ('unsupported', ['unknown_kind']))
        store.close()

    def test_a_layered_context_has_only_the_indexes_of_its_request(self):  # IDX-LAY-1, IDX-LAY-3, LYR-ISO-2, LYR-OPN-1
        store = Store(debug=True)
        base_unit = unit(store, 'Check the belt.', 'belt')
        base = snapshot(store, [base_unit])
        idx = index(store, base)
        layer = put_ref(store, desc('layer', base=COLLECTION, scope='scope-1', units=[unit(store, 'Check the belt each day.', 'belt')]))
        request = {'layer': {'ref': layer, 'scope': 'scope-1'}}
        self.assertEqual(codes(store.call('open_context', {'roots': [base, idx], **request})), ('failed', ['field_count']))
        context = opened(store, base, **request)
        result = store.call('semantic_search', {'context': context, 'index': idx, 'query': 'belt'})
        self.assertEqual((codes(result), result['items']), (('not_found', ['unknown_ref']), []))
        lock = store.call('build_inputs', {'context': context, 'inputs': [base], 'indexes': [idx], 'consumer': 'sample-consumer',
                                           'completeness': 'sample/declared/v1'})
        self.assertEqual(codes(lock), ('not_found', ['unknown_ref']))
        named = opened(store, base, indexes=[idx], **request)
        result = store.call('semantic_search', {'context': named, 'index': idx, 'query': 'belt'})
        self.assertEqual((codes(result), result['items']), (('ok', []), []))  # the layer replaces the one unit of the index
        self.assertEqual(codes(store.call('get', {'context': named, 'refs': [base_unit]})), ('not_found', ['unknown_ref']))
        store.close()


class WithheldVectorsTest(unittest.TestCase):
    """A bundle can withhold vectors of a wrong form. The search finds the form after the bytes arrive (IDX-VEC-5)."""

    def setUp(self):
        self.writer, self.target = Store(debug=True), Store(debug=True)
        self.addCleanup(self.writer.close)
        self.addCleanup(self.target.close)
        snap = snapshot(self.writer, [unit(self.writer, 'Check the belt.', 'belt')])
        key = bytes.fromhex(json.loads(canonical(self.writer.descriptor(snap)))['units'][0].removeprefix('sha256:'))
        self.good, self.bad = key + bytes([1, 255]), bytes(32) + bytes([1, 255])
        self.value = desc('retrieval-index', snapshot=snap, method='aavanam/supplied-vectors/v1', vectors=self.object(self.good),
                          parameters={'model': {'name': 'sample-model', 'digest': 'sample-digest-1'}, 'dimensions': 2,
                                      'element': 'int8', 'similarity': 'dot'})
        idx = put_ref(self.writer, self.value, self.sent(self.good))
        out = self.writer.call('export', {'context': opened(self.writer, idx), 'roots': [idx], 'permit': []})
        self.assertEqual(out['status'], 'ok', out)
        wrong = {**self.value, 'vectors': self.object(self.bad)}
        bundle = out['bundle']
        self.index, self.wrong = revision(wrong), wrong
        self.bundle = {**bundle, 'roots': [self.index],
                       'descriptors': [canonical(wrong) if json.loads(t)['kind'] == 'retrieval-index' else t for t in bundle['descriptors']],
                       'withheld': sorted({self.object(self.bad)['digest'], *bundle['withheld']} - {self.object(self.good)['digest']})}

    @staticmethod
    def object(data):
        return {'digest': 'sha256:' + hashlib.sha256(data).hexdigest(), 'media_type': 'application/octet-stream', 'size': len(data)}

    def sent(self, data):
        return {self.object(data)['digest']: base64.b64encode(data).decode()}

    def search(self):
        return self.target.call('semantic_search', {'context': opened(self.target, self.index), 'index': self.index,
                                                    'vector': [1, 1], 'model': 'sample-digest-1'})

    def carry(self):
        return put(self.target, desc('artifact', artifact_type='sample/data/v1', payload=self.object(self.bad)), self.sent(self.bad))

    def test_the_search_checks_the_form_of_bytes_that_arrive_after_the_import(self):  # IDX-VEC-5, IDX-SRC-9 steps 6 and 7
        self.assertEqual(codes(self.target.call('import', {'bundle': self.bundle})), ('ok', []))
        result = self.search()
        self.assertEqual((codes(result), result['items'], result['reasons'][0]['refs']), (('not_found', ['payload_missing']), [], [self.index]))
        self.assertEqual(codes(self.carry()), ('ok', []))  # the digest and the size agree, and no form check is deferred
        result = self.search()
        self.assertEqual((codes(result), result['items'], result['reasons'][0]['refs']), (('failed', ['payload_form']), [], [self.index]))
        self.assertEqual(codes(put(self.target, self.wrong)), ('failed', ['payload_form']))  # IDX-VEC-4: a write checks the form

    def test_an_import_checks_the_form_if_the_store_has_the_withheld_bytes(self):  # IDX-VEC-5, BUN-IMP-11
        self.assertEqual(codes(self.carry()), ('ok', []))
        before = self.target.fingerprint()
        self.assertEqual(codes(self.target.call('import', {'bundle': self.bundle})), ('failed', ['payload_form']))
        self.assertEqual(self.target.fingerprint(), before)


class FileTest(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()

    def tearDown(self):
        self.folder.cleanup()

    def filled(self, name):
        store = Store(str(Path(self.folder.name) / name))
        units = [unit(store, f'Seal note {n}: press seal {n} into the groove.', f'seal-{n}') for n in range(6)]
        snap = snapshot(store, units)
        return store, snap, index(store, snap)

    def test_a_rebuild_gives_the_same_items(self):  # IDX-DEF-5, IDX-SRC-11
        store, snap, idx = self.filled('one.db')
        request = {'index': idx, 'query': 'press seal 4 groove'}
        first = store.call('semantic_search', {'context': opened(store, snap, idx), **request})['items']
        self.assertEqual([i['score'] for i in first], [4, 3, 3, 3, 3, 3])
        store.close()
        # The file has no table of derived data: the index descriptor is the full record of the index.
        db = sqlite3.connect(str(Path(self.folder.name) / 'one.db'))
        tables = {name for (name,) in db.execute("SELECT name FROM sqlite_master WHERE type = 'table'")}
        db.close()
        self.assertFalse({t for t in tables if 'index' in t or 'term' in t or 'bucket' in t})
        again = Store(str(Path(self.folder.name) / 'one.db'))  # the same file, a new open
        self.assertEqual(again.call('semantic_search', {'context': opened(again, snap, idx), **request})['items'], first)
        again.close()
        other, snap_2, idx_2 = self.filled('two.db')  # a different file with the same snapshot
        self.assertEqual((snap_2, idx_2), (snap, idx))
        self.assertEqual(other.call('semantic_search', {'context': opened(other, idx), **request})['items'], first)
        other.close()


if __name__ == '__main__':
    unittest.main()
