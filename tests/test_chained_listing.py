"""The listing calls of the chained-log adapter: object_keys, object_bytes and log_names (PRD-PRO-4, issue #273).

The rules are synthetic and use only the standard library. tests/test_groundgate_seam.py runs the same calls with
the rules of a pinned groundgate release.
"""
import base64
import hashlib
import json
import unittest
from types import SimpleNamespace

from support import Store

from aavanam.chained import ChainedLogStore

PRODUCER = 'example/run-writer'


class StoreError(Exception):
    pass


class NotFound(StoreError):
    pass


def key(kind: str, data: bytes) -> str:
    return 'sha256:' + hashlib.sha256(kind.encode('ascii') + b'\0' + data).hexdigest()


def jcs(value) -> str:
    return json.dumps(value, sort_keys=True, separators=(',', ':'), ensure_ascii=False)


RULES = SimpleNamespace(key=key, check_bytes=lambda kind, data: None, jcs=jcs,
                        LOGS={'answers': 2, 'events': 1, 'deleted': 0}, NotFound=NotFound, StoreError=StoreError)


def b64(data: bytes) -> str:
    return base64.b64encode(data).decode('ascii')


class ListingTest(unittest.TestCase):
    def setUp(self):
        self.store = Store()
        self.addCleanup(self.store.close)
        self.adapter = ChainedLogStore(self.store, PRODUCER, RULES)

    def raw(self, operation: str, **fields) -> dict:
        """A call of the store with no check of the adapter, as a different writer of the producer can make."""
        result = self.store.call(operation, {'producer': PRODUCER, **fields})
        self.assertEqual(result['status'], 'ok', result)
        return result

    def test_the_example_of_the_issue(self):  # PRD-LST-1, PRD-LST-2, PRD-RMV-3, PRD-PRO-4
        texts = [b'first page', b'second page', b'third page']
        keys = [self.adapter.put('text@1', t) for t in texts]
        event = key('event@1', b'run 1')
        self.adapter.append(('events', event), {'step': 'read'})
        self.adapter.append(('answers', keys[0], keys[1]), {'answer': 'confirm'})
        self.adapter.forget(keys[1], 'the tenant asked')
        self.assertEqual(self.adapter.object_keys(), (sorted([keys[0], keys[2]]), []))
        for k in (keys[0], keys[2]):
            self.assertEqual(self.adapter.object_bytes(k), self.adapter.get('text@1', k))
        self.assertEqual(self.adapter.log_names(),
                         ([('answers', keys[0], keys[1]), ('deleted',), ('events', event)], []))

    def test_an_empty_producer_has_no_keys_and_no_logs(self):  # PRD-LST-1, PRD-LST-2
        self.assertEqual(self.adapter.object_keys(), ([], []))
        self.assertEqual(self.adapter.log_names(), ([], []))

    def test_the_keys_are_in_order_and_a_bad_key_is_a_problem(self):  # PRD-LST-1, PRD-PRO-4
        high, low = 'sha256:' + 'f' * 64, 'sha256:' + '0' * 64
        for k in (high, 'not-a-key', low, 'sha256:' + 'A' * 64):
            self.raw('producer_put', key=k, data=b64(b'x'))
        keys, problems = self.adapter.object_keys()
        self.assertEqual(keys, [low, high])
        self.assertEqual(len(problems), 2)
        self.assertTrue(all('is not a store key' in p for p in problems))

    def test_an_unknown_or_removed_key_raises_not_found(self):  # PRD-OBJ-3, PRD-PRO-3
        k = self.adapter.put('text@1', b'a page')
        with self.assertRaises(NotFound):
            self.adapter.object_bytes(key('text@1', b'no such page'))
        self.adapter.forget(k, 'the tenant asked')
        with self.assertRaises(NotFound):
            self.adapter.object_bytes(k)
        self.assertEqual(self.adapter.object_keys(), ([], []))
        with self.assertRaises(ValueError):
            self.adapter.object_bytes('not-a-key')

    def test_object_bytes_does_not_need_the_kind(self):  # PRD-PRO-4
        k = self.adapter.put('policy@1', b'{"agree":1}')
        self.assertEqual(self.adapter.object_bytes(k), b'{"agree":1}')

    def test_a_store_that_gives_a_different_object_raises_store_error(self):  # PRD-PRO-3
        k = self.adapter.put('text@1', b'a page')

        class Other:
            def call(_, operation, request):
                result = self.store.call(operation, request)
                if operation == 'producer_get':
                    result['items'][0]['key'] = 'sha256:' + '1' * 64
                return result
        with self.assertRaises(StoreError):
            ChainedLogStore(Other(), PRODUCER, RULES).object_bytes(k)

    def test_the_log_names_are_in_order_and_a_bad_name_is_a_problem(self):  # PRD-LST-2, PRD-PRO-4
        a, b = 'sha256:' + 'a' * 64, 'sha256:' + 'b' * 64
        for log in (['events', b], ['events', a], ['answers', a, b], ['events'], ['other', a], ['deleted']):
            self.raw('producer_append', log=log, sequence=1, entry=b64(b'{}'))
        names, problems = self.adapter.log_names()
        self.assertEqual(names, [('answers', a, b), ('events', a), ('events', b)])
        self.assertEqual(len(problems), 3)  # a key is missing, an unknown word, a removal log that forget did not write
        self.adapter.forget(self.adapter.put('text@1', b'a page'), 'the tenant asked')
        self.assertEqual(self.adapter.log_names()[0], [('answers', a, b), ('deleted',), ('events', a), ('events', b)])

    def test_a_store_with_no_listing_raises_store_error(self):  # PRD-PRO-3, STS-MAL-5
        class Earlier:
            def call(_, operation, request):
                if operation in ('producer_keys', 'producer_logs'):
                    return {'status': 'unsupported', 'reasons': [{'code': 'unsupported_operation'}], 'items': []}
                return self.store.call(operation, request)
        adapter = ChainedLogStore(Earlier(), PRODUCER, RULES)
        for call in (adapter.object_keys, adapter.log_names):
            with self.assertRaises(StoreError):
                call()


if __name__ == '__main__':
    unittest.main()
