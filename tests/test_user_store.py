"""Tests of the user store that a vector cannot express: two processes, a stop of a process, the file and the clock (document 28)."""
import base64
import json
import os
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from datetime import timedelta
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path[:0] = [str(ROOT / 'src'), str(ROOT / 'tools')]

import check_spec  # noqa: E402
from aavanam import Store, statuses, user  # noqa: E402
from aavanam.store import UnsupportedStore  # noqa: E402
from aavanam.user import UserStore, WrongStore  # noqa: E402

VALUE = 'a synthetic value that the erase removes'


def data(text: str) -> str:
    return base64.b64encode(text.encode()).decode()


def intent(request: str, text: str = 'input', affects=()) -> dict:
    return {'request': request, 'type': 'sample/request/v1', 'input': data(text), 'affects': list(affects), 'sources': []}


def commit(grant: str, request: str, writes=(), erases=(), how='none') -> dict:
    return {'grant': grant, 'request': request, 'intent': how, 'type': 'sample/decision/v1', 'decision': data('done'), 'sources': [],
            'writes': [{'key': k, 'expected': n, 'type': 'sample/text/v1', 'value': data(v), 'sources': []} for k, n, v in writes],
            'erases': [{'key': k, 'expected': n} for k, n in erases]}


def codes(result: dict) -> list[str]:
    return [r['code'] for r in result['reasons']]


# A program of a different process. It gets the path and one argument.
START = f'import sys; sys.path[:0] = [{str(ROOT / "src")!r}, {str(ROOT / "tests")!r}]\nimport os, json, test_user_store as t\nfrom aavanam.user import UserStore\npath, arg = sys.argv[1:]\n'


def program(body: str, path: str, arg: str = '') -> subprocess.Popen:
    return subprocess.Popen([sys.executable, '-B', '-c', START + body, path, arg], stdout=subprocess.PIPE, text=True)


class UserStoreTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.path = os.path.join(folder.name, 'user.sqlite')

    def open(self, **options) -> UserStore:
        store = UserStore(self.path, **options)
        self.addCleanup(store.close)
        return store

    def test_the_operations_are_the_table_of_document_28(self):  # USR-PRF-3
        rows = {row[0] for _, row in check_spec.profile_rows(check_spec.PROFILE_OPERATIONS, 3) if row[1] == '28'}
        self.assertEqual(set(user.FORMS), rows)
        self.assertEqual(statuses.BASE_OPERATIONS, set(check_spec.operations()))

    def test_each_operation_of_the_base_profile_is_refused_before_its_input(self):  # USR-PRF-4
        store = self.open()
        for operation in [*sorted(statuses.BASE_OPERATIONS), 'sample_operation']:
            for request in ({}, {'context': 'ctx-1'}, None, 7):
                before = store.fingerprint()
                result = store.call(operation, request)
                self.assertEqual((result['status'], codes(result), result['items'], store.fingerprint()),
                                 ('unsupported', [check_spec.user_refusal(operation)], [], before), operation)

    def test_a_store_of_the_base_profile_has_no_user_operation(self):  # USR-PRF-1
        device, writer = Store(role='device'), Store()
        self.addCleanup(device.close)
        self.addCleanup(writer.close)
        for store in (writer, device, device.output):
            for operation in user.FORMS:
                self.assertEqual(codes(store.call(operation, {})), ['unsupported_operation'])

    def test_a_store_opens_only_its_own_form(self):  # USR-ISO-3
        self.open().close()
        with open(self.path, 'rb') as f:
            before = f.read()
        for role in ({}, {'role': 'device'}):
            with self.assertRaises(UnsupportedStore):
                Store(self.path, **role)
        with open(self.path, 'rb') as f:
            self.assertEqual(f.read(), before)
        other = self.path + '-base'
        Store(other).close()
        with open(other, 'rb') as f:
            before = f.read()
        with self.assertRaises(WrongStore):
            UserStore(other)
        with open(other, 'rb') as f:
            self.assertEqual(f.read(), before)
        with self.assertRaises(WrongStore):
            UserStore(self.path + '-absent', create=False)
        self.assertFalse(os.path.exists(self.path + '-absent'))
        Path(self.path + '-text').write_text('not a database, but a text with some length')
        with self.assertRaises(WrongStore):
            UserStore(self.path + '-text')

    def test_the_state_stays_after_a_close(self):  # USR-ID-1, USR-ID-2
        store = self.open()
        grant = store.call('user_acquire', {'life': 60})['grant']
        self.assertEqual(store.call('user_commit', commit(grant, 'r', [('k', 0, 'v')]))['status'], 'ok')
        before, info = store.fingerprint(), store.call('user_info', {})
        store.close()
        again = self.open(create=False)
        self.assertEqual((again.fingerprint(), again.call('user_info', {})), (before, info))
        self.assertEqual(codes(again.call('user_acquire', {'life': 60})), ['writer_busy'])  # the grant is in the store

    def test_an_erase_leaves_no_bytes_in_the_file(self):  # USR-ERS-3
        store = self.open()
        grant = store.call('user_acquire', {'life': 60})['grant']
        store.call('user_intent', intent('r1', VALUE, ['k']))
        store.call('user_commit', commit(grant, 'r1', [('k', 0, VALUE), ('large', 0, VALUE * 1000)], how='stored'))
        self.assertIn(VALUE.encode(), Path(self.path).read_bytes())
        self.assertEqual(store.call('user_commit', commit(grant, 'r2', erases=[('k', 1), ('large', 1)]))['status'], 'ok')
        self.assertEqual(sorted(os.listdir(os.path.dirname(self.path))), ['user.sqlite'])
        self.assertNotIn(VALUE.encode(), Path(self.path).read_bytes())
        self.assertNotIn(data(VALUE).encode(), Path(self.path).read_bytes())

    def test_intents_of_many_processes_have_no_gap(self):  # USR-REQ-4, USR-PRF-8
        self.open()
        body = "s = UserStore(path)\nprint(json.dumps([s.call('user_intent', t.intent(f'{arg}-{n}'))['items'][0]['number'] for n in range(25)]))"
        runs = [program(body, self.path, str(n)) for n in range(4)]
        numbers = [json.loads(p.communicate(timeout=60)[0]) for p in runs]
        self.assertEqual(sorted(sum(numbers, [])), list(range(1, 101)))
        self.assertTrue(all(n == sorted(n) for n in numbers))
        self.assertEqual(self.open().call('user_info', {})['sequence'], 100)

    def test_one_of_many_processes_gets_an_expected_number(self):  # USR-REQ-9, USR-PRF-8
        # Each process puts the number in its input. After `number_moved`, it reads the last number again.
        self.open()
        body = ('''
s = UserStore(path)
for n in range(10):
    while True:
        number = s.call('user_info', {})['last_number'] + 1
        result = s.call('user_intent', {**t.intent(f'{arg}-{n}', f'event {number}'), 'number': number})
        if result['status'] == 'ok':
            break
        assert t.codes(result) == ['number_moved'], result
''')
        runs = [program(body, self.path, str(n)) for n in range(4)]
        self.assertEqual([p.communicate(timeout=60) and p.returncode for p in runs], [0] * 4)
        items = self.open().call('user_requests', {})['items']
        self.assertEqual([(i['number'], i['intent']['input']) for i in items], [(n, data(f'event {n}')) for n in range(1, 41)])
        # Four processes expect one number: exactly one gets it.
        body = "print(UserStore(path).call('user_intent', {**t.intent('last-' + arg), 'number': 41})['status'])"
        runs = [program(body, self.path, str(n)) for n in range(4)]
        self.assertEqual(sorted(p.communicate(timeout=60)[0].strip() for p in runs), ['incompatible'] * 3 + ['ok'])

    def test_one_process_of_many_gets_the_role(self):  # USR-WRT-1, USR-PRF-8
        self.open()
        runs = [program("print(UserStore(path).call('user_acquire', {'life': 60})['status'])", self.path) for _ in range(4)]
        self.assertEqual(sorted(p.communicate(timeout=60)[0].strip() for p in runs), ['incompatible'] * 3 + ['ok'])

    def test_a_stop_in_a_commit_leaves_the_state_before_it(self):  # USR-CMT-8
        store = self.open()
        grant = store.call('user_acquire', {'life': 600})['grant']
        store.call('user_commit', commit(grant, 'r1', [('k', 0, VALUE)]))
        before = store.fingerprint()
        store.close()
        # `find` is the last read of a commit, after each write. `remove` starts after the walk of the erase.
        for place in ('advance', 'remove', 'find'):
            body = (f"s = UserStore(path)\nreal, calls = s.{place}, []\ndef stop(*a):\n    calls.append(a)\n"
                    f"    if {place!r} != 'find' or len(calls) == 2:\n        os._exit(9)\n    return real(*a)\n"
                    f"s.{place} = stop\ns.call('user_commit', t.commit(arg, 'r2', [('n', 0, 'new')], [('k', 1)]))\nprint('not stopped')")
            process = program(body, self.path, grant)
            self.assertEqual((process.communicate(timeout=60)[0], process.returncode), ('', 9), place)
            again = UserStore(self.path)
            self.assertEqual(again.fingerprint(), before, place)
            again.close()
        # A stop after the commit, before the answer: the retry gives the receipt (USR-CMT-4).
        body = "UserStore(path).call('user_commit', t.commit(arg, 'r2', [('n', 0, 'new')], [('k', 1)]))\nos._exit(9)"
        process = program(body, self.path, grant)
        self.assertEqual((process.communicate(timeout=60)[0], process.returncode), ('', 9))
        item = self.open().call('user_commit', commit(grant, 'r2', [('n', 0, 'new')], [('k', 1)]))['items'][0]
        self.assertEqual((item['status'], item['repeated'], item['receipt']['sequence']), ('ok', True, 2))

    def test_a_stop_in_a_large_commit_leaves_the_state_before_it(self):  # USR-CMT-8
        # The commit is larger than the page cache of SQLite, so the stop leaves a rollback journal to apply.
        store = self.open()
        grant = store.call('user_acquire', {'life': 600})['grant']
        self.assertEqual(codes(store.call('user_commit', commit(grant, 'r1', [('k', 0, 'old')]))), [])
        before = store.fingerprint()
        store.close()
        body = ("s = UserStore(path)\nreal = s.db\nclass Stop:\n    def __getattr__(self, name):\n        return getattr(real, name)\n"
                "    def execute(self, sql, *a):\n        if sql == 'COMMIT':\n            os._exit(9)\n        return real.execute(sql, *a)\n"
                "s.db = Stop()\ns.call('user_commit', t.commit(arg, 'r2', [('k', 1, 'x' * 9_000_000), ('n', 0, 'x' * 9_000_000)]))\nprint('not stopped')")
        run = program(body, self.path, grant)
        self.assertEqual((run.communicate()[0], run.returncode), ('', 9))
        self.assertTrue(Path(self.path + '-journal').stat().st_size)
        self.assertGreater(Path(self.path).stat().st_size, 9_000_000)
        again = self.open()
        self.assertEqual(again.fingerprint(), before)
        again.close()

    def test_a_refused_open_leaves_a_journal(self):  # USR-ISO-3
        other = self.path + '-other'
        db = sqlite3.connect(other, isolation_level=None)
        for statement in ('PRAGMA user_version = 7', 'CREATE TABLE notes (v BLOB)', 'INSERT INTO notes VALUES (zeroblob(9000000))',
                          'BEGIN', 'UPDATE notes SET v = randomblob(9000000)'):
            db.execute(statement)
        stopped = other + '-stopped'  # the files of a process that stopped here
        files = {stopped + end: Path(other + end).read_bytes() for end in ('', '-journal')}
        db.close()
        for name, content in files.items():
            Path(name).write_bytes(content)
        with self.assertRaises(WrongStore):
            UserStore(stopped)
        self.assertEqual({name: Path(name).read_bytes() for name in files}, files)

    def test_a_clock_that_goes_back(self):  # USR-WRT-5
        store = self.open()
        base = store.clock
        now = [0]
        store.clock = lambda: base() + timedelta(seconds=now[0])
        grant = store.call('user_acquire', {'life': 60})['grant']
        now[0] = 100
        self.assertEqual(codes(store.call('user_commit', commit(grant, 'r'))), ['writer_lost'])
        now[0] = 0  # the store recorded the end, so the grant does not get the role back
        self.assertEqual(codes(store.call('user_commit', commit(grant, 'r'))), ['writer_lost'])
        grant = store.call('user_acquire', {'life': 60})['grant']
        now[0] = 100  # an intent with the grant also records the end (USR-REQ-10)
        self.assertEqual(codes(store.call('user_intent', {**intent('i'), 'grant': grant})), ['writer_lost'])
        now[0] = 0
        self.assertEqual(codes(store.call('user_intent', {**intent('i'), 'grant': grant})), ['writer_lost'])
        grant = store.call('user_acquire', {'life': 60})['grant']
        now[0] = -10 ** 6
        self.assertEqual(codes(store.call('user_acquire', {'life': 60})), ['writer_busy'])
        now[0] += 61  # the life started again at the time that the last call found
        self.assertEqual(codes(store.call('user_commit', commit(grant, 'r'))), ['writer_lost'])

    def test_an_other_operation_does_not_change_a_life(self):  # USR-WRT-5, USR-WRT-8, USR-BAK-7
        store = self.open()
        base = store.clock()
        store.clock = lambda: base
        first = store.call('user_acquire', {'life': 60})
        renew = {'grant': first['grant'], 'life': 60}
        restore = {'key': base64.b64encode(bytes(32)).decode(), 'file': '', 'expected_store_id': 's', 'erase_list': [], 'newest_generation': 0}
        for other, later in ((100, 59), (-100, 118)):  # the renewal at 59 starts the life again
            store.clock = lambda: base + timedelta(seconds=other)
            told = store.call('user_supersede', {'store_id': first['store_id'], 'generation': first['generation']})
            self.assertEqual(told['status'], 'ok')
            self.assertEqual(codes(store.call('user_restore', restore)), ['store_not_empty'])
            store.clock = lambda: base + timedelta(seconds=later)
            self.assertEqual(store.call('user_acquire', renew)['status'], 'ok')

    def test_the_life_ends_at_its_last_second(self):  # USR-WRT-5
        store = self.open()
        start = store.clock()
        store.clock = lambda: start
        grant = store.call('user_acquire', {'life': 60})['grant']
        store.clock = lambda: start + timedelta(seconds=60, microseconds=-1)
        self.assertEqual(store.call('user_commit', commit(grant, 'r'))['status'], 'ok')
        store.clock = lambda: start + timedelta(seconds=60)
        self.assertEqual(codes(store.call('user_commit', commit(grant, 'r2'))), ['writer_lost'])

    def test_a_storage_error_has_no_values(self):  # USR-PRF-5, STS-MAL-1
        store = self.open()
        other = sqlite3.connect(self.path)
        other.execute('DROP TABLE revisions')
        other.close()
        result = store.call('user_get', {'reads': [{'key': 'k'}]})
        self.assertEqual((result['status'], codes(result), result['items'], result['store_id'], result['generation'], result['sequence']),
                         ('failed', ['storage_error'], [], None, None, None))
        self.assertEqual(store.call('user_info', {})['status'], 'ok')  # the connection stays usable

    def test_a_key_with_a_nul_character(self):  # USR-REC-1, USR-REC-5
        store = self.open()
        grant = store.call('user_acquire', {'life': 60})['grant']
        keys = ['a', 'a\0', 'a\0b', 'b']
        store.call('user_commit', commit(grant, 'r', [(k, 0, k) for k in reversed(keys)]))
        self.assertEqual([i['key'] for i in store.call('user_list', {})['items']], keys)
        self.assertEqual([i['key'] for i in store.call('user_list', {'prefix': 'a\0'})['items']], keys[1:3])
        self.assertEqual(codes(store.call('user_get', {'reads': [{'key': '\ud800'}]})), ['field_type'])


if __name__ == '__main__':
    unittest.main()
