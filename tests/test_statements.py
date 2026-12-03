"""Signed root statements (document 26): the signature check, the forms and the trust state of a device store."""
from __future__ import annotations

import base64
import hashlib
import json
import sys
import tempfile
import unittest
from pathlib import Path

import support
from aavanam import ed25519, store
from support import Store

sys.path.insert(0, str(support.ROOT / 'conformance'))
import signer  # noqa: E402  the test keys of the vectors

# The shared cases of the signature check. A test of the Go backend reads the same file, so the two checks
# agree (conformance/signature_cases.py).
CASES = json.loads((support.ROOT / 'conformance' / 'signature-cases.json').read_text(encoding='utf-8'))
SIGNED = 'aavanam/signed-bundle/v1'


def case(group: str, name: str) -> dict:
    return next(c for c in CASES[group] if c['name'] == name)


class SignatureTest(unittest.TestCase):
    def test_public_keys(self):  # SGN-SIG-3
        for c in CASES['keys']:
            self.assertEqual(store.is_public_key(c['public_key']), c['valid'], c['name'])
        for value in (None, 7, [], {}):
            self.assertFalse(store.is_public_key(value))

    def test_signatures_of_bytes(self):  # SGN-SIG-2, with the tests of RFC 8032, section 7.1
        self.assertEqual(sum('RFC 8032' in c['name'] for c in CASES['raw']), 4)
        for c in CASES['raw']:
            found = ed25519.verify(*(bytes.fromhex(c[f]) for f in ('public_key', 'message', 'signature')))
            self.assertEqual(found, c['passes'], c['name'])

    def test_signed_objects(self):  # SGN-SIG-1, SGN-SIG-2
        for c in CASES['documents']:
            self.assertEqual(store.signature_passes(c['document'], c['public_key']), c['passes'], c['name'])

    def test_signed_bytes(self):  # SGN-SIG-1
        value = {'format': 'aavanam-root-statement/v1', 'roots': ['r'], 'time': 't', 'key_id': 'é', 'signature': 's'}
        expected = 'aavanam-root-statement/v1\n{"format":"aavanam-root-statement/v1","key_id":"é","roots":["r"],"time":"t"}'
        self.assertEqual(store.signed_bytes(value), expected.encode('utf-8'))

    def test_s_is_less_than_the_order(self):  # SGN-SIG-2, condition 2
        c = case('raw', 'RFC 8032, test 1')
        public, message, signature = (bytes.fromhex(c[f]) for f in ('public_key', 'message', 'signature'))
        s = int.from_bytes(signature[32:], 'little')
        self.assertTrue(ed25519.verify(public, message, signature))
        for other in (s + ed25519.L, s + 2 * ed25519.L, ed25519.L, 2**256 - 1):
            self.assertFalse(ed25519.verify(public, message, signature[:32] + other.to_bytes(32, 'little')), other)

    def test_decode(self):  # RFC 8032, section 5.1.3
        self.assertEqual(ed25519.encode(ed25519.BASE), bytes.fromhex('58' + '66' * 31))
        self.assertEqual(ed25519.decode(ed25519.encode(ed25519.double(ed25519.BASE)))[:2], tuple(
            v * pow(ed25519.double(ed25519.BASE)[2], -1, ed25519.P) % ed25519.P for v in ed25519.double(ed25519.BASE)[:2]))
        for data in (ed25519.P.to_bytes(32, 'little'), (ed25519.P + 1).to_bytes(32, 'little'), (2).to_bytes(32, 'little'),
                     bytes([1] + [0] * 30 + [0x80]), bytes(31), bytes(33)):
            self.assertIsNone(ed25519.decode(data), data.hex())
        self.assertIsNotNone(ed25519.decode(bytes([1] + [0] * 31)))  # the neutral point decodes; it is not a valid key

    def test_points_of_small_order(self):  # SGN-SIG-3, condition 2
        small = [base64.b64decode(c['public_key']) for c in CASES['keys'] if 'small order' in c['name']]
        self.assertEqual(len(set(small)), 8)
        for data in small:
            point = ed25519.decode(data)
            self.assertIsNotNone(point, data.hex())
            self.assertTrue(ed25519.is_neutral(ed25519.multiply(8, point)), data.hex())
            self.assertFalse(ed25519.valid_public_key(data), data.hex())
        self.assertTrue(ed25519.is_neutral(ed25519.multiply(ed25519.L, ed25519.BASE)))
        self.assertFalse(ed25519.is_neutral(ed25519.multiply(8, ed25519.BASE)))

    def test_time_form(self):  # SGN-STM-1
        for good in ('2026-05-01T08:00:00Z', '0001-01-01T00:00:00Z', '9999-12-31T23:59:59Z', '2024-02-29T12:00:00Z'):
            self.assertTrue(store.is_time(good), good)
        for bad in ('2026-05-01T08:00:00', '2026-05-01T08:00:00+00:00', '2026-05-01t08:00:00Z', '2026-05-01 08:00:00Z',
                    '2026-05-01T08:00:00.5Z', '2026-05-01T08:00:60Z', '2026-05-01T24:00:00Z', '2026-13-01T08:00:00Z',
                    '2026-02-29T08:00:00Z', '0000-01-01T00:00:00Z', '2026-5-1T08:00:00Z', '2026-05-01T08:00:00Z\n',
                    '٢٠٢٦-05-01T08:00:00Z', '', None, 20260501):
            self.assertFalse(store.is_time(bad), bad)

    def test_statement_form(self):  # SGN-STM-1
        good = case('documents', 'a statement with each optional field')['document']
        self.assertTrue(store.is_statement(good))
        self.assertTrue(store.is_statement(case('documents', 'a statement')['document']))
        for field, value in (('format', 'aavanam-root-statement/v2'), ('roots', []), ('roots', good['roots'][0]), ('base', []),
                             ('withheld', []), ('withheld', good['withheld'] * 2), ('time', '2026-05-01'), ('key_id', ''),
                             ('key_id', 'k' * 129), ('key_id', 7), ('signature', good['signature'][:-4]), ('signature', 7),
                             ('note', ''), ('filter', 'f')):
            self.assertFalse(store.is_statement({**good, field: value}), field)
        for field in ('format', 'roots', 'time', 'key_id', 'signature'):
            self.assertFalse(store.is_statement({k: v for k, v in good.items() if k != field}), field)
        self.assertTrue(store.is_statement({**good, 'key_id': 'k' * 128}))
        ref = 'sha256:' + 'a' * 64
        self.assertTrue(store.is_statement({**good, 'requires': [ref]}))  # SGN-STM-5
        for value in ([], [ref, ref], ['r'], ref, None):
            self.assertFalse(store.is_statement({**good, 'requires': value}), value)
        self.assertFalse(store.is_statement([good]))

    def test_key_set_form(self):  # SGN-KEY-4
        good = case('documents', 'a key set')['document']
        self.assertTrue(store.is_key_set(good))
        self.assertTrue(store.is_key_set(case('documents', 'a key set with only the necessary fields')['document']))
        key = good['keys'][0]
        small = case('keys', 'the point of small order 0')['public_key']
        for field, value in (('format', 'aavanam-root-statement/v1'), ('version', 0), ('version', 2**53), ('version', 1.5), ('version', True),
                             ('version', '1'), ('keys', {}), ('keys', [key, key]), ('keys', [{**key, 'note': ''}]),
                             ('keys', [{'key_id': 'a'}]), ('keys', [{**key, 'public_key': small}]), ('keys', [{**key, 'key_id': ''}]),
                             ('compromised', []), ('compromised', ['a', 'a']), ('compromised', [7]), ('compromised', 'a'), ('compromised', None),
                             ('root', small), ('root', 7), ('signature', ''), ('note', '')):
            self.assertFalse(store.is_key_set({**good, field: value}), (field, value))
        self.assertTrue(store.is_key_set({**good, 'version': 2**53 - 1}))


class TrustStateTest(unittest.TestCase):
    """The trust state of a device store file (SGN-KEY-1, SGN-PRF-4). The vectors of `statements/` give the results."""

    def setUp(self):
        self.root = case('documents', 'a key set')
        self.keys = {'key_set': self.root['document']}

    def test_trust_state_stays_in_the_file(self):
        with tempfile.TemporaryDirectory() as folder:
            paths = [str(Path(folder) / name) for name in ('device.sqlite', 'output.sqlite')]
            device = Store(paths[0], role='device', output_path=paths[1], profiles=[SIGNED])
            before = device.fingerprint()
            self.assertEqual(device.call('declare_statement_root', {'root_key': self.root['public_key']})['status'], 'ok')
            declared = device.fingerprint()
            self.assertNotEqual(before, declared)  # the trust state is a part of the store state (STS-MAL-2)
            self.assertEqual(device.call('rotate_statement_keys', self.keys)['status'], 'ok')
            rotated = device.fingerprint()
            self.assertNotEqual(declared, rotated)
            self.assertEqual(device.output.trust(), device.trust())  # SGN-PRF-4: the rows of its device store
            device.close()
            again = Store(paths[0], role='device', output_path=paths[1], profiles=[SIGNED])
            self.assertEqual(again.fingerprint(), rotated)
            self.assertEqual(again.trust(), {'root': self.root['document']['root'], 'keys': support.canonical(self.root['document']),
                                             'compromised': '["old"]'})
            self.assertEqual(again.call('rotate_statement_keys', self.keys)['status'], 'ok')  # SGN-KEY-6, rule 2
            self.assertEqual(again.fingerprint(), rotated)
            out = again.call('import', {'bundle': {'format': 'aavanam-bundle/v1', 'roots': ['sha256:' + '0' * 64], 'descriptors': [], 'payloads': {}}})
            self.assertEqual((out['status'], [r['code'] for r in out['reasons']]), ('failed', ['statement_required']))
            again.close()

    def test_a_store_that_does_not_declare_the_profile(self):  # SGN-PRF-1, RSV-LST-6
        device = Store(role='device', profiles=[])
        for operation, request in (('declare_statement_root', {'root_key': self.root['public_key']}), ('rotate_statement_keys', self.keys)):
            out = device.call(operation, request)
            self.assertEqual((out['status'], [r['code'] for r in out['reasons']]), ('unsupported', ['reserved_profile']), operation)  # RSV-RSP-1
        self.assertEqual(device.trust(), {})

    def test_a_refused_key_set_changes_nothing(self):  # SGN-KEY-6, STS-MAL-2
        device = Store(role='device', profiles=[SIGNED])
        device.call('declare_statement_root', {'root_key': case('keys', 'the test key a')['public_key']})
        before = device.fingerprint()
        out = device.call('rotate_statement_keys', self.keys)  # the test key root signed it, and the root key is the key a
        self.assertEqual((out['status'], [r['code'] for r in out['reasons']]), ('failed', ['signature_invalid']))
        self.assertEqual(device.fingerprint(), before)
        self.assertEqual(set(device.trust()), {'root'})


def entry(db, statement: str, roots: list[str], required: list[str]) -> None:
    """Add one entry of the requirement record: one row for each root and for each required root (SGN-DEV-4)."""
    db.executemany('INSERT OR IGNORE INTO requirement_roots VALUES (?, ?)', [(statement, r) for r in roots])
    db.executemany('INSERT OR IGNORE INTO required_roots VALUES (?, ?)', [(statement, q) for q in required])


def sign(value: dict, key: str) -> dict:
    """The signed object with the signature of the test key `key` (SGN-SIG-1, SGN-SIG-2)."""
    return {**value, 'signature': base64.b64encode(signer.sign(signer.seed_of(key), store.signed_bytes(value))).decode()}


def public(key: str) -> str:
    return base64.b64encode(signer.public_key(signer.seed_of(key))).decode()


class RequirementTest(unittest.TestCase):
    """The requirement record of a device store (SGN-SET-2 to SGN-SET-5). The vectors compare the refs of a reason
    as a set, so this test checks their order. It also checks that the record grows with the number of different
    values of a statement, and not with the number of pairs or of repeated values."""

    def test_the_order_of_the_reasons_and_of_the_refs(self):  # SGN-SET-3
        device = Store(role='device', profiles=[SIGNED])
        a, b, c, x, y, s1, s2, s3 = ('sha256:' + ch * 64 for ch in 'abcef123')
        entry(device.db, s1, [c, a], [y])
        entry(device.db, s2, [c], [x])
        entry(device.db, s3, [b], [a])
        with self.assertRaises(store.Failure) as refused:
            device.requirement_check([c, b, a])
        self.assertEqual(refused.exception.status, 'incompatible')
        self.assertEqual([(r['code'], r['refs']) for r in refused.exception.reasons],
                         [('requirement_missing', [c, x, y]), ('requirement_missing', [a, y])])  # roots order, then ascending
        device.requirement_check([a, b, c, x, y])  # each required root is in the set

    def test_no_pair_without_the_profile(self):  # SGN-SET-4, SGN-PRF-1
        device = Store(role='device', profiles=[])
        a, b, s = ('sha256:' + ch * 64 for ch in 'ab1')
        entry(device.db, s, [a], [b])
        device.requirement_check([a])

    def test_the_record_stays_in_the_file(self):  # SGN-SET-2, STS-MAL-2
        with tempfile.TemporaryDirectory() as folder:
            paths = [str(Path(folder) / name) for name in ('device.sqlite', 'output.sqlite')]
            device = Store(paths[0], role='device', output_path=paths[1], profiles=[SIGNED])
            before = device.fingerprint()
            a, b, s = ('sha256:' + ch * 64 for ch in 'ab1')
            device.transaction(lambda: entry(device.db, s, [a], [b]))
            changed = device.fingerprint()
            self.assertNotEqual(before, changed)  # the record is a part of the store state
            device.close()
            again = Store(paths[0], role='device', output_path=paths[1], profiles=[SIGNED])
            self.assertEqual(again.fingerprint(), changed)
            with self.assertRaises(store.Failure):
                again.requirement_check([a])
            again.close()

    def signed_import(self, count: int, repeat: int, required: int) -> tuple[Store, dict, list[str], list[str]]:
        """Import a bundle of `count` artifacts, each one a root `repeat` times, with a statement that requires
        `required` references. Return the store, the statement, the roots and the SQL of the record writes."""
        writer, texts, payloads, roots = Store(), [], {}, []
        for i in range(count):
            value, data = support.payload(f'Note {i}: the branch keeps a copy.\n')
            descriptor = {'descriptor_profile': 'aavanam/base/v1', 'kind': 'artifact', 'artifact_type': 'sample/document/v1', 'payload': value}
            roots.append(support.put_ref(writer, descriptor, data))
            texts.append(json.dumps(descriptor))
            payloads.update(data)
        device = Store(role='device', profiles=[SIGNED])
        self.assertEqual(device.call('declare_statement_root', {'root_key': public('root')})['status'], 'ok')
        keys = {'format': 'aavanam-statement-keys/v1', 'version': 1, 'keys': [{'key_id': 'k1', 'public_key': public('k1')}]}
        self.assertEqual(device.call('rotate_statement_keys', {'key_set': sign(keys, 'root')})['status'], 'ok')
        statement = sign({'format': 'aavanam-root-statement/v1', 'roots': roots * repeat, 'time': '2026-05-01T08:00:00Z', 'key_id': 'k1',
                          'requires': ['sha256:' + hashlib.sha256(str(i).encode()).hexdigest() for i in range(required)]}, 'k1')
        bundle = {'format': 'aavanam-bundle/v1', 'roots': roots * repeat, 'descriptors': texts, 'payloads': payloads, 'statement': statement}
        writes = []
        device.db.set_trace_callback(lambda sql: writes.append(sql) if sql.startswith('INSERT') and 'requir' in sql else None)
        self.bundle = bundle
        out = device.call('import', {'bundle': bundle})
        device.db.set_trace_callback(None)
        self.assertEqual(out['status'], 'ok', out['reasons'])
        return device, statement, roots, writes

    def rows(self, device: Store) -> tuple[int, int]:
        return tuple(device.db.execute(f'SELECT count(*) FROM {table}').fetchone()[0] for table in ('requirement_roots', 'required_roots'))

    def test_repeated_roots_add_each_value_one_time(self):  # SGN-SET-5: the case of the issue, one root 800 times
        device, statement, roots, writes = self.signed_import(1, 800, 800)
        self.assertEqual(self.rows(device), (1, 800))
        self.assertEqual(len(writes), 1 + 800)  # one write for each different value, not 800 times 800
        digest = 'sha256:' + hashlib.sha256(store.signed_bytes(statement)).hexdigest()
        self.assertEqual({s for (s,) in device.db.execute('SELECT statement FROM requirement_roots UNION SELECT statement FROM required_roots')}, {digest})
        with self.assertRaises(store.Failure) as refused:
            device.requirement_check(roots)
        self.assertEqual([len(r['refs']) for r in refused.exception.reasons], [1 + 800])  # one reason, each required root one time

    def test_different_roots_add_n_plus_m_rows(self):  # SGN-SET-5, SGN-DEV-4
        device, statement, roots, writes = self.signed_import(800, 1, 800)
        self.assertEqual(self.rows(device), (800, 800))
        self.assertEqual(len(writes), 800 + 800)  # 640000 pairs, but 1600 values
        required = statement['requires']
        device.requirement_check(roots[:3] + required)
        with self.assertRaises(store.Failure) as refused:
            device.requirement_check(roots[:2] + required[1:])
        self.assertEqual([r['refs'] for r in refused.exception.reasons], [[roots[0], required[0]], [roots[1], required[0]]])

    def test_a_replay_adds_no_row_and_gc_removes_the_entry(self):  # SGN-SET-2, SGN-SET-5
        device, statement, roots, _ = self.signed_import(2, 2, 3)
        self.assertEqual(self.rows(device), (2, 3))
        out = device.call('import', {'bundle': self.bundle})  # the same statement again (BUN-IMP-3)
        self.assertEqual(out['status'], 'ok', out['reasons'])
        self.assertEqual(self.rows(device), (2, 3))
        out = device.call('gc_collect', {'roots': [roots[1]]})
        self.assertEqual(out['status'], 'ok', out['reasons'])
        self.assertEqual(self.rows(device), (1, 3))  # roots[0] left the entry, and roots[1] keeps it
        device.requirement_check([roots[0]])  # roots[0] has no pair now
        self.assertEqual(device.call('import', {'bundle': self.bundle})['status'], 'ok')
        self.assertEqual(self.rows(device), (2, 3))  # the entry exists, and the import adds roots[0] to it again
        with self.assertRaises(store.Failure):
            device.requirement_check([roots[0]])
        self.assertEqual(device.call('gc_collect', {'roots': [roots[1]]})['status'], 'ok')
        self.assertEqual(device.call('gc_collect', {'roots': []})['status'], 'ok')
        self.assertEqual(self.rows(device), (0, 0))  # an entry with no root goes

if __name__ == '__main__':
    unittest.main()
