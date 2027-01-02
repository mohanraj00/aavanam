"""The sealed form of the reference user store (USR-SEA-1 to USR-SEA-9), on the fixed bytes of conformance/user-seal/."""
import json
import os
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parent.parent
sys.path[:0] = [str(ROOT / 'src'), str(ROOT / 'tests')]

from aavanam import _user_backup as backup  # noqa: E402
from aavanam import _user_seal as seal  # noqa: E402
from aavanam.user import KeyRefused, UserStore, encoded  # noqa: E402
from test_user_backup import CASES as BACKUP, fixed, inputs  # noqa: E402
from test_user_store import VALUE, codes, commit, data, intent  # noqa: E402

CASES = json.loads((ROOT / 'conformance/user-seal/cases.json').read_text(encoding='utf-8'))
KEY, OTHER = b'k' * 32, b'o' * 32
h = bytes.fromhex


class FixedBytesTest(unittest.TestCase):
    def test_the_cipher(self):
        for case in CASES['aes_256_gcm']:
            cipher, sealed = seal.AES256GCM(h(case['key'])), h(case['sealed'])
            self.assertEqual(cipher.seal(h(case['nonce']), h(case['plain']), h(case['aad'])).hex(), case['sealed'])
            self.assertEqual(cipher.open(sealed, h(case['aad'])), h(case['plain']))
            for n in (0, 12, len(sealed) - 1):
                changed = bytearray(sealed)
                changed[n] ^= 1
                self.assertIsNone(cipher.open(bytes(changed), h(case['aad'])))
            self.assertIsNone(cipher.open(sealed, h(case['aad']) + b'x'))
            self.assertIsNone(cipher.open(sealed[:27], h(case['aad'])))

    def test_the_wrapped_data_key(self):  # USR-SEA-3
        aad = seal.wrap_aad(CASES['store_id'], CASES['generation'])
        self.assertEqual(aad.hex(), CASES['wrap']['aad'])
        self.assertEqual(seal.AES256GCM(h(CASES['application_key'])).open(h(CASES['wrap']['wrapped']), aad).hex(), CASES['data_key'])

    def test_the_sealed_contents(self):  # USR-SEA-4
        cipher = seal.AES256GCM(h(CASES['data_key']))
        for case in CASES['seals']:
            with self.subTest(case['title']):
                aad = seal.seal_aad(CASES['store_id'], case['part'], case['name'], case['number'], case['links'])
                self.assertEqual(aad.hex(), case['aad'])
                sealed = h(case['sealed'])
                self.assertEqual(cipher.seal(sealed[:12], seal.plain_bytes(case['type'], h(case['body'])), aad), sealed)
                self.assertEqual(seal.parts_of(cipher.open(sealed, aad)), (case['type'], h(case['body'])))


class SealedStoreTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.path = os.path.join(folder.name, 'user.sqlite')

    def open(self, path=None, key=KEY, **options) -> UserStore:
        store = UserStore(path or self.path, key=key, **options)
        self.addCleanup(store.close)
        return store

    def raw(self, statement: str, *values) -> list:
        db = sqlite3.connect(self.path, isolation_level=None)
        try:
            return db.execute(statement, values).fetchall()
        finally:
            db.close()

    def files(self) -> bytes:
        return b''.join(p.read_bytes() for p in Path(self.path).parent.iterdir())

    def test_the_files_have_no_plain_content(self):  # USR-SEA-1, USR-SEA-7, USR-SEA-9
        store = self.open()
        grant = store.call('user_acquire', {'life': 600})['grant']
        store.call('user_intent', intent('r1', VALUE, ['k']))
        store.call('user_commit', commit(grant, 'r1', [('k', 0, VALUE), ('empty', 0, '')], how='stored'))
        items = store.call('user_get', {'reads': [{'key': 'k'}, {'key': 'empty'}]})['items']
        self.assertEqual([(i['type'], i['value']) for i in items], [('sample/text/v1', data(VALUE)), ('sample/text/v1', '')])
        plain = [VALUE.encode(), data(VALUE).encode(), b'sample/', b'done', KEY]
        sealed = [row[0] for row in self.raw("SELECT value FROM revisions WHERE key = 'k' UNION ALL SELECT input FROM requests UNION ALL SELECT decision FROM requests")]
        self.assertEqual([p for p in plain if p in self.files()], [])
        self.assertEqual([s in self.files() for s in sealed], [True] * 3)
        result = store.call('user_commit', commit(grant, 'r2', erases=[('k', 1)]))
        self.assertEqual((result['status'], result['cleanup']), ('ok', 'complete'))
        self.assertEqual([p for p in plain + sealed if p in self.files()], [])
        store.close()
        result = store.call('user_info', {})
        self.assertEqual((codes(result), result['cleanup']), (['storage_error'], None))
        self.assertEqual(self.open().call('user_request', {'request': 'r2'})['status'], 'ok')

    def test_a_key_that_does_not_agree_is_refused(self):  # USR-SEA-5
        with self.assertRaises(KeyRefused):
            UserStore(self.path, key=b'short')
        self.assertFalse(os.path.exists(self.path))
        self.open().close()
        plain = self.path + '-plain'
        self.open(plain, None).close()
        for path, keys in ((self.path, (None, b'', OTHER)), (plain, (KEY, b''))):
            before = Path(path).read_bytes()
            for key in keys:
                with self.assertRaises(KeyRefused):
                    UserStore(path, key=key)
            self.assertEqual(Path(path).read_bytes(), before)
        self.open()

    def test_the_file_of_a_different_store(self):  # USR-SEA-3, USR-SEA-5
        other = self.path + '-other'
        self.open().close()
        self.open(other, OTHER).close()
        own = Path(other).read_bytes()
        os.replace(self.path, other)
        with self.assertRaises(KeyRefused):
            UserStore(other, key=OTHER)
        Path(other).write_bytes(own)
        self.open(other, OTHER)

    def test_a_changed_content(self):  # USR-SEA-4, USR-SEA-6
        get = ('user_get', {'reads': [{'key': 'a'}]})
        request = ('user_request', {'request': 'r1'})
        for change, call in (("UPDATE revisions SET value = substr(value, 1, 20) || x'00' || substr(value, 22)", get),
                             ("UPDATE revisions SET value = x'01'", get),
                             ("UPDATE revisions SET value = (SELECT value FROM revisions WHERE key = 'b')", get),
                             ("UPDATE revisions SET sources = '[]'", get), ("UPDATE revisions SET request = 'r9'", get),
                             ('UPDATE requests SET decision = input', request), ("UPDATE requests SET affects = '[]'", request),
                             ("UPDATE requests SET writes = '[]'", request), ('UPDATE requests SET sequence = 7', request)):
            with self.subTest(change):
                store = self.open()
                grant = store.call('user_acquire', {'life': 600})['grant']
                store.call('user_intent', intent('r1', VALUE, ['a']))
                given = commit(grant, 'r1', [('a', 0, VALUE), ('b', 0, VALUE)], how='stored')
                given['writes'][0]['sources'] = [{'request': 'r1'}]
                self.assertEqual(store.call('user_commit', given)['status'], 'ok')
                self.assertEqual(store.call(*call)['status'], 'ok')
                self.raw(change)
                result = store.call(*call)
                self.assertEqual(codes(result), ['storage_error'])
                self.assertNotIn(data(VALUE), json.dumps(result))
                self.assertEqual(store.call('user_commit', commit(grant, 'r2', erases=[('a', 1)]))['status'], 'ok')  # it reads no content
                store.close()
                os.remove(self.path)

    def test_the_seal_limit(self):  # USR-SEA-4
        store = self.open()
        grant = store.call('user_acquire', {'life': 600})['grant']
        store.call('user_intent', intent('r1'))
        store.call('user_commit', commit(grant, 'r1', [('k', 0, 'a')], how='stored'))
        self.assertEqual(self.raw('SELECT seals FROM seal'), [(3,)])
        self.raw('UPDATE seal SET seals = ?', 2 ** 32 - 2)
        before, two = store.fingerprint(), [('m', 0, 'a'), ('n', 0, 'a')]
        self.assertEqual(codes(store.call('user_commit', commit(grant, 'r2', two))), ['seal_limit'])
        self.assertEqual(codes(store.call('user_commit', commit(grant, 'r2', two, [('k', 1)]))), ['seal_limit'])
        self.assertEqual(codes(store.call('user_commit', commit(grant, 'r2', [*two, ('k', 0, 'a')]))), ['revision_moved'])
        self.assertEqual(store.fingerprint(), before)
        self.assertEqual(store.call('user_commit', commit(grant, 'r2', two[:1]))['status'], 'ok')  # the last two seals
        self.assertEqual(codes(store.call('user_intent', intent('r3'))), ['seal_limit'])
        for operation, request in (('user_ack', {'grant': grant, 'request': 'r1'}), ('user_intent', intent('r1')), ('user_list', {}),
                                   ('user_release', {'grant': grant})):
            self.assertEqual(store.call(operation, request)['status'], 'ok')

    def test_a_change_of_the_key(self):  # USR-SEA-3, USR-SEA-7
        store, second = self.open(), self.open()
        grant = store.call('user_acquire', {'life': 600})['grant']
        store.call('user_commit', commit(grant, 'r', [('k', 0, VALUE)]))
        before, wrapped = store.fingerprint(), self.raw('SELECT wrapped FROM seal')[0][0]
        for key in (b'', b'short'):
            with self.assertRaises(KeyRefused):
                store.change_key(key)
        store.change_key(OTHER)
        self.assertNotIn(wrapped, self.files())
        self.assertEqual((store.fingerprint(), store.call('user_list', {})['status']), (before, 'ok'))
        self.assertEqual(codes(second.call('user_list', {})), ['storage_error'])
        with self.assertRaises(KeyRefused):
            UserStore(self.path, key=KEY)
        self.assertEqual(self.open(key=OTHER).call('user_list', {})['status'], 'ok')
        with self.assertRaises(KeyRefused):
            self.open(self.path + '-plain', None).change_key(KEY)

    def test_a_restore_makes_a_new_data_key(self):  # USR-SEA-3, USR-BAK-8
        keys = []
        with mock.patch.object(seal.secrets, 'token_bytes', side_effect=lambda n, real=seal.secrets.token_bytes: keys.append(real(n)) or keys[-1]):
            for n, case in enumerate(BACKUP['restores']):
                with self.subTest(case['title']):
                    def restore(store):
                        key = b'b' * 32
                        file = backup.sealed(key, b'f' * 16, fixed(case['body']))
                        result = store.call('user_restore', {'key': encoded(key), 'file': encoded(file), **inputs(case)})
                        self.assertEqual(result['status'], 'ok')
                    store = self.open(f'{self.path}-{n}', debug=True)
                    first = [k for k in keys if len(k) == 32][-1]
                    restore(store)
                    self.assertNotEqual([k for k in keys if len(k) == 32][-1], first)
                    plain = self.open(':memory:', None)
                    restore(plain)
                    self.assertEqual(backup.state(store).split(b'\n')[1:], backup.state(plain).split(b'\n')[1:])
                    store.close()
                    self.assertEqual(self.open(f'{self.path}-{n}').call('user_list', {})['status'], 'ok')

    def test_a_write_ahead_log_is_changed_back(self):  # USR-SEA-7
        self.open().close()
        self.assertEqual(self.raw('PRAGMA journal_mode = WAL'), [('wal',)])
        self.open()
        self.assertEqual(self.raw('PRAGMA journal_mode'), [('delete',)])

    def test_an_erase_with_an_open_reader(self):  # USR-SEA-7
        store = self.open()
        grant = store.call('user_acquire', {'life': 600})['grant']
        store.call('user_commit', commit(grant, 'r1', [('k', 0, VALUE)]))
        before, sealed = store.fingerprint(), self.raw('SELECT value FROM revisions')[0][0]
        store.db.execute('PRAGMA busy_timeout = 50')
        reader = sqlite3.connect(self.path, isolation_level=None)
        self.addCleanup(reader.close)
        reader.execute('BEGIN')
        reader.execute('SELECT count(*) FROM revisions').fetchone()
        result = store.call('user_commit', commit(grant, 'r2', erases=[('k', 1)]))
        self.assertEqual((codes(result), result['cleanup'], store.fingerprint()), (['storage_error'], None, before))
        reader.execute('ROLLBACK')
        self.assertEqual(store.call('user_commit', commit(grant, 'r2', erases=[('k', 1)]))['cleanup'], 'complete')
        self.assertNotIn(sealed, self.files())

    def test_each_user_vector_passes_on_the_sealed_form(self):  # USR-SEA-1
        ids = [f'user/{p.stem}' for p in sorted((ROOT / 'conformance/vectors/user').glob('*.json'))]
        run = subprocess.run([sys.executable, '-B', str(ROOT / 'conformance/runner.py'), '--adapter', 'store_adapter:StoreAdapter', *ids],
                             capture_output=True, text=True, env={**os.environ, 'AAVANAM_USER_FORM': 'sealed'})
        self.assertEqual((run.returncode, run.stdout.splitlines()[-1]), (0, f'{len(ids)} passed, 0 failed'), run.stdout[-2000:] + run.stderr)


if __name__ == '__main__':
    unittest.main()
