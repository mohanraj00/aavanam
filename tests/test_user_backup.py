"""The backup file, the erase list and the restore of a user store, on the fixed files of conformance/user-backup/ (USR-BAK-1 to USR-BAK-15)."""
import base64
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parent.parent
sys.path[:0] = [str(ROOT / 'src')]

from aavanam import _user_backup as backup  # noqa: E402
from aavanam.user import UserStore, encoded  # noqa: E402

FOLDER = ROOT / 'conformance/user-backup'
CASES = json.loads((FOLDER / 'cases.json').read_text(encoding='utf-8'))
FILES = json.loads((FOLDER / 'files.json').read_text(encoding='utf-8'))
KEY, FILE_ID = (base64.b64decode(FILES['files'][0][f]) for f in ('key', 'file_id'))


def fixed(name: str) -> bytes:
    return (FOLDER / name).read_bytes()


def changed(case: dict) -> bytes:
    """The body of a case with its one fault."""
    text = fixed(case['body']).decode()
    if 'edit' in case:
        for old, new in zip(case['edit'][::2], case['edit'][1::2]):
            assert text.count(old) == 1, case['title']
            text = text.replace(old, new)
        return text.encode()
    lines = text.splitlines(keepends=True)
    if 'cut' in case:
        return ''.join(lines[:-case['cut']]).encode()
    a, b = case['swap']
    lines[a], lines[b] = lines[b], lines[a]
    return ''.join(lines).encode()


def inputs(case: dict) -> dict:
    return {'expected_store_id': 'store-a', 'erase_list': case.get('erase_list', []), 'newest_generation': case.get('newest_generation', 0)}


class UserBackupTest(unittest.TestCase):
    def store(self, **options) -> UserStore:
        store = UserStore(debug=True, **options)
        self.addCleanup(store.close)
        return store

    def exported(self, store: UserStore) -> bytes:
        """The body in the file of an export."""
        item = store.call('user_export', {'key': encoded(KEY)})['items'][0]
        return backup.opened(KEY, base64.b64decode(item['file']))

    def body(self, store: UserStore, generation: str, store_id: str | None = None) -> bytes:
        """The body with the names of the fixtures in the place of the random IDs."""
        facts = store.facts()
        out = self.exported(store).decode().replace(facts['generation']['id'], generation)
        return (out.replace(facts['store_id'], store_id) if store_id else out).encode()

    def restore(self, store: UserStore, body: bytes, given: dict) -> dict:
        return store.call('user_restore', {'key': encoded(KEY), 'file': encoded(backup.sealed(KEY, FILE_ID, body)), **given})

    def restored(self, store: UserStore, body: bytes, given: dict) -> dict:
        result = self.restore(store, body, given)
        self.assertEqual((result['status'], result['reasons'], result['cleanup']), ('ok', [], 'complete'))
        return result

    def refused(self, store: UserStore, body: bytes, given: dict) -> str:
        before = store.fingerprint()
        result = self.restore(store, body, given)
        self.assertEqual((store.fingerprint(), store.db.in_transaction, result['items']), (before, False, []))
        return result['reasons'][0]['code']

    def test_an_export_gives_the_fixed_bytes_and_changes_nothing(self):  # USR-BAK-2, USR-BAK-3
        for case in CASES['exports']:
            with self.subTest(case['title']):
                store = self.store()
                grant = store.call('user_acquire', {'life': 600})['grant']
                for operation, request in case['steps']:
                    request = {**request, 'grant': grant} if 'grant' in request else request
                    self.assertEqual(store.call(operation, request)['status'], 'ok')
                before = store.fingerprint()
                self.assertEqual(self.body(store, 'g1', 'store-a').decode(), fixed(case['body']).decode())
                self.assertEqual(store.fingerprint(), before)
                self.assertNotIn(grant.encode(), self.exported(store))

    def test_a_restore_gives_the_fixed_state(self):  # USR-BAK-8
        for case in CASES['restores']:
            with self.subTest(case['title']):
                store = self.store()
                old = store.facts()['generation']['id']
                self.restored(store, fixed(case['body']), inputs(case))
                self.assertEqual(self.body(store, 'new').decode(), fixed(case['result']).decode())
                self.assertNotIn(store.facts()['generation']['id'], ('g1', old))
                self.assertIsNone(store.writer())
                again = self.store()  # a second backup and restore loses nothing
                self.restored(again, self.exported(store), inputs({**case, 'newest_generation': 0}))
                self.assertEqual(self.exported(again).split(b'\n')[1:], self.exported(store).split(b'\n')[1:])
                self.assertEqual(again.facts()['generation']['number'], store.facts()['generation']['number'] + 1)

    def test_a_restored_store_continues(self):  # USR-BAK-8, USR-REQ-3, USR-REC-2
        store = self.store()
        case = next(c for c in CASES['restores'] if c['result'] == 'above-current.jsonl')
        self.restored(store, fixed(case['body']), inputs(case))
        grant = store.call('user_acquire', {'life': 600})['grant']
        write = {'key': 'home-branch', 'expected': 5, 'type': 'sample/text/v1', 'value': 'bm9ydGg=', 'sources': []}
        commit = {'grant': grant, 'request': 'req-9', 'intent': 'none', 'type': 'sample/decision/v1', 'decision': '', 'sources': [], 'erases': []}
        self.assertEqual(store.call('user_commit', {**commit, 'writes': [{**write, 'expected': 1}]})['reasons'][0]['code'], 'revision_moved')
        self.assertEqual(store.call('user_commit', {**commit, 'writes': [write]})['items'][0]['receipt']['writes'], [{'key': 'home-branch', 'revision': 6}])
        read = store.call('user_get', {'reads': [{'key': 'home-branch', 'revision': 3}]})
        self.assertEqual(read['items'][0]['reasons'][0]['code'], 'unknown_revision')
        self.assertEqual(store.call('user_erases', {'after': 6})['items'][0]['key'], 'home-branch')

    def test_a_body_with_a_fault_is_refused(self):  # USR-BAK-5
        for case in CASES['invalid']:
            with self.subTest(case['title']):
                self.assertEqual(self.refused(self.store(), changed(case), inputs({})), 'backup_invalid')
        self.assertEqual(self.refused(self.store(), b'\xff\n', inputs({})), 'backup_invalid')
        self.assertEqual(self.refused(self.store(), b'[' * 100000 + b'\n', inputs({})), 'backup_invalid')

    def test_inputs_with_a_fault_are_refused(self):  # USR-BAK-6, USR-BAK-7
        for case in CASES['refused']:
            with self.subTest(case['title']):
                self.assertEqual(self.refused(self.store(), fixed('before.jsonl'), case['inputs']), case['reason'])

    def test_the_order_of_the_checks(self):  # USR-BAK-7
        body, wrong = fixed('before.jsonl'), {**inputs({}), 'expected_store_id': 'store-b'}
        held, used = self.store(), self.store()
        held.call('user_acquire', {'life': 600})
        self.restored(used, body, inputs({}))
        with mock.patch.object(backup, 'LIMIT', 1):
            for store in (held, used):
                self.assertEqual(self.refused(store, b'', {}), 'field_count')
                self.assertEqual(self.refused(store, b'xx', inputs({})), 'store_not_empty')
            self.assertEqual(self.refused(self.store(), b'xx', wrong), 'backup_too_large')
            large = {'key': encoded(KEY), **wrong}
            for file, code in ((backup.FILE + bytes(66), 'backup_too_large'), (bytes(200), 'unknown_backup_format')):
                self.assertEqual(self.store().call('user_restore', {**large, 'file': encoded(file)})['reasons'][0]['code'], code)
        self.assertEqual(self.refused(self.store(), b'xx', wrong), 'backup_invalid')

    def test_the_limit_of_the_body(self):  # USR-BAK-4
        self.assertEqual(backup.LIMIT, 256 * 1024 * 1024)
        body, store = fixed('before.jsonl'), self.store()
        with mock.patch.object(backup, 'LIMIT', len(body) - 1):
            self.assertEqual(self.refused(store, body, inputs({})), 'backup_too_large')
        with mock.patch.object(backup, 'LIMIT', len(body)):
            self.restored(store, body, inputs({}))
        size = len(self.exported(store))
        with mock.patch.object(backup, 'LIMIT', size):
            self.assertEqual(len(self.exported(store)), size)
        with mock.patch.object(backup, 'LIMIT', size - 1):
            result = store.call('user_export', {'key': encoded(KEY)})
        self.assertEqual((result['status'], result['reasons'][0]['code'], result['items']), ('failed', 'backup_too_large', []))

    def test_the_fixed_files(self):  # USR-BAK-11, USR-BAK-12
        for case in FILES['files']:
            with self.subTest(case['title']):
                key, file_id, mac_key, s, file_key, file = (base64.b64decode(case[f]) for f in ('key', 'file_id', 'mac_key', 's', 'file_key', 'file'))
                body = fixed(case['body'])
                self.assertEqual(backup.hkdf(key, b'', b'aavanam-user-backup/v1 mac'), mac_key)
                self.assertEqual(backup.synthetic(key, file[:38], body), s)
                self.assertEqual(backup.hkdf(key, s, b'aavanam-user-backup/v1 file'), file_key)
                self.assertEqual(backup.sealed(key, file_id, body), file)
                self.assertEqual(backup.opened(key, file), body)
        self.assertEqual(len({c['file'] for c in FILES['files']}), len(FILES['files']))

    def test_a_file_with_a_fault_is_refused(self):  # USR-BAK-7
        for case in FILES['refused']:
            with self.subTest(case['title']):
                store = self.store()
                before = store.fingerprint()
                result = store.call('user_restore', {**inputs({}), 'key': case['key'], 'file': case['file']})
                self.assertEqual((result['reasons'][0]['code'], result['items'], store.fingerprint()), (case['reason'], [], before))

    def test_a_change_of_each_byte_is_refused(self):  # USR-BAK-12
        file = next(base64.b64decode(c['file']) for c in FILES['files'] if c['body'] == 'empty.jsonl')
        for n in range(len(file)):
            with self.assertRaisesRegex(Exception, 'unknown_backup_format' if n < 22 else 'backup_refused'):
                backup.opened(KEY, file[:n] + bytes([file[n] ^ 128]) + file[n + 1:])

    def test_an_export_makes_a_random_file_id(self):  # USR-BAK-14
        store = self.store()
        before = store.fingerprint()
        one, two = (store.call('user_export', {'key': encoded(KEY)})['items'][0] for _ in range(2))
        self.assertNotEqual(one['file_id'], two['file_id'])
        same = [store.call('user_export', {'key': encoded(KEY), 'file_id': one['file_id']})['items'][0] for _ in range(2)]
        self.assertEqual(same, [one, one])
        self.assertEqual(base64.b64decode(one['file'])[:38], b'aavanam-user-backup/v1' + base64.b64decode(one['file_id']))
        self.assertEqual(store.fingerprint(), before)

    def test_two_restores_keep_an_erase_before_and_after_the_first(self):  # USR-BAK-8
        first = self.store()
        self.restored(first, fixed('erased.jsonl'), inputs({}))  # an erase of home-branch
        grant = first.call('user_acquire', {'life': 600})['grant']
        commit = {'grant': grant, 'intent': 'none', 'type': 'sample/decision/v1', 'decision': '', 'sources': [], 'writes': [], 'erases': []}
        write = {'key': 'note', 'expected': 0, 'type': 'sample/text/v1', 'value': 'bm9ydGg=', 'sources': []}
        self.assertEqual(first.call('user_commit', {**commit, 'request': 'n1', 'writes': [write]})['status'], 'ok')
        self.assertEqual(first.call('user_commit', {**commit, 'request': 'n2', 'erases': [{'key': 'note', 'expected': 1}]})['status'], 'ok')
        second = self.store()
        self.restored(second, self.exported(first), inputs({}))
        self.assertEqual([e['key'] for e in second.call('user_erases', {})['items']], ['home-branch', 'note'])
        for key in ('home-branch', 'note'):
            read = second.call('user_get', {'reads': [{'key': key, 'revision': 1}]})
            self.assertEqual(read['items'][0]['reasons'][0]['code'], 'record_erased')

    def test_the_writer_moves_to_a_second_store(self):  # USR-WRT-7, USR-WRT-9
        for key in (None, b'k' * 32):
            with self.subTest(sealed=key is not None), tempfile.TemporaryDirectory() as folder:
                path = os.path.join(folder, 'user.db')
                first = UserStore(path, key=key)
                grant = first.call('user_acquire', {'life': 600})['grant']
                commit = {'grant': grant, 'intent': 'none', 'type': 'sample/decision/v1', 'decision': '', 'sources': [], 'writes': [], 'erases': []}
                write = {'key': 'note', 'expected': 0, 'type': 'sample/text/v1', 'value': 'bm9ydGg=', 'sources': []}
                last = first.call('user_commit', {**commit, 'request': 'last', 'writes': [write]})
                self.assertEqual(last['status'], 'ok')
                second = self.store()
                moved = self.restored(second, self.exported(first), {**inputs({}), 'expected_store_id': last['store_id'], 'newest_generation': 1})
                self.assertEqual(second.call('user_request', {'request': 'last'})['status'], 'ok')  # the change before the export is there
                self.assertEqual(second.call('user_info', {})['superseded_by'], None)
                told = first.call('user_supersede', {'store_id': last['store_id'], 'generation': moved['generation']})
                self.assertEqual((told['status'], told['superseded_by'], told['generation']), ('ok', moved['generation'], last['generation']))
                for again in (False, True):
                    if again:
                        first.close()
                        first = UserStore(path, key=key)
                    before = first.fingerprint()
                    for operation, request in (('user_acquire', {'life': 1}), ('user_commit', {**commit, 'request': 'late'})):
                        self.assertEqual(first.call(operation, request)['reasons'][0]['code'], 'store_superseded')
                    self.assertEqual((first.fingerprint(), first.call('user_info', {})['superseded_by']), (before, moved['generation']))
                    self.assertEqual(first.call('user_get', {'reads': [{'key': 'note'}]})['items'][0]['value'], 'bm9ydGg=')
                first.close()
                self.assertEqual(second.call('user_acquire', {'life': 1})['status'], 'ok')

    def test_the_files_of_a_store_have_no_key_and_no_plain_content_of_a_backup(self):  # USR-BAK-1, USR-BAK-13
        with tempfile.TemporaryDirectory() as folder:
            path = os.path.join(folder, 'user.db')
            store = UserStore(path, key=b'k' * 32)
            result = self.restored(store, fixed('before.jsonl'), inputs({}))
            result = json.dumps([result, store.call('user_export', {'key': encoded(KEY)})])
            store.close()
            found = b''.join(Path(folder, name).read_bytes() for name in os.listdir(folder))
            for secret in (KEY, b'north', b'weekly', b'sample/text/v1'):
                self.assertNotIn(secret, found)
            self.assertNotIn(encoded(KEY), result)
            again = UserStore(path, key=b'k' * 32)
            self.addCleanup(again.close)
            self.assertEqual(again.call('user_get', {'reads': [{'key': 'home-branch'}]})['items'][0]['value'], 'bm9ydGg=')


if __name__ == '__main__':
    unittest.main()
