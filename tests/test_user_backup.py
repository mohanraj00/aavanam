"""The body of a backup, the erase list and the restore of a user store, on the fixed bodies of conformance/user-backup/ (USR-BAK-1 to USR-BAK-10)."""
import json
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path[:0] = [str(ROOT / 'src')]

from aavanam import _user_backup as backup  # noqa: E402
from aavanam.user import Refusal, UserStore  # noqa: E402

FOLDER = ROOT / 'conformance/user-backup'
CASES = json.loads((FOLDER / 'cases.json').read_text(encoding='utf-8'))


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
    def store(self) -> UserStore:
        store = UserStore(debug=True)
        self.addCleanup(store.close)
        return store

    def body(self, store: UserStore, generation: str, store_id: str | None = None) -> bytes:
        """The body with the names of the fixtures in the place of the random IDs."""
        facts = store.facts()
        out = backup._body(store).decode().replace(facts['generation']['id'], generation)
        return (out.replace(facts['store_id'], store_id) if store_id else out).encode()

    def refused(self, store: UserStore, body: bytes, given: dict, **limit) -> str:
        before = store.fingerprint()
        with self.assertRaises(Refusal) as caught:
            backup._restore(store, body, given, **limit)
        self.assertEqual((store.fingerprint(), store.db.in_transaction), (before, False))
        return str(caught.exception)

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
                self.assertNotIn(grant.encode(), backup._body(store))

    def test_a_restore_gives_the_fixed_state(self):  # USR-BAK-8
        for case in CASES['restores']:
            with self.subTest(case['title']):
                store = self.store()
                old = store.facts()['generation']['id']
                backup._restore(store, fixed(case['body']), inputs(case))
                self.assertEqual(self.body(store, 'new').decode(), fixed(case['result']).decode())
                self.assertNotIn(store.facts()['generation']['id'], ('g1', old))
                self.assertIsNone(store.writer())
                again = self.store()  # a second backup and restore loses nothing
                backup._restore(again, backup._body(store), inputs({**case, 'newest_generation': 0}))
                self.assertEqual(backup._body(again).split(b'\n')[1:], backup._body(store).split(b'\n')[1:])
                self.assertEqual(again.facts()['generation']['number'], store.facts()['generation']['number'] + 1)

    def test_a_restored_store_continues(self):  # USR-BAK-8, USR-REQ-3, USR-REC-2
        store = self.store()
        case = next(c for c in CASES['restores'] if c['result'] == 'above-current.jsonl')
        backup._restore(store, fixed(case['body']), inputs(case))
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
        backup._restore(used, body, inputs({}))
        for store in (held, used):
            self.assertEqual(self.refused(store, b'', {}), 'field_count')
            self.assertEqual(self.refused(store, b'xx', inputs({}), most=1), 'store_not_empty')
        self.assertEqual(self.refused(self.store(), b'xx', wrong, most=1), 'backup_too_large')
        self.assertEqual(self.refused(self.store(), b'xx', wrong), 'backup_invalid')

    def test_the_limit_of_the_body(self):  # USR-BAK-4
        self.assertEqual(backup.LIMIT, 256 * 1024 * 1024)
        body, store = fixed('before.jsonl'), self.store()
        self.assertEqual(self.refused(store, body, inputs({}), most=len(body) - 1), 'backup_too_large')
        backup._restore(store, body, inputs({}), most=len(body))
        size = len(backup._body(store))
        self.assertEqual(len(backup._body(store, size)), size)
        with self.assertRaisesRegex(Refusal, 'backup_too_large'):
            backup._body(store, size - 1)
        self.assertFalse(store.db.in_transaction)

    def test_no_operation_gives_a_body(self):  # USR-BAK-1
        for operation in ('user_export', 'user_restore'):
            result = self.store().call(operation, {})
            self.assertEqual((result['status'], result['reasons'][0]['code'], result['items']), ('unsupported', 'unsupported_operation', []))


if __name__ == '__main__':
    unittest.main()
