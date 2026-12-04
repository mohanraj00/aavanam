"""The stale inputs of a lock in a later read context (CHG-STL-1 to CHG-STL-7, #201)."""
from __future__ import annotations

import contextlib
import unittest

from support import BASE, Store, payload, put_ref


def artifact(store, logical_id: str, text: str) -> str:
    obj, data = payload(text)
    return put_ref(store, {'descriptor_profile': BASE, 'kind': 'artifact', 'artifact_type': 'sample/document/v1',
                           'logical_id': logical_id, 'payload': obj}, data)


def unit_snapshot(store, bindings: dict, collection: str = 'sample-manual', logical_id: str = 'bindings:manual') -> tuple[str, str, str]:
    """A BindingSet with the logical ID, its unit and a snapshot. Return the BindingSet, the snapshot
    and a read context with the snapshot as its root."""
    bset = put_ref(store, {'descriptor_profile': BASE, 'kind': 'binding-set', 'logical_id': logical_id, 'bindings': bindings})
    unit = put_ref(store, {'descriptor_profile': BASE, 'kind': 'knowledge-unit', 'binding_set': bset})
    snap = store.call('create_snapshot', {'collection': collection, 'units': [unit]})
    assert snap['status'] == 'ok', snap
    root = snap['items'][0]['ref']
    opened = store.call('open_context', {'roots': [root]})
    assert opened['status'] == 'ok', opened
    return bset, root, opened['context']


def changes(result: dict) -> list[tuple]:
    return [(i['ref'], i['kind'], i['change'], tuple(i.get('revisions', ()))) for i in result['items']]


class StaleInputsTest(unittest.TestCase):
    def setUp(self):
        self.store = Store(debug=True)
        self.addCleanup(self.store.close)
        s = self.store
        self.a1 = artifact(s, 'doc:pump', 'Check the pump seal every week.\n')
        self.b = artifact(s, 'doc:valve', 'Open the valve slowly.\n')
        self.bs1, _, self.c1 = unit_snapshot(s, {'pump': self.a1, 'valve': self.b})
        made = s.call('execution_inputs', {'context': self.c1, 'binding_set': self.bs1, 'consumer': 'sample-index',
                                           'completeness': 'aavanam/closure-only/v1'})
        self.assertEqual(made['status'], 'ok', made)
        self.lock = made['lock']
        self.a2 = artifact(s, 'doc:pump', 'Check the pump seal every day.\n')
        self.c = artifact(s, 'doc:filter', 'Change the filter each month.\n')
        self.bs2, self.s2, self.c2 = unit_snapshot(s, {'pump': self.a2, 'filter': self.c})

    def call(self, context: str, lock: str) -> dict:
        return self.store.call('stale_inputs', {'context': context, 'lock': lock})

    def test_the_same_context_gives_no_items(self):
        result = self.call(self.c1, self.lock)
        self.assertEqual((result['status'], result['items']), ('ok', []))
        self.assertEqual(result['context'], self.c1)

    def test_a_later_context_gives_each_difference(self):  # CHG-STL-4 to CHG-STL-6
        result = self.call(self.c2, self.lock)
        self.assertEqual(result['status'], 'ok', result)
        want = sorted([(self.bs1, 'binding-set', 'revised', (self.bs2,)), (self.a1, 'artifact', 'revised', (self.a2,)),
                       (self.b, 'artifact', 'removed', ()), (self.c, 'artifact', 'added', ())])
        self.assertEqual(changes(result), want)

    def test_a_build_lock_has_its_inputs_as_roots(self):  # CHG-STL-3
        made = self.store.call('build_inputs', {'context': self.c1, 'inputs': [self.a1, self.b], 'consumer': 'sample-index',
                                                'completeness': 'aavanam/closure-only/v1'})
        result = self.call(self.c2, made['lock'])
        self.assertEqual(result['status'], 'not_found', result)  # the valve has no counterpart in the later context
        self.assertEqual([(r['code'], r['refs']) for r in result['reasons']], [('not_in_context', [self.b])])
        made = self.store.call('build_inputs', {'context': self.c1, 'inputs': [self.a1], 'consumer': 'sample-index',
                                                'completeness': 'aavanam/closure-only/v1'})
        self.assertEqual(changes(self.call(self.c2, made['lock'])), [(self.a1, 'artifact', 'revised', (self.a2,))])

    def test_the_lock_checks(self):  # CHG-STL-1, CHG-STL-2
        absent = 'sha256:' + '0' * 64
        for request, status, code in (({'context': self.c2, 'lock': absent}, 'not_found', 'unknown_ref'),
                                      ({'context': self.c2, 'lock': self.a1}, 'unsupported', 'unsupported_target_kind'),
                                      ({'context': self.c2}, 'failed', 'field_type'),
                                      ({'context': self.c2, 'lock': self.lock, 'limit': 1}, 'failed', 'field_type'),
                                      ({'context': self.c2, 'lock': 'pump'}, 'failed', 'field_type')):
            result = self.store.call('stale_inputs', request)
            self.assertEqual((result['status'], [r['code'] for r in result['reasons']], result['items']), (status, [code], []), request)

    def test_a_root_with_no_counterpart(self):  # CHG-STL-4
        other = artifact(self.store, 'doc:other', 'Other text.\n')
        _, _, context = unit_snapshot(self.store, {'other': other}, 'sample-other', 'bindings:other')
        result = self.call(context, self.lock)
        self.assertEqual((result['status'], result['items']), ('not_found', []))
        self.assertEqual([(r['code'], r['refs']) for r in result['reasons']], [('not_in_context', [self.bs1])])

    def test_two_counterparts_are_both_revisions(self):  # CHG-STL-4: the store selects no revision (IDN-LOG-3)
        bs3, s3, _ = unit_snapshot(self.store, {'pump': self.a1, 'valve': self.b, 'extra': self.c}, 'sample-one')
        two = self.store.call('open_context', {'roots': [s3, self.s2], 'skew_policy': 'permit'})
        self.assertEqual(two['status'], 'ok', two)
        result = self.call(two['context'], self.lock)
        want = sorted([(self.bs1, 'binding-set', 'revised', tuple(sorted([self.bs2, bs3]))),
                       (self.a2, 'artifact', 'added', ()), (self.c, 'artifact', 'added', ())])
        self.assertEqual(changes(result), want)  # the pump a1 is still in the closure, so a2 is a new object

    def test_a_removed_object_is_removed_and_the_walk_goes_through_it(self):  # CHG-STL-3, CHG-STL-5 rule 3, CHG-STL-6
        s = self.store
        text = 'Pump: check the seal. Fan: clean the blade.\n'
        src_obj, src_data = payload(text)
        src = put_ref(s, {'descriptor_profile': BASE, 'kind': 'source', 'payload': src_obj}, src_data)
        reading = put_ref(s, {'descriptor_profile': BASE, 'kind': 'reading', 'source': src, 'producer': 'sample/reader/v1',
                              'coverage_profile': 'sample/coverage/v1', 'payload': src_obj})
        ex_obj, ex_data = payload('check the seal.')
        excerpt = put_ref(s, {'descriptor_profile': BASE, 'kind': 'excerpt', 'parent': reading,
                              'ranges': [{'start': 6, 'end': 21}], 'payload': ex_obj}, ex_data)
        ev = put_ref(s, {'descriptor_profile': BASE, 'kind': 'evidence', 'subject': self.a1, 'supports': excerpt,
                         'origin': 'sample/editor/v1'})
        rs = put_ref(s, {'descriptor_profile': BASE, 'kind': 'relation-set', 'members': [ev]})
        made = s.call('create_snapshot', {'collection': 'sample-evidence', 'relation_sets': [rs]})
        root = made['items'][0]['ref']
        context = s.call('open_context', {'roots': [root]})['context']
        lock = s.call('build_inputs', {'context': context, 'inputs': [rs], 'consumer': 'sample-index',
                                       'completeness': 'aavanam/closure-only/v1'})
        self.assertEqual(lock['status'], 'ok', lock)
        self.assertEqual(s.call('remove', {'ref': excerpt, 'reason': 'sample removal'})['status'], 'ok')
        later = s.call('open_context', {'roots': [root]})['context']
        result = self.call(later, lock['lock'])
        # The reading and the source stay members: the walk goes through the removed excerpt (REL-RMV-8).
        self.assertEqual(changes(result), [(excerpt, 'excerpt', 'removed', ())])

    def test_max_refs_bounds_the_result(self):  # CHG-STL-1, CHG-STL-8
        call = lambda **extra: self.store.call('stale_inputs', {'context': self.c2, 'lock': self.lock, **extra})
        full = call()
        count = len(full['items']) + sum(len(i.get('revisions', ())) for i in full['items'])
        self.assertEqual(count, 6)  # four items and two revisions
        self.assertEqual(call(max_refs=count), full)
        self.assertEqual(call(max_refs=10000), full)  # the default
        over = call(max_refs=count - 1)
        self.assertEqual((over['status'], [r['code'] for r in over['reasons']], over['items']), ('failed', ['incomplete_result'], []))
        for value in (0, 10001, True, '6', None):
            result = call(max_refs=value)
            self.assertEqual((result['status'], [r['code'] for r in result['reasons']], result['items']),
                             ('failed', ['field_type'], []), value)

    def test_the_store_does_not_change(self):  # CHG-STL-7
        before = self.store.db.execute('SELECT count(*) FROM objects').fetchone()
        self.call(self.c2, self.lock)
        self.assertEqual(self.store.db.execute('SELECT count(*) FROM objects').fetchone(), before)


if __name__ == '__main__':
    unittest.main()
