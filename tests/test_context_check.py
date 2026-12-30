"""The check of the stored descriptors of a read context and the limits of read_many: the parts that a vector
cannot express (CTX-CHK-1 to CTX-CHK-6, CRD-MANY-4, #331, #337)."""
from __future__ import annotations

import contextlib
import json
import tempfile
import unittest
from datetime import timedelta
from pathlib import Path

from support import BASE, Store, payload, put_ref

MISMATCH = [{'code': 'descriptor_mismatch', 'refs': [], 'capabilities': []}]


def artifact(store, name: str, text: str) -> str:
    obj, data = payload(text)
    return put_ref(store, {'descriptor_profile': BASE, 'kind': 'artifact', 'artifact_type': 'sample/document/v1',
                           'logical_id': name, 'payload': obj}, data)


def library(store, texts: dict) -> tuple[dict, str]:
    """A snapshot with one unit that binds one artifact for each text. Return the artifacts and the snapshot."""
    books = {name: artifact(store, name, text) for name, text in texts.items()}
    bset = put_ref(store, {'descriptor_profile': BASE, 'kind': 'binding-set', 'bindings': books})
    unit = put_ref(store, {'descriptor_profile': BASE, 'kind': 'knowledge-unit', 'binding_set': bset})
    made = store.call('create_snapshot', {'collection': 'sample-library', 'units': [unit]})
    assert made['status'] == 'ok', made
    return books, made['items'][0]['ref']


def damage(store, ref: str, text: str | None = None) -> str:
    """Replace the stored text of a descriptor, and drop the copies in memory. Return the old text."""
    old = store.db.execute('SELECT descriptor FROM objects WHERE ref = ?', (ref,)).fetchone()[0]
    store.db.execute('UPDATE objects SET descriptor = ? WHERE ref = ?', (text or old.replace('/v1"', '/v2"', 1), ref))
    store.cache.clear()
    return old


class ContextCheckTest(unittest.TestCase):
    def setUp(self):
        self.store = Store(debug=True)
        self.addCleanup(self.store.close)
        self.books, self.root = library(self.store, {'book:a': 'one\n', 'book:b': 'two\n'})
        self.context = self.open()

    def open(self, store=None, root=None) -> str:
        opened = (store or self.store).call('open_context', {'roots': [root or self.root]})
        self.assertEqual(opened['status'], 'ok', opened)
        return opened['context']

    def listing(self, context=None, store=None) -> dict:
        return (store or self.store).call('list_items', {'context': context or self.context, 'logical_ids': ['book:b']})

    def assertMismatch(self, result):
        self.assertEqual((result['status'], result['reasons'], result['items']), ('failed', MISMATCH, []), result)

    def test_a_failed_check_stays_for_the_life_of_the_context(self):
        old = damage(self.store, self.books['book:a'])
        self.assertMismatch(self.listing())
        damage(self.store, self.books['book:a'], old)  # a repaired descriptor does not change the outcome
        self.assertMismatch(self.listing())
        self.assertMismatch(self.store.call('search_text', {'context': self.context, 'query': 'one'}))
        for ref in self.books.values():  # an exact read does not need the check
            self.assertEqual(self.store.call('read', {'context': self.context, 'ref': ref})['status'], 'ok')
        self.assertEqual(self.listing(self.open())['status'], 'ok')  # a new context has a check of its own

    def test_the_second_listing_does_not_check_again(self):
        runs = []
        agrees = self.store.agrees
        self.store.agrees = lambda *a: runs.append(a[0]) or agrees(*a)
        for _ in range(2):
            self.assertEqual(self.listing()['status'], 'ok')
            self.assertEqual(self.store.call('search_text', {'context': self.context, 'query': 'one'})['status'], 'ok')
        self.assertEqual(runs, [self.context])

    def test_a_check_that_the_storage_stops_has_no_outcome(self):
        agrees = self.store.agrees
        self.store.debug = False
        self.store.agrees = lambda *a: 1 / 0
        self.assertEqual(self.listing()['reasons'][0]['code'], 'storage_error')
        self.store.agrees = agrees
        self.assertEqual(self.listing()['status'], 'ok')

    def test_a_lost_member_or_descriptor_fails_the_check(self):
        for table, column in (('context_members', 'ref'), ('objects', 'ref')):
            with self.subTest(table):
                context = self.open()
                self.store.db.execute(f'DELETE FROM {table} WHERE {column} = ?', (self.books['book:a'],))
                self.store.cache.clear()
                self.assertMismatch(self.listing(context))
                self.assertEqual(self.store.call('read', {'context': context, 'ref': self.books['book:b']})['status'], 'ok')

    def test_a_context_that_ends_during_the_check_is_expired(self):
        """A different open removes a member and ends the context (CTX-LIF-4) after this call read the members."""
        locate, agrees = self.store.locate, self.store.agrees

        def lose(run):
            def step(*a):
                self.store.db.execute('DELETE FROM contexts WHERE id = ?', (self.context,))
                self.store.db.execute('DELETE FROM objects WHERE ref = ?', (self.books['book:a'],))
                self.store.cache.clear()
                return run(*a)
            return step
        self.store.locate = lose(locate)
        self.assertEqual(self.store.call('read', {'context': self.context, 'ref': self.books['book:a']})['reasons'][0]['code'],
                         'context_expired')
        self.store.locate = locate
        artifact(self.store, 'book:a', 'one\n')
        self.context = self.open()
        self.store.agrees = lose(agrees)
        self.assertEqual(self.listing()['reasons'][0]['code'], 'context_expired')
        self.assertEqual(self.store.checks, {})

    def test_a_context_that_ends_after_the_last_read_of_the_check_is_expired(self):
        """Each descriptor agrees, but the context ended during the check. The check has no outcome (CTX-CHK-5)."""
        agrees = self.store.agrees

        def end(*a):
            answer = agrees(*a)
            self.store.db.execute('DELETE FROM contexts WHERE id = ?', (self.context,))
            return answer
        self.store.agrees = end
        self.assertEqual(self.listing()['reasons'][0]['code'], 'context_expired')
        self.assertEqual(self.store.checks, {})

    def test_a_life_that_ends_during_the_check_gives_context_expired(self):
        """The end of a declared life removes no row (CTX-LIF-2, CTX-CHK-5)."""
        clock, agrees = self.store.clock, self.store.agrees
        opened = self.store.call('open_context', {'roots': [self.root], 'life': 60})

        def late(*a):
            self.store.clock = lambda: clock() + timedelta(seconds=61)
            return agrees(*a)
        self.store.agrees = late
        self.assertEqual(self.listing(opened['context'])['reasons'][0]['code'], 'context_expired')
        self.assertEqual(self.store.checks, {})

    def test_a_member_with_no_descriptor_gives_an_item(self):
        self.store.db.execute('DELETE FROM objects WHERE ref = ?', (self.books['book:a'],))
        self.store.cache.clear()
        result = self.store.call('read_many', {'context': self.context, 'refs': list(self.books.values())})
        self.assertEqual([i['status'] for i in result['items']], ['failed', 'ok'])
        self.assertEqual(result['items'][0]['reasons'], [{'code': 'descriptor_mismatch', 'refs': [self.books['book:a']], 'capabilities': []}])

    def test_text_that_is_not_json_gives_a_typed_result(self):
        damage(self.store, self.books['book:a'], '{"kind":')
        self.assertMismatch(self.listing())
        self.assertEqual(self.store.call('read', {'context': self.context, 'ref': self.books['book:a']})['status'], 'failed')

    def test_a_removed_object_does_not_fail_the_check(self):
        s = self.store
        obj, data = payload('Clean the blade.')
        source = put_ref(s, {'descriptor_profile': BASE, 'kind': 'source', 'payload': obj}, data)
        reading = put_ref(s, {'descriptor_profile': BASE, 'kind': 'reading', 'source': source, 'producer': 'sample/reader/v1',
                              'coverage_profile': 'sample/coverage/v1', 'payload': obj}, data)
        excerpt = put_ref(s, {'descriptor_profile': BASE, 'kind': 'excerpt', 'parent': reading, 'ranges': [{'start': 0, 'end': 16}],
                              'payload': obj}, data)
        evidence = put_ref(s, {'descriptor_profile': BASE, 'kind': 'evidence', 'subject': self.books['book:a'], 'supports': excerpt,
                               'origin': 'sample/editor/v1'})
        relations = put_ref(s, {'descriptor_profile': BASE, 'kind': 'relation-set', 'members': [evidence]})
        root = s.call('create_snapshot', {'collection': 'sample-evidence', 'relation_sets': [relations]})['items'][0]['ref']
        self.assertEqual(s.call('remove', {'ref': excerpt, 'reason': 'sample request'})['status'], 'ok')
        context = self.open(root=root)
        ask = {'context': context, 'subject': self.books['book:a']}
        self.assertEqual(s.call('evidence', ask)['status'], 'ok')
        put_ref(s, {'descriptor_profile': BASE, 'kind': 'excerpt', 'parent': reading, 'ranges': [{'start': 0, 'end': 16}],
                    'payload': obj}, data)  # REL-RMV-13: a later put does not add it to the context
        s.checks.clear()
        self.assertEqual(s.call('evidence', ask)['status'], 'ok')
        # the object that only the removed object reaches is still a member that the check needs
        s.checks.clear()
        s.db.execute('DELETE FROM context_members WHERE context = ? AND ref = ?', (context, reading))
        self.assertMismatch(s.call('evidence', ask))

    def test_an_export_checks_its_base_context(self):
        books, second = library(self.store, {'book:b': 'two\n', 'book:c': 'three\n'})
        later = self.open(root=second)
        damage(self.store, self.books['book:a'])  # a member of the base context only
        ask = {'context': later, 'roots': [second], 'base_context': self.context}
        self.assertMismatch(self.store.call('export', ask))
        self.assertNotIn('bundle', self.store.call('export', ask))
        self.assertEqual(self.store.call('export', {'context': later, 'roots': [second]})['status'], 'ok')

    def test_a_new_open_of_the_store_checks_again(self):
        with tempfile.TemporaryDirectory() as folder:
            path = str(Path(folder) / 'store.sqlite')
            with contextlib.closing(Store(path, debug=True)) as store:
                books, root = library(store, {'book:a': 'one\n', 'book:b': 'two\n'})
                context = self.open(store, root)
                self.assertEqual(self.listing(context, store)['status'], 'ok')
                damage(store, books['book:a'])
            with contextlib.closing(Store(path, debug=True)) as store:
                self.assertMismatch(self.listing(context, store))


class ReadManyLimitTest(unittest.TestCase):
    """The payload sum and the descriptor sum of CRD-MANY-4 at their exact limit, 16777216 bytes."""

    def setUp(self):
        self.store = Store(debug=True)
        self.addCleanup(self.store.close)
        self.books, root = library(self.store, {'mib': 'x' * (1 << 20), 'byte': 'y'})
        self.context = self.store.call('open_context', {'roots': [root]})['context']

    def read(self, refs, **more) -> dict:
        return self.store.call('read_many', {'context': self.context, 'refs': refs, **more})

    def test_the_sum_counts_each_entry(self):
        mib, byte = self.books['mib'], self.books['byte']
        full = self.read([mib] * 16)
        self.assertEqual((full['status'], len(full['items'])), ('ok', 16))
        above = self.read([mib] * 16 + [byte])
        self.assertEqual((above['status'], [r['code'] for r in above['reasons']], above['items']), ('failed', ['incomplete_result'], []))
        self.assertEqual(self.read([mib] * 16 + [byte], descriptors_only=True)['status'], 'ok')

    def test_the_descriptor_sum_counts_each_entry(self):
        def note(size):  # an artifact whose canonical descriptor has `size` bytes
            desc = {'descriptor_profile': BASE, 'kind': 'artifact', 'artifact_type': 'sample/document/v1', 'logical_id': '', 'payload': payload('z')[0]}
            desc['logical_id'] = 'n' * (size - len(json.dumps(desc, separators=(',', ':'))))
            return put_ref(self.store, desc, payload('z')[1])
        notes = {'large': note(1 << 20), 'small': note(1 << 10)}
        bset = put_ref(self.store, {'descriptor_profile': BASE, 'kind': 'binding-set', 'bindings': notes})
        unit = put_ref(self.store, {'descriptor_profile': BASE, 'kind': 'knowledge-unit', 'binding_set': bset})
        root = self.store.call('create_snapshot', {'collection': 'sample-library', 'units': [unit]})['items'][0]['ref']
        self.context = self.store.call('open_context', {'roots': [root]})['context']
        for only in (True, False):
            with self.subTest(descriptors_only=only):
                full = self.read([notes['large']] * 16, descriptors_only=only)
                self.assertEqual((full['status'], len(full['items'])), ('ok', 16))
                above = self.read([notes['large']] * 16 + [notes['small']], descriptors_only=only)
                self.assertEqual((above['status'], [r['code'] for r in above['reasons']], above['items']), ('failed', ['incomplete_result'], []))

    def test_the_sum_does_not_count_an_item_that_is_not_ok(self):
        self.store.db.execute('DELETE FROM blobs WHERE digest = ?', (payload('y')[0]['digest'],))
        result = self.read([self.books['mib']] * 16 + [self.books['byte']])
        self.assertEqual((result['status'], result['items'][-1]['reasons'][0]['code']), ('partial', 'payload_missing'))


if __name__ == '__main__':
    unittest.main()
