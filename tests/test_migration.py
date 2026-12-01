"""The migration rules that the runner cannot express (document 25): the store file of release 0.6.0, a read
context of that release after a later put, and a store file with a form that this implementation does not know."""
import contextlib
import hashlib
import json
import shutil
import sqlite3
import tempfile
import unittest
from pathlib import Path

from support import BASE, Store, payload, put_ref
from aavanam.store import UnsupportedStore

RELEASE = Path(__file__).resolve().parent.parent / 'fixtures' / 'releases' / '0.6.0'


def codes(result):
    return result['status'], [r['code'] for r in result['reasons']]


class ReleaseFile(unittest.TestCase):
    """The writer store file that the reference store of release 0.6.0 wrote (fixtures/README.md)."""

    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.addCleanup(self.folder.cleanup)
        self.path = str(Path(self.folder.name) / 'writer.sqlite')
        shutil.copyfile(RELEASE / 'reference' / 'writer.sqlite', self.path)
        self.contexts = json.loads((RELEASE / 'reference' / 'contexts.json').read_text())['writer']

    def open(self):
        store = Store(self.path)
        self.addCleanup(store.close)
        return store

    def tables(self):
        db = sqlite3.connect(self.path)
        try:
            return {name for (name,) in db.execute("SELECT name FROM sqlite_master WHERE type = 'table'")}
        finally:
            db.close()

    def members(self, store, context, kind):
        result = store.call('list_items', {'context': context, 'kinds': [kind]})
        self.assertEqual(codes(result), ('ok', []))
        return [item['ref'] for item in result['items']]

    def test_two_opens_of_a_release_file_add_the_new_table_one_time(self):
        """MIG-VER-1, MIG-STG-1, MIG-STG-2: the file has no table for the removed objects of a read context
        (REL-RMV-13). The open adds it, and a second open of the same file reads the same content."""
        self.assertNotIn('context_removed', self.tables())
        first, second = self.open(), self.open()
        self.assertIn('context_removed', self.tables())
        for store in (first, second):
            removals = store.call('removals', {})
            self.assertEqual(codes(removals), ('ok', []))
            self.assertEqual([(r['sequence'], r['kind'], r['reason']) for r in removals['items']],
                             [(1, 'excerpt', 'sample removal request 1')])
            self.assertEqual(len(self.members(store, self.contexts['c1'], 'artifact')), 1)

    def test_an_export_in_a_context_of_the_release_gives_the_earlier_result_after_a_put(self):
        """MIG-VER-4: a read context of release 0.6.0 has no record of its removed objects. After a `put` adds
        the removed excerpt again, an export in that context gives the result that release 0.6.0 gave: the
        bundle has the excerpt. A read context that this release opens gives `not_in_context` (REL-RMV-13)."""
        store = self.open()
        old = self.contexts['ce']
        snapshot = self.members(store, old, 'snapshot')
        reading = self.members(store, old, 'reading')
        self.assertEqual((len(snapshot), len(reading)), (1, 1))
        new = store.call('open_context', {'roots': snapshot})
        self.assertEqual(codes(new), ('ok', []))
        removed = new['items'][0]['removed']
        self.assertEqual(len(removed), 1)
        part, data = payload('check the seal.')
        again = put_ref(store, {'descriptor_profile': BASE, 'kind': 'excerpt', 'parent': reading[0],
                                'ranges': [{'start': 6, 'end': 21}], 'payload': part}, data)
        self.assertEqual([again], removed)
        earlier = store.call('export', {'context': old, 'roots': snapshot})
        self.assertEqual(codes(earlier), ('ok', []))
        self.assertIn(again, [item['ref'] for item in earlier['items']])
        later = store.call('export', {'context': new['context'], 'roots': snapshot})
        self.assertEqual(codes(later), ('not_found', ['not_in_context']))
        self.assertEqual(codes(store.call('get', {'context': old, 'refs': [again]})), ('not_found', ['not_in_context']))

    def test_a_file_with_a_form_version_does_not_open_and_does_not_change(self):
        """MIG-STG-7, MIG-MAJ-4: a store file with a version number has a form that this implementation does not
        know. The open fails with the reason code `unsupported_profile`, and the file does not change."""
        db = sqlite3.connect(self.path)
        db.execute('PRAGMA user_version = 2')
        db.close()
        before = hashlib.sha256(Path(self.path).read_bytes()).hexdigest()
        with self.assertRaises(UnsupportedStore) as raised:
            Store(self.path)
        self.assertEqual(raised.exception.reason, 'unsupported_profile')
        self.assertEqual(hashlib.sha256(Path(self.path).read_bytes()).hexdigest(), before)
        self.assertNotIn('context_removed', self.tables())
        self.assertFalse(list(Path(self.folder.name).glob('writer.sqlite-*')))

    def test_a_refused_open_does_not_change_a_file_with_a_log(self):
        """MIG-STG-7, MIG-MAJ-4 (issue #178): a different program wrote a store file with a version number in the
        write-ahead log mode, and it ended with no close. Thus the log has committed data. The open fails, and
        the bytes of the database file and of the log file do not change."""
        source = str(Path(self.folder.name) / 'source.sqlite')
        writer = sqlite3.connect(source)
        try:
            writer.execute('PRAGMA journal_mode = WAL')
            writer.execute('PRAGMA user_version = 2')
            writer.execute('CREATE TABLE later (value TEXT)')
            writer.execute("INSERT INTO later VALUES ('committed')")
            writer.commit()
            for suffix in ('', '-wal'):  # a copy while the writer has the file open: the log stays
                shutil.copyfile(source + suffix, self.path + suffix)
        finally:
            writer.close()
        files = [Path(self.path), Path(self.path + '-wal')]
        self.assertGreater(files[1].stat().st_size, 0)
        digests = lambda: [hashlib.sha256(f.read_bytes()).hexdigest() if f.exists() else None for f in files]
        before = digests()
        with self.assertRaises(UnsupportedStore) as raised:
            Store(self.path)
        self.assertEqual(raised.exception.reason, 'unsupported_profile')
        self.assertEqual(digests(), before)

    def test_a_store_file_with_a_hot_journal_opens(self):
        """A program of this implementation ended in a write transaction, so the store file has a rollback
        journal. A read-only connection cannot read such a file. The open still recovers the file, as before
        (issue #178), and each read gives the content of release 0.6.0."""
        source = str(Path(self.folder.name) / 'source.sqlite')
        shutil.copyfile(self.path, source)
        writer = sqlite3.connect(source, isolation_level=None)
        try:
            writer.execute('PRAGMA cache_size = 1')
            writer.execute('BEGIN IMMEDIATE')
            writer.execute('CREATE TABLE partial (value TEXT)')
            writer.executemany('INSERT INTO partial VALUES (?)', (('x' * 3000,) for _ in range(200)))
            for suffix in ('', '-journal'):  # a copy in the transaction: the journal stays
                shutil.copyfile(source + suffix, self.path + suffix)
            writer.execute('ROLLBACK')
        finally:
            writer.close()
        self.assertTrue(Path(self.path + '-journal').is_file())
        store = self.open()
        self.assertEqual(len(self.members(store, self.contexts['c1'], 'snapshot')), 1)
        self.assertNotIn('partial', self.tables())
        self.assertFalse(Path(self.path + '-journal').exists())

    def test_a_file_with_a_version_number_and_a_hot_journal_does_not_open(self):
        """MIG-STG-7: SQLite recovers a file with a rollback journal at the open of a read-write connection. If
        the recovered file has a version number, the open fails, and the store adds no table."""
        db = sqlite3.connect(self.path, isolation_level=None)
        try:
            db.execute('PRAGMA user_version = 2')
            db.execute('PRAGMA cache_size = 1')
            db.execute('BEGIN IMMEDIATE')
            db.execute('CREATE TABLE partial (value TEXT)')
            db.executemany('INSERT INTO partial VALUES (?)', (('x' * 3000,) for _ in range(200)))
            copy = str(Path(self.folder.name) / 'copy.sqlite')
            for suffix in ('', '-journal'):
                shutil.copyfile(self.path + suffix, copy + suffix)
            db.execute('ROLLBACK')
        finally:
            db.close()
        for suffix in ('', '-journal'):
            shutil.copyfile(copy + suffix, self.path + suffix)
        with self.assertRaises(UnsupportedStore):
            Store(self.path)
        self.assertEqual(self.tables() & {'partial', 'context_removed'}, set())

    def test_the_release_store_has_each_stored_form(self):
        """The release store has the definition and each stored form: the definition names the commit of
        release 0.6.0."""
        definition = json.loads((RELEASE / 'release.json').read_text())
        self.assertEqual(definition['commit'], '818ecee28bc4a262f81f6a730ef443b8a2f7fd78')
        for name in ('reference/writer.sqlite', 'reference/device.sqlite', 'reference/output.sqlite', 'reference/contexts.json',
                     'backend/postgresql.sql', 'backend/contexts.json', 'device/device.sqlite', 'device/output.sqlite',
                     'device/contexts.json', 'bundles/x1.json', 'bundles/x2.json'):
            self.assertTrue((RELEASE / name).is_file(), name)


class ReadOnlyReleasePair(unittest.TestCase):
    """DEV-RO-1 to DEV-RO-4: an earlier device store reads its existing context without a write."""

    def test_reads_and_refusals_preserve_both_files(self):
        source = RELEASE / 'reference'
        context = json.loads((source / 'contexts.json').read_text())['device']['dc1']
        bundle = json.loads((RELEASE / 'bundles' / 'x1.json').read_text())
        root = bundle['roots'][0]
        artifact = next('sha256:' + hashlib.sha256(text.encode()).hexdigest()
                        for text in bundle['descriptors'] if json.loads(text)['kind'] == 'artifact')
        reads = [('get', {'context': context, 'refs': [root, artifact]}),
                 ('read', {'context': context, 'ref': artifact}),
                 ('search_text', {'context': context, 'query': 'seal'}),
                 ('export', {'context': context, 'roots': [root]}),
                 ('active_set', {}),
                 ('get', {'context': 'absent', 'refs': [root]})]
        with tempfile.TemporaryDirectory() as usual_dir, tempfile.TemporaryDirectory() as read_only_dir:
            names = ('device.sqlite', 'output.sqlite')
            for folder in (usual_dir, read_only_dir):
                for name in names:
                    shutil.copyfile(source / name, Path(folder) / name)
            device, output = (Path(read_only_dir) / name for name in names)

            def digests():
                return [hashlib.sha256(path.read_bytes()).digest() for path in (device, output)]

            before = digests()
            with contextlib.closing(Store(str(Path(usual_dir) / names[0]), role='device',
                                          output_path=str(Path(usual_dir) / names[1]))) as usual:
                with contextlib.closing(Store(str(device), role='device', output_path=str(output),
                                              read_only=True, debug=True)) as reader:
                    for op, request in reads:
                        with self.subTest(operation=op):
                            self.assertEqual(reader.call(op, request), usual.call(op, request))
                            self.assertEqual(digests(), before)
                    self.assertEqual(codes(reader.call('get', reads[-1][1])), ('failed', ['context_expired']))
                    for store in (reader, reader.output):
                        for op in ('open_context', 'close_context', 'import', 'execution_inputs', 'build_inputs'):
                            result = store.call(op, None)
                            self.assertEqual(codes(result), ('unsupported', ['read_only_mode']))
                            self.assertEqual(result['items'], [])
                            self.assertNotIn('lock', result)
                        with self.assertRaises(sqlite3.OperationalError) as raised:
                            store.db.execute('CREATE TABLE sample_test (x)')
                        self.assertEqual(raised.exception.sqlite_errorcode, sqlite3.SQLITE_READONLY)
            self.assertEqual(digests(), before)

    def test_open_does_not_create_a_file(self):
        with tempfile.TemporaryDirectory() as folder:
            device, output = (Path(folder) / name for name in ('device.sqlite', 'output.sqlite'))
            shutil.copyfile(RELEASE / 'reference' / device.name, device)
            with self.assertRaises(sqlite3.OperationalError):
                Store(str(device), role='device', output_path=str(output), read_only=True)
            self.assertFalse(output.exists())


if __name__ == '__main__':
    unittest.main()
