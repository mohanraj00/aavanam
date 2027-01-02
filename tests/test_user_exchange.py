"""A backup file of the user store goes from a device to the backend on PostgreSQL, and back (document 28, issue #322).

The test uses the two Go drivers. `make check-backend-pg` sets AAVANAM_USER_EXCHANGE=1. Other runs skip the test. The expected
results come from the clauses, not from a run.
"""
from __future__ import annotations

import base64
import os
import sys
import tempfile
import unittest

from support import ROOT

sys.path.insert(0, str(ROOT / 'conformance'))

from backend_adapter import USER_PROFILE, Driver, command  # noqa: E402

KEY = base64.b64encode(b'k' * 32).decode()


def encoded(text: str) -> str:
    return base64.b64encode(text.encode()).decode()


def write(key: str, expected: int, text: str) -> dict:
    return {'key': key, 'expected': expected, 'type': 'sample/text/v1', 'value': encoded(text), 'sources': []}


@unittest.skipUnless(os.environ.get('AAVANAM_USER_EXCHANGE') == '1', 'AAVANAM_USER_EXCHANGE is not 1')
class UserExchangeTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.drivers = {}
        for place, name, options in (('server', 'conform', ['--storage', 'pg']), ('device', 'device', [])):
            self.drivers[place] = Driver([*command(name, folder.name), *options])
            self.addCleanup(self.drivers[place].close)

    def call(self, place: str, operation: str, request: dict, expected: str = 'ok') -> dict:
        result = self.drivers[place].request({'cmd': 'call', 'store': 'user', 'op': operation, 'request': request})['result']
        self.assertEqual([r['code'] for r in result['reasons']] or [result['status']], [expected], (place, operation))
        return result

    def commit(self, place: str, grant: str, request: str, writes=(), erases=(), how: str = 'none') -> dict:
        return self.call(place, 'user_commit', {'grant': grant, 'request': request, 'intent': how, 'type': 'sample/decision/v1',
                                                'decision': encoded('done'), 'sources': [], 'writes': list(writes), 'erases': list(erases)})

    def state(self, place: str) -> list:
        """The records, the requests and the erase entries that the API gives."""
        keys = [{'key': i['key'], 'revision': r} for i in self.call(place, 'user_list', {'prefix': ''})['items'] for r in range(1, i['revision'] + 1)]
        reads = self.drivers[place].request({'cmd': 'call', 'store': 'user', 'op': 'user_get', 'request': {'reads': keys}})['result']
        return [reads['items'], *(self.call(place, o, {})['items'] for o in ('user_requests', 'user_erases'))]

    def test_a_backup_file_goes_to_the_other_place(self):  # USR-BAK-8, USR-BAK-11, USR-WRT-7
        for source, target in (('device', 'server'), ('server', 'device')):
            with self.subTest(source=source, target=target):
                for driver in self.drivers.values():
                    driver.request({'cmd': 'declare', 'profiles': [USER_PROFILE]})  # a new and empty store
                grant = self.call(source, 'user_acquire', {'life': 600})['grant']
                intent = {'type': 'sample/request/v1', 'input': encoded('input'), 'sources': []}
                self.call(source, 'user_intent', {**intent, 'request': 'r1', 'affects': ['note']})
                self.commit(source, grant, 'r1', [write('note', 0, 'north'), write('old', 0, 'first')], how='stored')
                self.commit(source, grant, 'r2', [write('note', 1, 'south')], [{'key': 'old', 'expected': 1}])
                self.call(source, 'user_intent', {**intent, 'request': 'open', 'affects': []})
                before = self.state(source)
                item = self.call(source, 'user_export', {'key': KEY})
                restore = {'key': KEY, 'file': item['items'][0]['file'], 'expected_store_id': item['store_id'], 'erase_list': [], 'newest_generation': 1}
                moved = self.call(target, 'user_restore', restore)
                self.assertEqual((moved['store_id'], moved['generation']['number']), (item['store_id'], 2))
                self.assertEqual([i['request'] for i in moved['items']], ['open'])
                self.assertEqual(self.state(target), before)
                self.assertEqual(base64.b64decode(self.call(target, 'user_get', {'reads': [{'key': 'note'}]})['items'][0]['value']), b'south')
                self.call(source, 'user_supersede', {'store_id': item['store_id'], 'generation': moved['generation']})
                self.call(source, 'user_acquire', {'life': 60}, 'store_superseded')
                self.commit(target, self.call(target, 'user_acquire', {'life': 60})['grant'], 'open', [write('note', 2, 'east')], how='stored')


if __name__ == '__main__':
    unittest.main()
