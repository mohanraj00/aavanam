"""The parts of a condition on the heads of other collections that a vector cannot express (PUB-CND-6 to PUB-CND-8,
PUB-RCP-5, PUB-REQ-1 to PUB-REQ-3, PUB-HED-7, PUB-HED-8, MIG-STG-8)."""
from __future__ import annotations

import json
import sqlite3
import sys
import tempfile
import threading
import unittest
from base64 import b64encode
from hashlib import sha256
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'src'))
from aavanam import Store  # noqa: E402

POLICY = 'sample-policy'


def schema(store, name):
    text = {'descriptor_profile': 'aavanam/base/v1', 'kind': 'schema', 'schema_profile': 'sample/schema/v1', 'logical_id': name}
    data = f'{{"fields": ["{name}"]}}'.encode()
    key = 'sha256:' + sha256(data).hexdigest()
    text['payload'] = {'digest': key, 'media_type': 'application/json', 'size': len(data)}
    out = store.call('put', {'descriptors': [json.dumps(text)], 'payloads': {key: b64encode(data).decode()}})
    return out['items'][0]['ref']


def snapshot(store, collection, name):
    return store.call('create_snapshot', {'collection': collection, 'schemas': [schema(store, name)]})['items'][0]['ref']


def receipt(store):
    data = b'{"decision": "accepted"}'
    key = 'sha256:' + sha256(data).hexdigest()
    text = {'descriptor_profile': 'aavanam/base/v1', 'kind': 'receipt', 'producer': 'example/board', 'subjects': [schema(store, 'subject')],
            'payload': {'digest': key, 'media_type': 'application/json', 'size': len(data)}}
    return store.call('put', {'descriptors': [json.dumps(text)], 'payloads': {key: b64encode(data).decode()}})['items'][0]['ref']


def candidate(store, snap, head=None, condition=None):
    request = {'snapshot': snap, 'policy': POLICY, 'expected_head': head}
    if condition is not None:
        request['expected_heads'] = condition
    out = store.call('create_candidate', request)
    if out['status'] != 'ok':
        raise AssertionError(out)
    return out['items'][0]['candidate']


def outcome(result):
    item = result['items'][0] if result['items'] else result
    return item['reasons'][0]['code'] if item['reasons'] else item['disposition']


def reads(candidate, receipt, activation, condition):
    """A validator that read each head of the condition."""
    return condition or True


class ExpectedHeadsTest(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.addCleanup(self.folder.cleanup)
        self.path = str(Path(self.folder.name) / 'store.sqlite')

    def open(self, validate=reads, required=None):
        store = Store(self.path)
        self.addCleanup(store.close)
        for collection, names in (required or {}).items():
            store.require_heads(collection, names)
        store.accept(POLICY, validate, heads=True)
        return store

    def publish(self, store, cand, rcpt):
        return outcome(store.call('publish', {'candidate': cand, 'receipt': rcpt}))

    def test_the_other_head_moves_during_the_validation(self):
        """The caller checks the heads, the validator accepts, and then a different open publishes (PUB-HED-8)."""
        for first_head in (False, True):  # the other collection has a head, or it gets its first head
            with self.subTest(first_head=first_head):
                store = self.open()
                name = f'terms-{first_head}'
                rcpt, expected = receipt(store), None
                if not first_head:
                    expected = snapshot(store, name, 'one')
                    self.assertEqual(self.publish(store, candidate(store, expected), rcpt), 'published')
                target = f'handbook-{first_head}'
                cand = candidate(store, snapshot(store, target, 'page'), None, {name: expected})
                other = self.open()
                move = candidate(other, snapshot(other, name, 'two'), expected)
                calls = []

                def validate(k, r, a, condition):
                    if k == cand:
                        calls.append(condition)
                        self.assertEqual(self.publish(other, move, rcpt), 'published')
                    return condition or True
                store.accept(POLICY, validate, heads=True)
                self.assertEqual(self.publish(store, cand, rcpt), 'other_head_moved')
                self.assertEqual(calls, [{name: expected}])
                self.assertIsNone(store.head(target))
                self.assertEqual(store.call('publications', {'collection': target})['items'], [])

    def test_opposite_conditions(self):
        """Two calls at the same time, each with the target of the other in its condition: the two calls end, and only
        one candidate publishes (PUB-HED-8)."""
        store = self.open()
        rcpt = receipt(store)
        cands = [candidate(store, snapshot(store, a, a), None, {b: None}) for a, b in (('left', 'right'), ('right', 'left'))]
        barrier = threading.Barrier(2, timeout=30)
        results = [None, None]

        def run(n):
            other = Store(self.path)
            other.accept(POLICY, lambda k, r, a, condition: barrier.wait() is not None and condition, heads=True)
            results[n] = self.publish(other, cands[n], rcpt)
            other.close()
        threads = [threading.Thread(target=run, args=(n,)) for n in (0, 1)]
        for t in threads:
            t.start()
        for t in threads:
            t.join(30)
        self.assertEqual(sorted(results), ['other_head_moved', 'published'])
        self.assertEqual(sum(store.head(c) is not None for c in ('left', 'right')), 1)

    def test_the_declaration_stays_and_grows(self):
        store = self.open(required={'handbook': ['terms']})
        with self.assertRaises(ValueError):  # PUB-REQ-1: after the first call
            store.call('publications', {'collection': 'handbook'})
            store.require_heads('handbook', ['more'])
        store.close()
        store = self.open(required={'handbook': 'notes'})  # PUB-REQ-2
        self.assertEqual(store.required_heads('handbook'), {'terms', 'notes'})
        for collection, names, error in ((None, ['a'], TypeError), ('a', [], TypeError), ('a', [1], TypeError), ('a', ['a'], ValueError)):
            with self.assertRaises(error):
                Store().require_heads(collection, names)

    def test_a_declaration_is_one_transaction(self):
        """A declaration that fails for one name keeps no name."""
        store = self.open()
        store.db.execute("CREATE TRIGGER stop BEFORE INSERT ON required_heads WHEN NEW.name = 'notes' "
                         "BEGIN SELECT RAISE(ABORT, 'stop'); END")
        with self.assertRaises(sqlite3.Error):
            store.require_heads('handbook', ['terms', 'notes'])
        self.assertEqual(store.required_heads('handbook'), set())

    def test_a_declaration_during_the_validation(self):
        store = self.open()
        rcpt, cand = receipt(store), candidate(store, snapshot(store, 'handbook', 'page'))

        def validate(k, r, a, condition):
            other = Store(self.path)
            other.require_heads('handbook', ['terms'])
            other.close()
            return True
        store.accept(POLICY, validate, heads=True)
        self.assertEqual(self.publish(store, cand, rcpt), 'condition_required')  # PUB-HED-7
        self.assertIsNone(store.head('handbook'))

    def test_a_validator_with_three_arguments(self):
        store = self.open()
        store.accept(POLICY, lambda k, r, a: True)  # the form of the releases before 1.4.0
        rcpt = receipt(store)
        plain = candidate(store, snapshot(store, 'notes', 'page'))
        self.assertEqual(self.publish(store, plain, rcpt), 'published')
        cand = candidate(store, snapshot(store, 'handbook', 'page'), None, {'terms': None})
        self.assertEqual(self.publish(store, cand, rcpt), 'condition_mismatch')  # PUB-RCP-5
        store.accept(POLICY, lambda k, r, a: {'terms': None})  # only True accepts in this form
        self.assertEqual(self.publish(store, cand, rcpt), 'receipt_rejected')

    def test_a_validator_cannot_change_the_condition(self):
        store = self.open()
        rcpt = receipt(store)
        cand = candidate(store, snapshot(store, 'handbook', 'page'), None, {'terms': None})

        def change(k, r, a, condition):
            condition.clear()
            return condition
        store.accept(POLICY, change, heads=True)
        self.assertEqual(self.publish(store, cand, rcpt), 'condition_mismatch')

    def test_an_earlier_program_does_not_see_the_candidate(self):
        """An earlier release reads only the table `candidates` (MIG-STG-8). Its gc_collect can remove the snapshot."""
        store = self.open()
        rcpt, snap = receipt(store), snapshot(store, 'handbook', 'page')
        cand = candidate(store, snap, None, {'terms': None})
        with sqlite3.connect(self.path) as db:
            self.assertEqual(db.execute('SELECT count(*) FROM candidates').fetchone(), (0,))
            db.execute('DELETE FROM objects WHERE ref = ?', (snap,))
        db.close()
        later = self.open()
        self.assertEqual(self.publish(later, cand, rcpt), 'unknown_candidate')
        self.assertIsNone(later.head('handbook'))
        self.assertEqual(later.call('gc_collect', {})['status'], 'ok')


if __name__ == '__main__':
    unittest.main()
